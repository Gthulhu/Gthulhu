// SPDX-FileCopyrightText: 2025 Gthulhu Team
//
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// useTempTokenDir keeps tests away from the user's real token file.
func useTempTokenDir(t *testing.T) {
	t.Helper()
	old := tokenDir
	tokenDir = t.TempDir()
	t.Cleanup(func() { tokenDir = old })
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// serve answers one expected method and path with resp, without authentication.
func serve(t *testing.T, method, path string, resp any, check func(*http.Request)) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method || r.URL.Path != path {
			t.Errorf("got %s %s, want %s %s", r.Method, r.URL.Path, method, path)
		}
		if check != nil {
			check(r)
		}
		writeJSON(w, http.StatusOK, resp)
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, false)
}

func TestGetStrategies(t *testing.T) {
	c := serve(t, http.MethodGet, "/api/v1/strategies/self", ListSchedulerStrategiesResponse{
		Success: true,
		Data:    ListSchedulerStrategiesData{Strategies: []ScheduleStrategy{{ID: "abc", Priority: 1}}},
	}, nil)
	resp, err := c.GetStrategies()
	if err != nil {
		t.Fatalf("GetStrategies failed: %v", err)
	}
	if len(resp.Data.Strategies) != 1 || resp.Data.Strategies[0].ID != "abc" {
		t.Errorf("unexpected strategies: %+v", resp.Data.Strategies)
	}
}

func TestCreateStrategy(t *testing.T) {
	c := serve(t, http.MethodPost, "/api/v1/strategies", EmptyDataResponse{Success: true}, func(r *http.Request) {
		var req CreateScheduleStrategyRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if req.StrategyNamespace != "ns" || req.Priority != 5 {
			t.Errorf("unexpected request: %+v", req)
		}
	})
	if _, err := c.CreateStrategy(&CreateScheduleStrategyRequest{StrategyNamespace: "ns", Priority: 5}); err != nil {
		t.Fatalf("CreateStrategy failed: %v", err)
	}
}

func TestDeleteStrategy(t *testing.T) {
	c := serve(t, http.MethodDelete, "/api/v1/strategies", EmptyDataResponse{Success: true}, func(r *http.Request) {
		var req DeleteScheduleStrategyRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if req.StrategyID != "abc" {
			t.Errorf("unexpected strategy ID %q", req.StrategyID)
		}
	})
	if _, err := c.DeleteStrategy("abc"); err != nil {
		t.Fatalf("DeleteStrategy failed: %v", err)
	}
}

func TestGetMetrics(t *testing.T) {
	c := serve(t, http.MethodGet, "/api/v1/metrics", MetricsResponse{Success: true, Data: &BssData{NrQueued: 10}}, nil)
	resp, err := c.GetMetrics()
	if err != nil {
		t.Fatalf("GetMetrics failed: %v", err)
	}
	if resp.Data == nil || resp.Data.NrQueued != 10 {
		t.Errorf("unexpected metrics: %+v", resp.Data)
	}
}

func TestGetPodPIDs(t *testing.T) {
	c := serve(t, http.MethodGet, "/api/v1/pods/pids", GetPodsPIDsResponse{
		Success: true,
		Data:    GetPodsPIDsData{Pods: []PodInfo{{PodUID: "pod-1", Processes: []PodProcess{{PID: 42}}}}},
	}, nil)
	resp, err := c.GetPodPIDs()
	if err != nil {
		t.Fatalf("GetPodPIDs failed: %v", err)
	}
	if len(resp.Data.Pods) != 1 || len(resp.Data.Pods[0].Processes) != 1 || resp.Data.Pods[0].Processes[0].PID != 42 {
		t.Errorf("unexpected pods: %+v", resp.Data.Pods)
	}
}

func TestNewClient(t *testing.T) {
	useTempTokenDir(t)
	c := NewClient("http://example.com/", true)
	if c.baseURL != "http://example.com" {
		t.Errorf("expected trailing slash trimmed, got %q", c.baseURL)
	}
	if !c.authEnabled {
		t.Error("expected authEnabled=true")
	}
}

// ---------------------------------------------------------------------------
// Authentication
// ---------------------------------------------------------------------------

// fakeManager mimics the Manager's sessions: only the newest access token is
// accepted, and each refresh token works once.
type fakeManager struct {
	*httptest.Server
	ttl       time.Duration
	n         int
	access    string
	refresh   string
	refreshes int
	bodies    []string
}

func newFakeManager(t *testing.T, ttl time.Duration) *fakeManager {
	t.Helper()
	useTempTokenDir(t)
	m := &fakeManager{ttl: ttl}
	m.Server = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.Close)
	return m
}

func (m *fakeManager) issue(w http.ResponseWriter) {
	m.n++
	claims := fmt.Sprintf(`{"exp":%d,"n":%d}`, time.Now().Add(m.ttl).Unix(), m.n)
	m.access = "h." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".s"
	m.refresh = fmt.Sprintf("refresh-%d", m.n)
	writeJSON(w, http.StatusOK, LoginResponse{Success: true, Data: LoginData{Token: m.access, RefreshToken: m.refresh}})
}

func (m *fakeManager) handle(w http.ResponseWriter, r *http.Request) {
	unauthorized := func() { writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "invalid token"}) }
	switch r.URL.Path {
	case "/api/v1/auth/login":
		m.issue(w)
	case "/api/v1/auth/refresh", "/api/v1/auth/logout":
		var req RefreshTokenRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if m.refresh == "" || req.RefreshToken != m.refresh {
			unauthorized()
			return
		}
		if strings.HasSuffix(r.URL.Path, "logout") {
			m.refresh = ""
			writeJSON(w, http.StatusOK, EmptyDataResponse{Success: true})
			return
		}
		m.refreshes++
		m.issue(w)
	default:
		if r.Header.Get("Authorization") != "Bearer "+m.access {
			unauthorized()
			return
		}
		var req CreateScheduleStrategyRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		m.bodies = append(m.bodies, req.StrategyNamespace)
		writeJSON(w, http.StatusOK, EmptyDataResponse{Success: true})
	}
}

func login(t *testing.T, m *fakeManager) *Client {
	t.Helper()
	c := NewClient(m.URL, true)
	if _, err := c.Login("u", "p"); err != nil {
		t.Fatalf("login: %v", err)
	}
	return c
}

func TestFreshTokenIsReusedAcrossProcesses(t *testing.T) {
	m := newFakeManager(t, time.Minute)
	login(t, m)
	if _, err := NewClient(m.URL, true).GetStrategies(); err != nil {
		t.Fatal(err)
	}
	if m.refreshes != 0 {
		t.Errorf("got %d refreshes, want 0", m.refreshes)
	}
}

func TestExpiredTokenIsRefreshedAndPersisted(t *testing.T) {
	m := newFakeManager(t, -time.Second) // expired as soon as it is issued
	login(t, m)
	// Every new process must use the refresh token stored by the previous one.
	for i := 1; i <= 3; i++ {
		if _, err := NewClient(m.URL, true).GetStrategies(); err != nil {
			t.Fatalf("process %d: %v", i, err)
		}
		if m.refreshes != i {
			t.Fatalf("got %d refreshes, want %d", m.refreshes, i)
		}
	}
}

func TestRejectedTokenIsRefreshedAndRequestResent(t *testing.T) {
	m := newFakeManager(t, time.Hour)
	c := login(t, m)
	m.access = "rotated" // the client still believes its token is valid
	if _, err := c.CreateStrategy(&CreateScheduleStrategyRequest{StrategyNamespace: "ns"}); err != nil {
		t.Fatal(err)
	}
	if m.refreshes != 1 || len(m.bodies) != 1 || m.bodies[0] != "ns" {
		t.Errorf("refreshes=%d bodies=%q", m.refreshes, m.bodies)
	}
}

func TestRefreshLostToAnotherProcess(t *testing.T) {
	m := newFakeManager(t, time.Hour)
	first := login(t, m)
	second := NewClient(m.URL, true)
	if err := first.refresh(); err != nil {
		t.Fatal(err)
	}
	if _, err := second.GetStrategies(); err != nil {
		t.Fatalf("second process: %v", err)
	}
	if m.refreshes != 1 {
		t.Errorf("got %d refreshes, want 1", m.refreshes)
	}
}

func TestRevokedSessionAsksForLogin(t *testing.T) {
	m := newFakeManager(t, -time.Second)
	c := login(t, m)
	m.refresh = ""
	_, err := c.GetStrategies()
	if err == nil || !strings.Contains(err.Error(), "auth login") {
		t.Errorf("got %v, want a login hint", err)
	}
}

func TestTokensAreNotSentToAnotherServer(t *testing.T) {
	m := newFakeManager(t, time.Hour)
	login(t, m)
	other := NewClient("http://other.example", true)
	if other.token != "" || other.refreshToken != "" {
		t.Error("tokens of one server were loaded for another")
	}
}

func TestLogoutRevokesAndClears(t *testing.T) {
	m := newFakeManager(t, time.Hour)
	login(t, m)
	if err := NewClient(m.URL, true).Logout(); err != nil {
		t.Fatal(err)
	}
	if m.refresh != "" {
		t.Error("session was not revoked on the server")
	}
	if stored, err := LoadToken(m.URL); err != nil || stored != nil {
		t.Errorf("token still stored: %v, %v", stored, err)
	}
}

func TestTokenFileMode(t *testing.T) {
	m := newFakeManager(t, time.Hour)
	login(t, m)
	path, _ := getTokenFilePath()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("got mode %o, want 600", info.Mode().Perm())
	}
}
