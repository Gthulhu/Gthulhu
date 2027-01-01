package scheduler

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Gthulhu/Gthulhu/internal/config"
)

func TestSchedulerMTLSFromSecret(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
	clients := x509.NewCertPool()
	clients.AppendCertsFromPEM([]byte(certPEM))
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	server.TLS = &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    clients,
	}
	server.StartTLS()
	defer server.Close()

	t.Setenv("GTHULHU_MTLS_CERT_PEM", certPEM)
	t.Setenv("GTHULHU_MTLS_KEY_PEM", keyPEM)
	t.Setenv("GTHULHU_MTLS_CA_PEM", certPEM)
	api := config.ApiConfig{Enabled: true, Url: server.URL, MTLS: config.MTLSConfig{Enable: true}}
	client, err := newDMClient(api)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.sendMetrics(server.URL, struct{}{}); err != nil {
		t.Fatal(err)
	}

	api.MTLS.CertPem = certPEM
	if _, err := newDMClient(api); err == nil {
		t.Fatal("incomplete inline credentials were mixed with the Secret")
	}
}
