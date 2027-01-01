package client

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Gthulhu/api/config"
	dmdomain "github.com/Gthulhu/api/decisionmaker/domain"
	"github.com/Gthulhu/api/manager/domain"
	"github.com/Gthulhu/api/pkg/dmauth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestNodePolicyPreviewAndPushSendGeneration(t *testing.T) {
	id := bson.NewObjectID()
	want := dmdomain.NodePolicy{PolicyID: id.Hex(), Node: "node-a", NodeID: "node-a", Generation: 15, CommandRegex: "^worker$"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assertManagerToken(t, r)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		switch r.URL.Path {
		case "/api/v1/node-scheduling-policies/preview":
			var payload dmdomain.NodePolicyPreviewRequest
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
			assert.Equal(t, &want, payload.Policy)
			_, _ = w.Write([]byte(`{"success":true,"data":{"matchedTasks":[{"node":"node-a","tid":4,"startTime":10}],"warnings":[{"code":"sampleWarning"}]}}`))
		case "/api/v1/node-intents":
			var payload struct {
				Policies []dmdomain.NodePolicy `json:"policies"`
			}
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
			assert.Equal(t, []dmdomain.NodePolicy{want}, payload.Policies)
			w.WriteHeader(http.StatusOK)
		default:
			assert.Fail(t, "unexpected path", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	dm := newDecisionMakerPodFromServerURL(t, server.URL)
	client := newTestDecisionMakerClient(t, server.Client())
	preview, err := client.PreviewNodeSchedulingPolicy(context.Background(), dm, dmdomain.NodePolicyPreviewRequest{Policy: &want})
	require.NoError(t, err)
	assert.Equal(t, []dmdomain.TaskInfo{{Node: "node-a", TID: 4, StartTime: 10}}, preview.MatchedTasks)
	assert.Equal(t, []dmdomain.NodePolicyWarning{{Code: "sampleWarning"}}, preview.Warnings)
	require.NoError(t, client.SendNodeSchedulingPolicies(context.Background(), dm, []*domain.NodeSchedulingIntent{
		{PolicyID: id, NodeID: "node-a", Generation: 15, CommandRegex: "^worker$"},
	}))
}

func TestGetIntentMerkleRootSuccess(t *testing.T) {
	const rootHash = "root-hash-123"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/api/v1/intents/merkle", r.URL.Path)
		assertManagerToken(t, r)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"success":true,"data":{"rootHash":"` + rootHash + `"},"timestamp":"2026-01-01T00:00:00Z"}`))
	}))
	defer server.Close()

	dm := newDecisionMakerPodFromServerURL(t, server.URL)
	client := newTestDecisionMakerClient(t, server.Client())

	got, err := client.GetIntentMerkleRoot(context.Background(), dm)
	require.NoError(t, err)
	assert.Equal(t, rootHash, got)
}

func TestGetIntentMerkleRootNonOKStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	dm := newDecisionMakerPodFromServerURL(t, server.URL)
	client := newTestDecisionMakerClient(t, server.Client())

	_, err := client.GetIntentMerkleRoot(context.Background(), dm)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "returned non-OK status")
}

func TestGetIntentMerkleRootEmptyData(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"success":true,"data":null,"timestamp":"2026-01-01T00:00:00Z"}`))
	}))
	defer server.Close()

	dm := newDecisionMakerPodFromServerURL(t, server.URL)
	client := newTestDecisionMakerClient(t, server.Client())

	_, err := client.GetIntentMerkleRoot(context.Background(), dm)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "returned empty merkle root")
}

func TestApplyRuntimeConfigSuccess(t *testing.T) {

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/api/v1/runtime-config", r.URL.Path)
		assertManagerToken(t, r)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer server.Close()

	dm := newDecisionMakerPodFromServerURL(t, server.URL)
	client := newTestDecisionMakerClient(t, server.Client())

	err := client.ApplyRuntimeConfig(context.Background(), dm, domain.RuntimeSchedulerConfig{
		ConfigVersion:     "v1",
		Mode:              "gthulhu",
		SliceNsDefault:    20000000,
		SliceNsMin:        1000000,
		KernelMode:        true,
		MaxTimeWatchdog:   true,
		SchedulerEnabled:  true,
		MonitoringEnabled: true,
	})
	require.NoError(t, err)
}

func TestGetRuntimeConfigStatusSuccess(t *testing.T) {

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/api/v1/runtime-config", r.URL.Path)
		assertManagerToken(t, r)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"success":true,"data":{"configVersion":"v2","applied":true}}`))
	}))
	defer server.Close()

	dm := newDecisionMakerPodFromServerURL(t, server.URL)
	client := newTestDecisionMakerClient(t, server.Client())

	result, err := client.GetRuntimeConfigStatus(context.Background(), dm)
	require.NoError(t, err)
	assert.Equal(t, dm.NodeID, result.NodeID)
	assert.Equal(t, dm.Host, result.Host)
	assert.True(t, result.Success)
}

var testKey = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

func testKeyConfig(t *testing.T) config.KeyConfig {
	t.Helper()
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(testKey())})
	return config.KeyConfig{DMPrivateKeyPem: config.SecretValue(keyPEM), ClientID: "test"}
}

// assertManagerToken checks the request the way the Decision Maker does.
func assertManagerToken(t *testing.T, r *http.Request) {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(&testKey().PublicKey)
	if !assert.NoError(t, err) {
		return
	}
	verifier, err := dmauth.NewVerifier("node-1", string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})), "")
	if !assert.NoError(t, err) {
		return
	}
	caller, _, err := verifier.Verify(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	assert.NoError(t, err)
	assert.Equal(t, dmauth.Manager, caller)
}

func newTestDecisionMakerClient(t *testing.T, httpClient *http.Client) *DecisionMakerClient {
	t.Helper()
	c, err := NewDecisionMakerClient(testKeyConfig(t), config.MTLSConfig{})
	require.NoError(t, err)
	client := c.(*DecisionMakerClient)
	client.Client = httpClient
	return client
}

func TestNewDecisionMakerClientRequiresKey(t *testing.T) {
	_, err := NewDecisionMakerClient(config.KeyConfig{}, config.MTLSConfig{})
	assert.ErrorContains(t, err, "dm_private_key_pem")
}

func newDecisionMakerPodFromServerURL(t *testing.T, rawURL string) *domain.DecisionMakerPod {
	t.Helper()
	parsedURL, err := url.Parse(rawURL)
	require.NoError(t, err)
	host, portStr, err := net.SplitHostPort(parsedURL.Host)
	require.NoError(t, err)
	port, err := strconv.Atoi(portStr)
	require.NoError(t, err)
	return &domain.DecisionMakerPod{
		NodeID: "node-1",
		Host:   host,
		Port:   port,
		State:  domain.NodeStateOnline,
	}
}

func TestNewDecisionMakerClientMTLSDisabled(t *testing.T) {
	keyConfig := testKeyConfig(t)
	mtlsCfg := config.MTLSConfig{Enable: false}

	c, err := NewDecisionMakerClient(keyConfig, mtlsCfg)
	require.NoError(t, err)
	require.NotNil(t, c)

	dc := c.(*DecisionMakerClient)
	assert.False(t, dc.mtlsEnabled)
	assert.Equal(t, "http", dc.scheme())
}

func TestNewDecisionMakerClientMTLSBadCert(t *testing.T) {
	mtlsCfg := config.MTLSConfig{
		Enable:  true,
		CertPem: "not-valid-pem",
		KeyPem:  "not-valid-pem",
		CAPem:   "not-valid-pem",
	}
	_, err := NewDecisionMakerClient(testKeyConfig(t), mtlsCfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "load mTLS client certificate")
}

func TestNewDecisionMakerClientMTLSBadCA(t *testing.T) {
	certs := generateTestCerts(t)

	mtlsCfg := config.MTLSConfig{
		Enable:  true,
		CertPem: config.SecretValue(certs.certPEM),
		KeyPem:  config.SecretValue(certs.keyPEM),
		CAPem:   config.SecretValue("not-a-valid-ca-pem"),
	}
	_, err := NewDecisionMakerClient(testKeyConfig(t), mtlsCfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse mTLS CA certificate")
}

func TestDecisionMakerClientMTLSEnabled(t *testing.T) {
	certs := generateTestCerts(t)

	mtlsCfg := config.MTLSConfig{
		Enable:  true,
		CertPem: config.SecretValue(certs.certPEM),
		KeyPem:  config.SecretValue(certs.keyPEM),
		CAPem:   config.SecretValue(certs.caPEM),
	}
	c, err := NewDecisionMakerClient(testKeyConfig(t), mtlsCfg)
	require.NoError(t, err)
	require.NotNil(t, c)

	dc := c.(*DecisionMakerClient)
	assert.True(t, dc.mtlsEnabled)
	assert.Equal(t, "https", dc.scheme())
}

func TestDecisionMakerClientMTLSEndToEnd(t *testing.T) {
	const rootHash = "mtls-root-hash"

	certs := generateTestCerts(t)

	// Build mTLS server (requires client cert signed by the CA)
	serverCert, err := tls.X509KeyPair([]byte(certs.certPEM), []byte(certs.keyPEM))
	require.NoError(t, err)
	caPool := x509.NewCertPool()
	require.True(t, caPool.AppendCertsFromPEM([]byte(certs.caPEM)))

	serverTLSCfg := &tls.Config{
		Certificates: []tls.Certificate{serverCert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    caPool,
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"success":true,"data":{"rootHash":"` + rootHash + `"},"timestamp":"2026-01-01T00:00:00Z"}`))
	}))
	server.TLS = serverTLSCfg
	server.StartTLS()
	defer server.Close()

	// Build mTLS client
	mtlsCfg := config.MTLSConfig{
		Enable:  true,
		CertPem: config.SecretValue(certs.certPEM),
		KeyPem:  config.SecretValue(certs.keyPEM),
		CAPem:   config.SecretValue(certs.caPEM),
	}
	c, err := NewDecisionMakerClient(testKeyConfig(t), mtlsCfg)
	require.NoError(t, err)

	dm := newDecisionMakerPodFromServerURL(t, server.URL)

	got, err := c.GetIntentMerkleRoot(context.Background(), dm)
	require.NoError(t, err)
	assert.Equal(t, rootHash, got)
}

func TestGetPodSchedulingMetricValues_WithMigrationBreakdown(t *testing.T) {
	metrics := `
# TYPE gthulhu_pod_voluntary_ctx_switches_total counter
gthulhu_pod_voluntary_ctx_switches_total{pod_name="pod-a",namespace="default",node_name="node-1"} 10
# TYPE gthulhu_pod_involuntary_ctx_switches_total counter
gthulhu_pod_involuntary_ctx_switches_total{pod_name="pod-a",namespace="default",node_name="node-1"} 3
# TYPE gthulhu_pod_cpu_time_nanoseconds_total counter
gthulhu_pod_cpu_time_nanoseconds_total{pod_name="pod-a",namespace="default",node_name="node-1"} 100
# TYPE gthulhu_pod_wait_time_nanoseconds_total counter
gthulhu_pod_wait_time_nanoseconds_total{pod_name="pod-a",namespace="default",node_name="node-1"} 20
# TYPE gthulhu_pod_run_count_total counter
gthulhu_pod_run_count_total{pod_name="pod-a",namespace="default",node_name="node-1"} 9
# TYPE gthulhu_pod_cpu_migrations_total counter
gthulhu_pod_cpu_migrations_total{pod_name="pod-a",namespace="default",node_name="node-1"} 6
# TYPE gthulhu_pod_smt_migrations_total counter
gthulhu_pod_smt_migrations_total{pod_name="pod-a",namespace="default",node_name="node-1"} 2
# TYPE gthulhu_pod_l3_migrations_total counter
gthulhu_pod_l3_migrations_total{pod_name="pod-a",namespace="default",node_name="node-1"} 3
# TYPE gthulhu_pod_numa_migrations_total counter
gthulhu_pod_numa_migrations_total{pod_name="pod-a",namespace="default",node_name="node-1"} 1
`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/metrics", r.URL.Path)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(metrics))
	}))
	defer server.Close()

	dm := newDecisionMakerPodFromServerURL(t, server.URL)
	client := &DecisionMakerClient{Client: server.Client()}

	got, err := client.GetPodSchedulingMetricValues(context.Background(), dm)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, uint64(6), got[0].CPUMigrations)
	assert.Equal(t, uint64(2), got[0].SMTMigrations)
	assert.Equal(t, uint64(3), got[0].L3Migrations)
	assert.Equal(t, uint64(1), got[0].NUMAMigrations)
}

func TestGetPodSchedulingMetricValues_BackwardCompatibleWithoutBreakdown(t *testing.T) {
	metrics := `
# TYPE gthulhu_pod_cpu_migrations_total counter
gthulhu_pod_cpu_migrations_total{pod_name="pod-a",namespace="default",node_name="node-1"} 4
`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(metrics))
	}))
	defer server.Close()

	dm := newDecisionMakerPodFromServerURL(t, server.URL)
	client := &DecisionMakerClient{Client: server.Client()}

	got, err := client.GetPodSchedulingMetricValues(context.Background(), dm)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, uint64(4), got[0].CPUMigrations)
	assert.Equal(t, uint64(0), got[0].SMTMigrations)
	assert.Equal(t, uint64(0), got[0].L3Migrations)
	assert.Equal(t, uint64(0), got[0].NUMAMigrations)
}

// testCerts holds PEM-encoded self-signed CA + leaf cert for unit testing.
type testCerts struct {
	caPEM   string
	certPEM string
	keyPEM  string
}

// generateTestCerts creates a minimal self-signed CA and a leaf cert/key signed by it.
func generateTestCerts(t *testing.T) testCerts {
	t.Helper()

	// Use a fixed time window so tests remain deterministic regardless of when they run.
	notBefore := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	notAfter := time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)

	// Generate CA key + cert
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-ca"},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)
	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}))

	// Generate leaf key + cert signed by CA
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	leafTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "test-leaf"},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, caCert, &leafKey.PublicKey, caKey)
	require.NoError(t, err)
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}))

	leafKeyDER, err := x509.MarshalECPrivateKey(leafKey)
	require.NoError(t, err)
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: leafKeyDER}))

	return testCerts{caPEM: caPEM, certPEM: certPEM, keyPEM: keyPEM}
}

func TestGetRuntimeConfigStatusDuringForcedFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"data":{"applied":true,"configAvailable":true,"schedulerName":"scx_layered","forcedEEVDFFallback":true}}`))
	}))
	defer server.Close()
	dm := newDecisionMakerPodFromServerURL(t, server.URL)
	client := newTestDecisionMakerClient(t, server.Client())
	got, err := client.GetRuntimeConfigStatus(context.Background(), dm)
	require.NoError(t, err)
	require.True(t, got.Success)
	require.NotNil(t, got.Config)
	require.Equal(t, "scx_layered", got.Config.SchedulerName)
	body, err := json.Marshal(got)
	require.NoError(t, err)
	require.Contains(t, string(body), `"forcedEEVDFFallback":true`)
}
