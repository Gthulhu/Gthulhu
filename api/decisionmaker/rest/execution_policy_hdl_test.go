package rest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Gthulhu/api/config"
	"github.com/Gthulhu/api/decisionmaker/service"
	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	runtimeControllerPath = "/api/v1/runtime-controller"
	decisionsPath         = "/api/v1/execution-plans/decisions"

	runtimeControllerBody = `{
		"classes":{"latency-critical":{"priority":12,"minPriority":10,"maxPriority":14,
			"timeSliceNs":2000000,"minTimeSliceNs":1000000,"maxTimeSliceNs":4000000,"deviceLocal":true}},
		"rules":{"waitBudgetNs":2000000,"backgroundBudgetNs":4000000,"maxAgeNs":5000000000,"cooldownNs":1000000000},
		"measure":{"backgroundBudgetNs":4000000,"feederWaitRatioBudget":0.4}}`

	// The built-in classes with the controller off.
	defaultRuntimeControllerBody = `{
		"classes":{
			"latency-critical":{"priority":10,"timeSliceNs":2000000,"deviceLocal":true},
			"communication-progress":{"priority":5,"timeSliceNs":1000000,"deviceLocal":true},
			"throughput-oriented":{"priority":0,"timeSliceNs":20000000},
			"background":{"priority":0,"timeSliceNs":5000000}},
		"rules":{"waitBudgetNs":0,"backgroundBudgetNs":0,"maxAgeNs":0,"cooldownNs":0},
		"measure":{"backgroundBudgetNs":0,"feederWaitRatioBudget":0}}`
)

// newTestServer returns the real routes, including auth, and a valid token.
func newTestServer(t *testing.T) (*echo.Echo, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	h := &Handler{
		Service:     &service.Service{},
		TokenConfig: config.TokenConfig{RsaPrivateKeyPem: config.SecretValue(keyPEM)},
	}
	engine := echo.New()
	require.NoError(t, h.SetupRoutes(engine))

	token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, Claims{
		ClientID:         "test",
		RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))},
	}).SignedString(key)
	require.NoError(t, err)
	return engine, token
}

// send returns the status code and the response's data field as raw JSON.
func send(t *testing.T, engine *echo.Echo, method, path, token, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	var resp struct {
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	return rec.Code, string(resp.Data)
}

func TestRuntimeControllerRoutesRequireToken(t *testing.T) {
	engine, _ := newTestServer(t)
	for _, r := range []struct{ method, path string }{
		{http.MethodPut, runtimeControllerPath},
		{http.MethodGet, runtimeControllerPath},
		{http.MethodGet, decisionsPath},
	} {
		for name, token := range map[string]string{"missing": "", "invalid": "not-a-token"} {
			code, _ := send(t, engine, r.method, r.path, token, runtimeControllerBody)
			assert.Equal(t, http.StatusUnauthorized, code, "%s %s with %s token", r.method, r.path, name)
		}
	}
}

func TestSetThenGetRuntimeController(t *testing.T) {
	engine, token := newTestServer(t)
	code, _ := send(t, engine, http.MethodPut, runtimeControllerPath, token, runtimeControllerBody)
	require.Equal(t, http.StatusOK, code)

	code, got := send(t, engine, http.MethodGet, runtimeControllerPath, token, "")
	assert.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, runtimeControllerBody, got)
}

func TestGetRuntimeControllerBeforeApply(t *testing.T) {
	engine, token := newTestServer(t)
	code, got := send(t, engine, http.MethodGet, runtimeControllerPath, token, "")
	assert.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, defaultRuntimeControllerBody, got)
}

// An empty object also turns off a controller that was configured before.
func TestSetRuntimeControllerEmptyObject(t *testing.T) {
	engine, token := newTestServer(t)
	for _, body := range []string{runtimeControllerBody, `{}`} {
		code, _ := send(t, engine, http.MethodPut, runtimeControllerPath, token, body)
		require.Equal(t, http.StatusOK, code)
	}

	code, got := send(t, engine, http.MethodGet, runtimeControllerPath, token, "")
	assert.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, defaultRuntimeControllerBody, got)
}

func TestSetRuntimeControllerRejectsBadInput(t *testing.T) {
	engine, token := newTestServer(t)
	code, _ := send(t, engine, http.MethodPut, runtimeControllerPath, token, runtimeControllerBody)
	require.Equal(t, http.StatusOK, code)

	for name, body := range map[string]string{
		"malformed JSON":               `{`,
		"duration as a string":         `{"rules":{"waitBudgetNs":"2ms"}}`,
		"empty class table":            `{"classes":{}}`,
		"priority too high":            `{"classes":{"latency-critical":{"priority":21,"timeSliceNs":2000000}}}`,
		"bounds cross preemption band": `{"classes":{"latency-critical":{"priority":10,"minPriority":9,"maxPriority":12,"timeSliceNs":2000000}}}`,
		"minPriority zero":             `{"classes":{"latency-critical":{"priority":10,"minPriority":0,"maxPriority":12,"timeSliceNs":2000000}}}`,
		"incomplete rules":             `{"rules":{"cooldownNs":1000000000}}`,
		"incomplete measure":           `{"measure":{"backgroundBudgetNs":4000000}}`,
		"rules, no measure":            `{"rules":{"waitBudgetNs":2000000,"backgroundBudgetNs":4000000,"maxAgeNs":5000000000}}`,
	} {
		t.Run(name, func(t *testing.T) {
			code, _ := send(t, engine, http.MethodPut, runtimeControllerPath, token, body)
			assert.Equal(t, http.StatusBadRequest, code)
			_, got := send(t, engine, http.MethodGet, runtimeControllerPath, token, "")
			assert.JSONEq(t, runtimeControllerBody, got, "the previous config stays active")
		})
	}
}

func TestSetRuntimeControllerReportsFieldError(t *testing.T) {
	engine, token := newTestServer(t)
	for _, tc := range []struct{ name, body, wantErr string }{
		{
			"one missing field",
			`{"rules":{"waitBudgetNs":2000000,"backgroundBudgetNs":4000000},
				"measure":{"backgroundBudgetNs":4000000,"feederWaitRatioBudget":0.4}}`,
			"rules.maxAgeNs is required",
		},
		{
			"two missing fields",
			`{"rules":{"waitBudgetNs":2000000,"backgroundBudgetNs":4000000},
				"measure":{"backgroundBudgetNs":4000000}}`,
			"rules.maxAgeNs is required; measure.feederWaitRatioBudget is required",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPut, runtimeControllerPath, strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.JSONEq(t, `{"success":false,"error":"Rejected runtime controller config: `+tc.wantErr+`"}`, rec.Body.String())
		})
	}
}

func TestListControllerDecisionsEmpty(t *testing.T) {
	engine, token := newTestServer(t)
	code, got := send(t, engine, http.MethodGet, decisionsPath, token, "")
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "[]", got, "an empty list, not null")
}
