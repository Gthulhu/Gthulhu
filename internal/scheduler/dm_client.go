package scheduler

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Gthulhu/Gthulhu/internal/config"
	"github.com/Gthulhu/api/pkg/dmauth"
)

// dmClient calls the Decision Maker as the scheduler. It is safe for
// concurrent use.
type dmClient struct {
	http   *http.Client
	node   string
	signer *dmauth.Signer // nil when authentication is off
}

// newDMClient returns nil when the API is off. A missing private key also
// returns nil, after logging an error: the node keeps its scheduler, but gets
// no strategies.
func newDMClient(api config.ApiConfig) (*dmClient, error) {
	if !api.Enabled || strings.TrimSpace(api.Url) == "" {
		return nil, nil
	}
	client := &dmClient{http: &http.Client{Timeout: 30 * time.Second}, node: os.Getenv("NODE_NAME")}
	if api.AuthEnabled {
		path := strings.TrimSpace(api.PrivateKeyPath)
		if path == "" {
			slog.Error("api.private_key_path is required when api.auth_enabled is true; running without Decision Maker strategies and metrics (see UPGRADING.md)")
			return nil, nil
		}
		pemText, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read api.private_key_path: %w", err)
		}
		if client.signer, err = dmauth.NewSigner(dmauth.Scheduler, "gthulhu-scheduler", string(pemText)); err != nil {
			return nil, fmt.Errorf("api.private_key_path: %w", err)
		}
	}
	if api.MTLS.Enable {
		transport, err := mtlsTransport(api.MTLS)
		if err != nil {
			return nil, err
		}
		client.http.Transport = transport
	}
	return client, nil
}

func mtlsTransport(cfg config.MTLSConfig) (*http.Transport, error) {
	// With mtls.existingSecret the pod supplies all three values. Keep them
	// out of the daemon's runtime YAML and never mix credential sources.
	if cfg.CertPem == "" && cfg.KeyPem == "" && cfg.CAPem == "" {
		cfg.CertPem = os.Getenv("GTHULHU_MTLS_CERT_PEM")
		cfg.KeyPem = os.Getenv("GTHULHU_MTLS_KEY_PEM")
		cfg.CAPem = os.Getenv("GTHULHU_MTLS_CA_PEM")
	}
	cert, err := tls.X509KeyPair([]byte(cfg.CertPem), []byte(cfg.KeyPem))
	if err != nil {
		return nil, fmt.Errorf("load mTLS client certificate: %w", err)
	}
	if err := dmauth.CheckCA(cfg.CAPem); err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(cfg.CAPem)) {
		return nil, errors.New("parse mTLS CA certificate")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{Certificates: []tls.Certificate{cert}, RootCAs: roots, MinVersion: tls.VersionTLS12}
	return transport, nil
}

// MakeAuthenticatedRequest sends a request with a token for this node.
func (c *dmClient) MakeAuthenticatedRequest(method, url string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.signer != nil {
		token, err := c.signer.Token(c.node)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return c.http.Do(req)
}

func (c *dmClient) sendMetrics(baseURL string, metrics any) error {
	body, err := json.Marshal(metrics)
	if err != nil {
		return err
	}
	resp, err := c.MakeAuthenticatedRequest(http.MethodPost, strings.TrimRight(baseURL, "/")+"/api/v1/metrics", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("decision maker metrics: HTTP %d", resp.StatusCode)
	}
	return nil
}
