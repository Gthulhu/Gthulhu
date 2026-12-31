package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRuntimeStatusSeparatesFallbackFromConfiguredScheduler(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/status" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"data":{"applied":true,"configAvailable":true,"mode":"scx","schedulerName":"scx_layered","forcedEEVDFFallback":true}}`))
	}))
	defer server.Close()
	svc := &Service{daemonEndpoint: server.URL, daemonHTTPClient: server.Client()}
	got := svc.GetRuntimeConfigStatus(context.Background())
	require.True(t, got.Applied)
	require.NotNil(t, got.Config)
	require.Equal(t, "scx_layered", got.Config.SchedulerName)
	require.NotNil(t, got.ForcedEEVDFFallback)
	require.True(t, *got.ForcedEEVDFFallback)

	server.Close()
	svc.runtimeConfig = got.Config
	cached := svc.GetRuntimeConfigStatus(context.Background())
	require.True(t, cached.Applied)
	require.Nil(t, cached.ForcedEEVDFFallback, "cached config cannot confirm live fallback state")
}
