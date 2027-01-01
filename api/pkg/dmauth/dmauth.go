// Package dmauth authenticates callers of the Decision Maker API.
//
// Each caller holds its own RSA private key and signs short-lived tokens with
// it. The Decision Maker holds only the matching public keys, so it can verify
// tokens but cannot create them.
package dmauth

import (
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Caller identifies who signed a token. It is the token's issuer.
type Caller string

const (
	// Manager may use every Decision Maker endpoint.
	Manager Caller = "gthulhu-manager"
	// Scheduler runs in the Decision Maker's own Pod and may only read
	// strategies and report metrics.
	Scheduler Caller = "gthulhu-scheduler"

	audience = "gthulhu-decision-maker"

	tokenLifetime    = 5 * time.Minute
	maxTokenLifetime = 10 * time.Minute
	// renewBefore replaces a cached token before it gets close to expiring.
	renewBefore = time.Minute
	// clockSkew is the clock difference tolerated between two nodes.
	clockSkew = time.Minute

	minKeyBits = 2048
)

// ErrRetiredKey is returned for the sample keys that earlier releases included.
var ErrRetiredKey = errors.New("this is a sample key from an earlier Gthulhu release and is no longer accepted; generate your own (see UPGRADING.md)")

// retiredKeys holds the SHA-256 of each retired key's SubjectPublicKeyInfo.
var retiredKeys = map[string]struct{}{
	"2b5e212330e3630621eb4e682740d11bee557b901839cb3db8b94918b7295fc1": {}, // JWT key
	"5d3b49365c4d5882fd56dc2075f5ae64d5cb53fe748e9b750d0a5e26dc5cbb90": {}, // mTLS CA
}

func checkRetired(publicKey any) error {
	der, err := x509.MarshalPKIXPublicKey(publicKey)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(der)
	if _, ok := retiredKeys[hex.EncodeToString(sum[:])]; ok {
		return ErrRetiredKey
	}
	return nil
}

// ParsePrivateKey reads an RSA private key in PKCS#1 or PKCS#8 PEM form.
func ParsePrivateKey(pemText string) (*rsa.PrivateKey, error) {
	if strings.TrimSpace(pemText) == "" {
		return nil, errors.New("no private key configured")
	}
	key, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(pemText))
	if err != nil {
		return nil, fmt.Errorf("parse RSA private key: %w", err)
	}
	return key, checkRSA(&key.PublicKey)
}

// ParsePublicKey reads an RSA public key from a PEM public key or certificate.
// Only the certificate's key is used; its name and validity are ignored.
func ParsePublicKey(pemText string) (*rsa.PublicKey, error) {
	if strings.TrimSpace(pemText) == "" {
		return nil, errors.New("no public key configured")
	}
	key, err := jwt.ParseRSAPublicKeyFromPEM([]byte(pemText))
	if err != nil {
		return nil, fmt.Errorf("parse RSA public key: %w", err)
	}
	return key, checkRSA(key)
}

func checkRSA(key *rsa.PublicKey) error {
	if key.N.BitLen() < minKeyBits {
		return fmt.Errorf("RSA key has %d bits, need at least %d", key.N.BitLen(), minKeyBits)
	}
	return checkRetired(key)
}

// CheckCA rejects a CA bundle that contains a retired sample CA.
func CheckCA(pemText string) error {
	for rest := []byte(pemText); ; {
		var block *pem.Block
		if block, rest = pem.Decode(rest); block == nil {
			return nil
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return fmt.Errorf("parse CA certificate: %w", err)
		}
		if err := checkRetired(cert.PublicKey); err != nil {
			return fmt.Errorf("mTLS CA certificate: %w", err)
		}
	}
}

// Claims are the claims of a Decision Maker token.
type Claims struct {
	ClientID string `json:"client_id,omitempty"`
	jwt.RegisteredClaims
}

// Signer creates tokens for one caller. It is safe for concurrent use.
type Signer struct {
	caller   Caller
	clientID string
	key      *rsa.PrivateKey
	now      func() time.Time

	mu     sync.Mutex
	tokens map[string]signedToken // by node
}

type signedToken struct {
	value   string
	expires time.Time
}

// NewSigner creates a Signer from the caller's private key.
func NewSigner(caller Caller, clientID, privateKeyPEM string) (*Signer, error) {
	key, err := ParsePrivateKey(privateKeyPEM)
	if err != nil {
		return nil, err
	}
	return &Signer{caller: caller, clientID: clientID, key: key, now: time.Now, tokens: map[string]signedToken{}}, nil
}

// Token returns a token for the Decision Maker on node. It reuses the previous
// token until shortly before that expires.
func (s *Signer) Token(node string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if t, ok := s.tokens[node]; ok && now.Add(renewBefore).Before(t.expires) {
		return t.value, nil
	}
	expires := now.Add(tokenLifetime)
	value, err := jwt.NewWithClaims(jwt.SigningMethodRS256, Claims{
		ClientID: s.clientID,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    string(s.caller),
			Subject:   s.clientID,
			Audience:  jwt.ClaimStrings{nodeAudience(node)},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(expires),
		},
	}).SignedString(s.key)
	if err != nil {
		return "", fmt.Errorf("sign Decision Maker token: %w", err)
	}
	s.tokens[node] = signedToken{value: value, expires: expires}
	return value, nil
}

// nodeAudience ties a token to one node's Decision Maker.
func nodeAudience(node string) string {
	return audience + "/" + node
}

// Verifier checks tokens presented to one Decision Maker.
type Verifier struct {
	keys     map[Caller]*rsa.PublicKey
	audience string // empty accepts a token for any node
	now      func() time.Time
}

// NewVerifier creates a Verifier for the Decision Maker on node. When node is
// empty (NODE_NAME is unset, as outside Kubernetes), a token for any node is
// accepted. schedulerKeyPEM may be empty if no scheduler calls this service.
func NewVerifier(node, managerKeyPEM, schedulerKeyPEM string) (*Verifier, error) {
	managerKey, err := ParsePublicKey(managerKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("manager public key: %w", err)
	}
	v := &Verifier{keys: map[Caller]*rsa.PublicKey{Manager: managerKey}, now: time.Now}
	if strings.TrimSpace(schedulerKeyPEM) != "" {
		if v.keys[Scheduler], err = ParsePublicKey(schedulerKeyPEM); err != nil {
			return nil, fmt.Errorf("scheduler public key: %w", err)
		}
	}
	if node != "" {
		v.audience = nodeAudience(node)
	}
	return v, nil
}

// Verify checks a token and returns who signed it.
func (v *Verifier) Verify(token string) (Caller, *Claims, error) {
	options := []jwt.ParserOption{
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(clockSkew),
		jwt.WithTimeFunc(v.now),
	}
	if v.audience != "" {
		options = append(options, jwt.WithAudience(v.audience))
	}
	claims := &Claims{}
	_, err := jwt.ParseWithClaims(token, claims, func(*jwt.Token) (any, error) {
		key, ok := v.keys[Caller(claims.Issuer)]
		if !ok {
			return nil, fmt.Errorf("unknown issuer %q", claims.Issuer)
		}
		return key, nil
	}, options...)
	if err != nil {
		return "", nil, err
	}
	if v.audience == "" && (len(claims.Audience) != 1 || !strings.HasPrefix(claims.Audience[0], audience+"/")) {
		return "", nil, jwt.ErrTokenInvalidAudience
	}
	if claims.IssuedAt == nil || claims.ExpiresAt.Sub(claims.IssuedAt.Time) > maxTokenLifetime {
		return "", nil, errors.New("token lifetime is too long")
	}
	return Caller(claims.Issuer), claims, nil
}
