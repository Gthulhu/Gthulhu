package rest

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Gthulhu/api/manager/domain"
	"github.com/Gthulhu/api/manager/errs"
	"github.com/Gthulhu/api/manager/events"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type staticEventSource struct {
	data events.PollData
}

func (s staticEventSource) PollEvents(context.Context) events.PollData {
	return s.data
}

type fakeEventStreamService struct {
	domain.Service
	broker      *events.Broker
	closeCalled atomic.Bool
}

func (f *fakeEventStreamService) VerifyJWTToken(_ context.Context, tokenString string, _ domain.PermissionKey) (domain.Claims, domain.RolePolicy, error) {
	if tokenString != "valid-token" {
		return domain.Claims{}, domain.RolePolicy{}, errs.NewHTTPStatusError(http.StatusUnauthorized, "invalid token", nil)
	}
	return domain.Claims{UID: "0123456789abcdef01234567", TokenVersion: 1}, domain.RolePolicy{}, nil
}

func (f *fakeEventStreamService) StreamEvents(ctx context.Context, _ *domain.Claims, w http.ResponseWriter) error {
	return f.broker.Serve(ctx, w, events.Session{
		Permissions: map[domain.PermissionKey]bool{
			domain.PodPIDMappingRead:   true,
			domain.SchedulerConfigRead: true,
		},
	})
}

func (f *fakeEventStreamService) CloseEvents() {
	f.closeCalled.Store(true)
	f.broker.Close()
}

func newEventTestHandler(t *testing.T) (*Handler, *fakeEventStreamService) {
	t.Helper()
	source := staticEventSource{data: events.PollData{
		Nodes:      []*domain.Node{{Name: "node-a", Status: "Ready"}},
		NodesKnown: true,
		Scheduler: []events.SchedulerObservation{{
			Result: domain.RuntimeConfigApplyResult{NodeID: "node-a", Success: true, RestartCount: 1},
		}},
		SchedulerKnown: true,
	}}
	broker := events.NewBroker(source, events.Options{
		PollInterval:      time.Hour,
		HeartbeatInterval: 20 * time.Millisecond,
		RecheckInterval:   time.Hour,
		MaxStreamDuration: time.Hour,
		PollTimeout:       time.Second,
		WriteTimeout:      time.Second,
	})
	t.Cleanup(broker.Close)
	svc := &fakeEventStreamService{broker: broker}
	h := &Handler{Svc: svc}
	return h, svc
}

func TestEventsEndpointReturns401WithoutValidToken(t *testing.T) {
	h, _ := newEventTestHandler(t)
	engine := echo.New()
	h.SetupRoutes(engine)

	for _, header := range []string{"", "Basic abc", "Bearer wrong"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/events", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code, header)
	}
}

type lineStream struct {
	lines  chan string
	cancel context.CancelFunc
	resp   *http.Response
	client *http.Client
}

func openLineStream(t *testing.T, url, token string) *lineStream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	require.NoError(t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{}
	resp, err := client.Do(req)
	require.NoError(t, err)
	lines := make(chan string, 128)
	go func() {
		defer close(lines)
		reader := bufio.NewReader(resp.Body)
		for {
			line, readErr := reader.ReadString('\n')
			if len(line) > 0 {
				select {
				case lines <- strings.TrimRight(line, "\r\n"):
				case <-ctx.Done():
					return
				}
			}
			if readErr != nil {
				return
			}
		}
	}()
	stream := &lineStream{lines: lines, cancel: cancel, resp: resp, client: client}
	t.Cleanup(func() {
		cancel()
		_ = resp.Body.Close()
	})
	return stream
}

func readFrame(t *testing.T, stream *lineStream, timeout time.Duration) (string, map[string]any) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var eventName string
	var data string
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			t.Fatal("timed out reading SSE frame")
		}
		select {
		case line, ok := <-stream.lines:
			if !ok {
				t.Fatal("stream closed while reading frame")
			}
			if line == "" {
				if eventName == "" && data == "" {
					continue
				}
				var payload map[string]any
				require.NoError(t, json.Unmarshal([]byte(data), &payload))
				return eventName, payload
			}
			if strings.HasPrefix(line, "event: ") {
				eventName = strings.TrimPrefix(line, "event: ")
			}
			if strings.HasPrefix(line, "data: ") {
				data = strings.TrimPrefix(line, "data: ")
			}
		case <-time.After(remaining):
			t.Fatal("timed out reading SSE frame")
		}
	}
}

func TestEventsEndpointStreamsThroughMiddlewareAndShutsDown(t *testing.T) {
	h, svc := newEventTestHandler(t)
	engine := echo.New()
	h.SetupRoutes(engine)
	server := httptest.NewServer(engine)
	defer server.Close()

	stream := openLineStream(t, server.URL+"/api/v1/events", "valid-token")
	assert.Equal(t, "text/event-stream", stream.resp.Header.Get("Content-Type"))
	assert.Equal(t, "no-store", stream.resp.Header.Get("Cache-Control"))
	assert.Equal(t, "no", stream.resp.Header.Get("X-Accel-Buffering"))

	eventName, payload := readFrame(t, stream, 2*time.Second)
	assert.Equal(t, events.EventSnapshot, eventName)
	assert.Equal(t, float64(events.EventVersion), payload["v"])
	snapshot := payload["data"].(map[string]any)
	assert.Contains(t, snapshot, "nodes")
	assert.Contains(t, snapshot, "scheduler")

	// Heartbeat arrives while the request is still open, proving the middleware
	// flushes streaming responses instead of buffering them.
	heartbeat := false
	deadline := time.After(2 * time.Second)
	for !heartbeat {
		select {
		case line, ok := <-stream.lines:
			require.True(t, ok)
			if line == ": ping" {
				heartbeat = true
			}
		case <-deadline:
			t.Fatal("did not receive : ping heartbeat")
		}
	}

	start := time.Now()
	h.CloseEventStreams()
	require.True(t, svc.closeCalled.Load())
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		for range stream.lines {
		}
	}()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("stream did not close on shutdown")
	}
	assert.Less(t, time.Since(start), time.Second)

	// httptest server and engine shutdown should also return promptly now that
	// no stream is open.
	server.Close()
}

func TestLoggerResponseWriterFlushUnwrapAndBuffering(t *testing.T) {
	rec := httptest.NewRecorder()
	rw := NewResponseWriter(rec)
	rw.Header().Set("Content-Type", "text/event-stream")
	rw.WriteHeader(http.StatusOK)
	_, err := rw.Write([]byte("data: first\n\n"))
	require.NoError(t, err)
	rw.Flush()
	_, err = rw.Write([]byte("data: second\n\n"))
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, rw.statusCode)
	assert.Equal(t, 0, rw.responseBody.Len(), "streamed bodies must not be retained")
	assert.True(t, rec.Flushed)
	assert.Equal(t, "data: first\n\ndata: second\n\n", rec.Body.String())
	assert.Equal(t, http.ResponseWriter(rec), rw.Unwrap())

	recJSON := httptest.NewRecorder()
	rwJSON := NewResponseWriter(recJSON)
	rwJSON.Header().Set("Content-Type", "application/json")
	rwJSON.WriteHeader(http.StatusOK)
	_, err = rwJSON.Write([]byte(`{"ok":true}`))
	require.NoError(t, err)
	assert.Equal(t, `{"ok":true}`, rwJSON.responseBody.String())
}
