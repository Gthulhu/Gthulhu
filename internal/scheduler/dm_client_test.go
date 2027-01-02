package scheduler

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Gthulhu/Gthulhu/internal/config"
	"github.com/Gthulhu/api/pkg/dmauth"
	"github.com/Gthulhu/plugin/plugin/util"
)

func TestDMClientSignsAsScheduler(t *testing.T) {
	t.Setenv("NODE_NAME", "node-a")
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	public := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	path := filepath.Join(t.TempDir(), "scheduler.key")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600); err != nil {
		t.Fatal(err)
	}
	// Any valid key does for the Manager's: this test only signs as the scheduler.
	verifier, err := dmauth.NewVerifier("node-a", public, public)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller, _, err := verifier.Verify(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if err != nil || caller != dmauth.Scheduler {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/api/v1/scheduling/strategies" {
			_, _ = w.Write([]byte(`{"success":true,"scheduling":[{"pid":7,"priority":3,"execution_time":1000}]}`))
		}
	}))
	defer server.Close()

	client, err := newDMClient(config.ApiConfig{Enabled: true, AuthEnabled: true, Url: server.URL, PrivateKeyPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.sendMetrics(server.URL, map[string]int{"nr_queued": 1}); err != nil {
		t.Error(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got := make(chan []util.SchedulingStrategy, 1)
	go pollPluginStrategies(ctx, client, server.URL, time.Hour, func(s []util.SchedulingStrategy) { got <- s })
	select {
	case s := <-got:
		if len(s) != 1 || s[0] != (util.SchedulingStrategy{PID: 7, Priority: 3, ExecutionTime: 1000}) {
			t.Errorf("unexpected strategies %+v", s)
		}
	case <-ctx.Done():
		t.Error("no strategies received")
	}
}

func TestNewDMClientWithoutCredentials(t *testing.T) {
	for name, api := range map[string]config.ApiConfig{
		"disabled": {Url: "http://127.0.0.1:1", PrivateKeyPath: "unused"},
		"no URL":   {Enabled: true},
		"no key":   {Enabled: true, AuthEnabled: true, Url: "http://127.0.0.1:1"},
	} {
		if client, err := newDMClient(api); err != nil || client != nil {
			t.Errorf("%s: got client %v, error %v", name, client, err)
		}
	}
	if _, err := newDMClient(config.ApiConfig{Enabled: true, AuthEnabled: true, Url: "http://127.0.0.1:1", PrivateKeyPath: "/does/not/exist"}); err == nil {
		t.Error("an unreadable key must be an error")
	}
}
