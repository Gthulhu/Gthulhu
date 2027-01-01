package dmauth

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newKey(t *testing.T, bits int) (*rsa.PrivateKey, string, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, bits)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

func selfSigned(t *testing.T, key *rsa.PrivateKey) string {
	t.Helper()
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestSignAndVerify(t *testing.T) {
	managerKey, managerPEM, managerPub := newKey(t, 2048)
	_, schedulerPEM, schedulerPub := newKey(t, 2048)
	manager, err := NewSigner(Manager, "client", managerPEM)
	require.NoError(t, err)
	scheduler, err := NewSigner(Scheduler, "client", schedulerPEM)
	require.NoError(t, err)
	impostor, err := NewSigner(Manager, "client", schedulerPEM)
	require.NoError(t, err)

	token := func(s *Signer, node string) string {
		t.Helper()
		value, err := s.Token(node)
		require.NoError(t, err)
		return value
	}
	// The chart stores public keys as (expired here) certificates.
	for name, key := range map[string]string{"public key": managerPub, "certificate": selfSigned(t, managerKey)} {
		v, err := NewVerifier("node-a", key, schedulerPub)
		require.NoError(t, err, name)
		caller, claims, err := v.Verify(token(manager, "node-a"))
		require.NoError(t, err, name)
		assert.Equal(t, Manager, caller)
		assert.Equal(t, "client", claims.ClientID)
		caller, _, err = v.Verify(token(scheduler, "node-a"))
		require.NoError(t, err, name)
		assert.Equal(t, Scheduler, caller)
		for reason, bad := range map[string]string{
			"other node":      token(manager, "node-b"),
			"node-less token": token(manager, ""),
			"scheduler's key": token(impostor, "node-a"),
			"no token":        "",
		} {
			_, _, err = v.Verify(bad)
			assert.Error(t, err, reason)
		}
	}

	v, err := NewVerifier("", managerPub, "")
	require.NoError(t, err)
	_, _, err = v.Verify(token(manager, "any"))
	assert.NoError(t, err, "without a node name, a token for any node is accepted")
	_, _, err = v.Verify(token(scheduler, "any"))
	assert.Error(t, err, "no scheduler key configured")
}

func TestVerifyRejectsUnsafeClaims(t *testing.T) {
	key, _, pub := newKey(t, 2048)
	v, err := NewVerifier("node-a", pub, "")
	require.NoError(t, err)
	now := time.Now()
	valid := func() jwt.MapClaims {
		return jwt.MapClaims{"iss": string(Manager), "aud": audience + "/node-a", "iat": now.Unix(), "exp": now.Add(time.Minute).Unix()}
	}
	sign := func(claims jwt.MapClaims) string {
		value, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(key)
		require.NoError(t, err)
		return value
	}
	_, _, err = v.Verify(sign(valid()))
	require.NoError(t, err)
	for name, change := range map[string]func(jwt.MapClaims){
		"no expiry":     func(c jwt.MapClaims) { delete(c, "exp") },
		"no issue time": func(c jwt.MapClaims) { delete(c, "iat") },
		"expired": func(c jwt.MapClaims) {
			c["iat"], c["exp"] = now.Add(-9*time.Minute).Unix(), now.Add(-2*time.Minute).Unix()
		},
		"future": func(c jwt.MapClaims) {
			c["iat"], c["exp"] = now.Add(5*time.Minute).Unix(), now.Add(6*time.Minute).Unix()
		},
		"long lifetime": func(c jwt.MapClaims) { c["exp"] = now.Add(24 * time.Hour).Unix() },
		"no audience":   func(c jwt.MapClaims) { delete(c, "aud") },
		"no issuer":     func(c jwt.MapClaims) { delete(c, "iss") },
	} {
		claims := valid()
		change(claims)
		_, _, err := v.Verify(sign(claims))
		assert.Error(t, err, name)
	}
	// The public key must not work as an HMAC secret, and "none" is no signature.
	hmac, err := jwt.NewWithClaims(jwt.SigningMethodHS256, valid()).SignedString([]byte(pub))
	require.NoError(t, err)
	unsigned, err := jwt.NewWithClaims(jwt.SigningMethodNone, valid()).SignedString(jwt.UnsafeAllowNoneSignatureType)
	require.NoError(t, err)
	for _, bad := range []string{hmac, unsigned} {
		_, _, err := v.Verify(bad)
		assert.Error(t, err)
	}
}

func TestTokenIsReusedUntilItNearsExpiry(t *testing.T) {
	_, keyPEM, _ := newKey(t, 2048)
	s, err := NewSigner(Manager, "client", keyPEM)
	require.NoError(t, err)
	now := time.Now()
	s.now = func() time.Time { return now }
	first, err := s.Token("node-a")
	require.NoError(t, err)
	now = now.Add(tokenLifetime - renewBefore - time.Second)
	again, err := s.Token("node-a")
	require.NoError(t, err)
	assert.Equal(t, first, again)
	now = now.Add(2 * time.Second)
	renewed, err := s.Token("node-a")
	require.NoError(t, err)
	assert.NotEqual(t, first, renewed)
}

func TestKeysThatAreRejected(t *testing.T) {
	_, weak, weakPub := newKey(t, 1024)
	key, retired, retiredPub := newKey(t, 2048)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	sum := sha256.Sum256(der)
	id := hex.EncodeToString(sum[:])
	retiredKeys[id] = struct{}{}
	t.Cleanup(func() { delete(retiredKeys, id) })

	_, err = ParsePrivateKey(retired)
	assert.ErrorIs(t, err, ErrRetiredKey)
	_, err = ParsePublicKey(retiredPub)
	assert.ErrorIs(t, err, ErrRetiredKey)
	assert.ErrorIs(t, CheckCA(selfSigned(t, key)), ErrRetiredKey)
	for _, bad := range []string{"", "not a key", weak} {
		_, err = ParsePrivateKey(bad)
		assert.Error(t, err)
	}
	_, err = ParsePublicKey(weakPub)
	assert.Error(t, err)

	other, _, _ := newKey(t, 2048)
	assert.NoError(t, CheckCA(selfSigned(t, other)))
}
