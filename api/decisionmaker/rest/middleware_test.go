package rest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"testing"

	"github.com/Gthulhu/api/config"
	"github.com/Gthulhu/api/decisionmaker/service"
	"github.com/Gthulhu/api/pkg/dmauth"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testNode = "node-a"

type callerKeys map[dmauth.Caller]string // private key PEM

func newKeyPair(t *testing.T) (private, public string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

// newAuthTestServer returns the real routes and each caller's private key.
func newAuthTestServer(t *testing.T) (*echo.Echo, callerKeys) {
	t.Helper()
	t.Setenv("NODE_NAME", testNode)
	managerKey, managerPublic := newKeyPair(t)
	schedulerKey, schedulerPublic := newKeyPair(t)
	h := &Handler{
		Service: &service.Service{},
		TokenConfig: config.TokenConfig{
			ManagerPublicKeyPem:   config.SecretValue(managerPublic),
			SchedulerPublicKeyPem: config.SecretValue(schedulerPublic),
		},
	}
	engine := echo.New()
	require.NoError(t, h.SetupRoutes(engine))
	return engine, callerKeys{dmauth.Manager: managerKey, dmauth.Scheduler: schedulerKey}
}

func (k callerKeys) token(t *testing.T, caller dmauth.Caller, node string) string {
	t.Helper()
	signer, err := dmauth.NewSigner(caller, "test", k[caller])
	require.NoError(t, err)
	token, err := signer.Token(node)
	require.NoError(t, err)
	return token
}

// publicRoutes need no token. Every other route must reject a request without one.
var publicRoutes = map[string]bool{"/health": true, "/version": true, "/metrics": true}

func TestEveryOtherRouteRequiresAToken(t *testing.T) {
	engine, keys := newAuthTestServer(t)
	otherNode := keys.token(t, dmauth.Manager, "node-b")
	checked := 0
	for _, route := range engine.Routes() {
		if publicRoutes[route.Path] || route.Method == echo.RouteNotFound {
			continue
		}
		checked++
		for name, token := range map[string]string{"no": "", "a malformed": "x", "another node's": otherNode} {
			code, _ := send(t, engine, route.Method, route.Path, token, "{}")
			assert.Equal(t, http.StatusUnauthorized, code, "%s %s with %s token", route.Method, route.Path, name)
		}
	}
	assert.Greater(t, checked, 10)
}

func TestSchedulerMayOnlyReadStrategiesAndReportMetrics(t *testing.T) {
	engine, keys := newAuthTestServer(t)
	token := keys.token(t, dmauth.Scheduler, testNode)
	allowed := map[string]bool{"GET /api/v1/scheduling/strategies": true, "POST /api/v1/metrics": true}
	for _, route := range engine.Routes() {
		if publicRoutes[route.Path] || route.Method == echo.RouteNotFound {
			continue
		}
		if allowed[route.Method+" "+route.Path] {
			continue // covered below: the handlers need a full service
		}
		code, _ := send(t, engine, route.Method, route.Path, token, "{}")
		assert.Equal(t, http.StatusForbidden, code, "%s %s", route.Method, route.Path)
	}
	// An invalid body reaches the handler, which answers 400 rather than 401 or 403.
	code, _ := send(t, engine, http.MethodPost, "/api/v1/metrics", token, "not json")
	assert.Equal(t, http.StatusBadRequest, code)
}

func TestSetupRoutesNeedsTheManagerKey(t *testing.T) {
	err := (&Handler{}).SetupRoutes(echo.New())
	assert.ErrorContains(t, err, "manager public key")
}
