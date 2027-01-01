package events

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Gthulhu/api/manager/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeSource struct {
	mu            sync.RWMutex
	data          PollData
	polls         atomic.Int64
	currentPolls  atomic.Int64
	maxConcurrent atomic.Int64
	pollDelay     time.Duration
}

func (f *fakeSource) PollEvents(ctx context.Context) PollData {
	f.polls.Add(1)
	current := f.currentPolls.Add(1)
	for {
		max := f.maxConcurrent.Load()
		if current <= max || f.maxConcurrent.CompareAndSwap(max, current) {
			break
		}
	}
	defer f.currentPolls.Add(-1)
	if f.pollDelay > 0 {
		timer := time.NewTimer(f.pollDelay)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
		}
	}
	f.mu.RLock()
	data := f.data
	f.mu.RUnlock()
	return data
}

func (f *fakeSource) setData(data PollData) {
	f.mu.Lock()
	f.data = data
	f.mu.Unlock()
}

type sseFrame struct {
	id      string
	event   string
	data    map[string]any
	payload map[string]any
}

type sseStream struct {
	t      *testing.T
	ctx    context.Context
	cancel context.CancelFunc
	resp   *http.Response
	lines  chan string
	client *http.Client
}

func startSSEStream(t *testing.T, broker *Broker, session Session) *sseStream {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = broker.Serve(r.Context(), w, session)
	}))
	transport := &http.Transport{}
	client := &http.Client{Transport: transport}
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	require.NoError(t, err)
	resp, err := client.Do(req)
	require.NoError(t, err)
	lines := make(chan string, 256)
	go func() {
		defer close(lines)
		reader := bufio.NewReader(resp.Body)
		for {
			line, readErr := reader.ReadString('\n')
			if len(line) > 0 {
				line = strings.TrimRight(line, "\r\n")
				select {
				case lines <- line:
				case <-ctx.Done():
					return
				}
			}
			if readErr != nil {
				return
			}
		}
	}()
	stream := &sseStream{t: t, ctx: ctx, cancel: cancel, resp: resp, lines: lines, client: client}
	t.Cleanup(func() {
		stream.close()
		server.Close()
	})
	return stream
}

func (s *sseStream) close() {
	s.cancel()
	_ = s.resp.Body.Close()
	s.client.CloseIdleConnections()
}

func (s *sseStream) nextLine(timeout time.Duration) (string, bool) {
	s.t.Helper()
	select {
	case line, ok := <-s.lines:
		return line, ok
	case <-time.After(timeout):
		return "", false
	}
}

func (s *sseStream) nextFrame(timeout time.Duration) *sseFrame {
	s.t.Helper()
	deadline := time.Now().Add(timeout)
	frame := &sseFrame{}
	hasField := false
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil
		}
		line, ok := s.nextLine(remaining)
		if !ok {
			if frame.id != "" || frame.event != "" || hasField {
				s.t.Fatalf("stream closed mid-frame: %+v", frame)
			}
			return nil
		}
		if line == "" {
			if !hasField && frame.event == "" {
				continue
			}
			var envelope map[string]any
			if err := json.Unmarshal([]byte(strings.Join(frameLines(frame), "\n")), &envelope); err == nil {
				frame.payload = envelope
			}
			return frame
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		switch {
		case strings.HasPrefix(line, "id: "):
			frame.id = strings.TrimPrefix(line, "id: ")
		case strings.HasPrefix(line, "event: "):
			frame.event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			hasField = true
			frame.addData(strings.TrimPrefix(line, "data: "))
		}
	}
}

func frameLines(frame *sseFrame) []string {
	if frame.data == nil {
		return nil
	}
	if raw, ok := frame.data["__raw"].(string); ok {
		return []string{raw}
	}
	return nil
}

// addData stores the raw data lines in a side map so multi-line frames can be
// decoded. Frames in tests always have a single data line.
func (f *sseFrame) addData(line string) {
	if f.data == nil {
		f.data = map[string]any{}
	}
	f.data["__raw"] = line
	var payload map[string]any
	if err := json.Unmarshal([]byte(line), &payload); err == nil {
		f.payload = payload
	}
}

func (s *sseStream) waitClosed(timeout time.Duration) bool {
	s.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false
		}
		select {
		case _, ok := <-s.lines:
			if !ok {
				return true
			}
		case <-time.After(remaining):
			return false
		}
	}
}

func waitFor(t *testing.T, timeout time.Duration, condition func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return condition()
}

func samplePollData() PollData {
	result := domain.RuntimeConfigApplyResult{
		NodeID:        "node-a",
		Host:          "10.0.0.1",
		Success:       true,
		ConfigVersion: "v1",
		RestartCount:  1,
	}
	return PollData{
		Nodes:          []*domain.Node{{Name: "node-a", Status: "Ready"}},
		NodesKnown:     true,
		Scheduler:      []SchedulerObservation{schedulerObservation("node-a", result)},
		SchedulerKnown: true,
	}
}

func TestBrokerSnapshotFirstHeartbeatHeadersAndShutdown(t *testing.T) {
	source := &fakeSource{}
	source.setData(samplePollData())
	options := Options{
		PollInterval:      time.Hour,
		HeartbeatInterval: 20 * time.Millisecond,
		RecheckInterval:   time.Hour,
		MaxStreamDuration: time.Hour,
		PollTimeout:       time.Second,
		WriteTimeout:      time.Second,
	}
	broker := NewBroker(source, options)
	t.Cleanup(broker.Close)
	session := Session{Permissions: map[domain.PermissionKey]bool{
		domain.PodPIDMappingRead:   true,
		domain.SchedulerConfigRead: true,
	}}
	stream := startSSEStream(t, broker, session)
	assert.Equal(t, "text/event-stream", stream.resp.Header.Get("Content-Type"))
	assert.Equal(t, "no-store", stream.resp.Header.Get("Cache-Control"))
	assert.Equal(t, "no", stream.resp.Header.Get("X-Accel-Buffering"))

	frame := stream.nextFrame(time.Second)
	require.NotNil(t, frame)
	assert.Equal(t, EventSnapshot, frame.event)
	assert.True(t, strings.HasPrefix(frame.id, broker.prefix+"-"), frame.id)
	require.NotNil(t, frame.payload)
	assert.Equal(t, float64(EventVersion), frame.payload["v"])
	assert.Equal(t, SeverityInfo, frame.payload["severity"])
	_, err := time.Parse(time.RFC3339, frame.payload["time"].(string))
	require.NoError(t, err)
	snapshot := frame.payload["data"].(map[string]any)
	nodes := snapshot["nodes"].([]any)
	require.Len(t, nodes, 1)
	scheduler := snapshot["scheduler"].([]any)
	require.Len(t, scheduler, 1)

	// Next line should be the heartbeat comment.
	line, ok := stream.nextLine(time.Second)
	require.True(t, ok)
	if !strings.HasPrefix(line, ": ping") {
		// Skip any unexpected event frame lines until the heartbeat.
		for ok && !strings.HasPrefix(line, ": ping") {
			line, ok = stream.nextLine(time.Second)
			if !ok {
				break
			}
		}
	}
	assert.Equal(t, ": ping", line)

	start := time.Now()
	broker.Close()
	require.True(t, stream.waitClosed(time.Second))
	assert.Less(t, time.Since(start), time.Second)
}

func TestBrokerPermissionFiltering(t *testing.T) {
	source := &fakeSource{}
	source.setData(samplePollData())
	broker := NewBroker(source, Options{PollInterval: time.Hour, PollTimeout: time.Second})
	t.Cleanup(broker.Close)

	adminSession := Session{Permissions: map[domain.PermissionKey]bool{
		domain.PodPIDMappingRead:   true,
		domain.SchedulerConfigRead: true,
	}}
	userSession := Session{Permissions: map[domain.PermissionKey]bool{
		domain.PodPIDMappingRead: true,
	}}
	admin := startSSEStream(t, broker, adminSession)
	user := startSSEStream(t, broker, userSession)

	adminSnapshot := admin.nextFrame(time.Second)
	require.NotNil(t, adminSnapshot)
	adminData := adminSnapshot.payload["data"].(map[string]any)
	assert.Contains(t, adminData, "nodes")
	assert.Contains(t, adminData, "scheduler")

	userSnapshot := user.nextFrame(time.Second)
	require.NotNil(t, userSnapshot)
	userData := userSnapshot.payload["data"].(map[string]any)
	assert.Contains(t, userData, "nodes")
	assert.NotContains(t, userData, "scheduler")

	broker.Publish(Event{
		Type:       EventSchedulerRestarted,
		Severity:   SeverityWarning,
		NodeID:     "node-a",
		Permission: domain.SchedulerConfigRead,
		Data:       SchedulerRestartedData{RestartCount: 2, LastError: "exit"},
	})
	broker.Publish(Event{
		Type:       EventNodeReadiness,
		Severity:   SeverityWarning,
		NodeID:     "node-a",
		Permission: domain.PodPIDMappingRead,
		Data:       NodeReadinessData{Status: "NotReady"},
	})

	adminFirst := admin.nextFrame(time.Second)
	require.NotNil(t, adminFirst)
	assert.Equal(t, EventSchedulerRestarted, adminFirst.event)
	adminSecond := admin.nextFrame(time.Second)
	require.NotNil(t, adminSecond)
	assert.Equal(t, EventNodeReadiness, adminSecond.event)

	userFrame := user.nextFrame(time.Second)
	require.NotNil(t, userFrame)
	assert.Equal(t, EventNodeReadiness, userFrame.event)
	assert.Nil(t, user.nextFrame(100*time.Millisecond), "user without scheduler_config.read must not receive scheduler events")
}

func TestBrokerRecheckRoleRemovalAndRevocation(t *testing.T) {
	source := &fakeSource{}
	source.setData(PollData{})
	broker := NewBroker(source, Options{
		PollInterval:      time.Hour,
		HeartbeatInterval: time.Hour,
		RecheckInterval:   20 * time.Millisecond,
		MaxStreamDuration: time.Hour,
		PollTimeout:       time.Second,
	})
	t.Cleanup(broker.Close)

	var mu sync.Mutex
	permissions := map[domain.PermissionKey]bool{
		domain.PodPIDMappingRead:   true,
		domain.SchedulerConfigRead: true,
	}
	valid := true
	var rechecks atomic.Int64
	session := Session{
		Permissions: permissions,
		Recheck: func(context.Context) (RecheckResult, error) {
			rechecks.Add(1)
			mu.Lock()
			defer mu.Unlock()
			copied := make(map[domain.PermissionKey]bool, len(permissions))
			for k, v := range permissions {
				copied[k] = v
			}
			return RecheckResult{Valid: valid, Permissions: copied}, nil
		},
	}
	stream := startSSEStream(t, broker, session)
	require.NotNil(t, stream.nextFrame(time.Second))

	// Remove scheduler_config.read via role change.
	mu.Lock()
	permissions = map[domain.PermissionKey]bool{domain.PodPIDMappingRead: true}
	mu.Unlock()
	require.True(t, waitFor(t, time.Second, func() bool { return rechecks.Load() >= 2 }))

	broker.Publish(Event{
		Type:       EventSchedulerRestarted,
		Severity:   SeverityWarning,
		NodeID:     "node-a",
		Permission: domain.SchedulerConfigRead,
		Data:       SchedulerRestartedData{RestartCount: 2},
	})
	broker.Publish(Event{
		Type:       EventNodeReadiness,
		Severity:   SeverityWarning,
		NodeID:     "node-a",
		Permission: domain.PodPIDMappingRead,
		Data:       NodeReadinessData{Status: "NotReady"},
	})
	frame := stream.nextFrame(time.Second)
	require.NotNil(t, frame)
	assert.Equal(t, EventNodeReadiness, frame.event)
	assert.Nil(t, stream.nextFrame(80*time.Millisecond))

	// Revoke the session; the stream must close on the next recheck.
	mu.Lock()
	valid = false
	mu.Unlock()
	start := time.Now()
	require.True(t, stream.waitClosed(time.Second))
	assert.Less(t, time.Since(start), time.Second)
}

func TestBrokerMaxStreamDurationClosesStream(t *testing.T) {
	source := &fakeSource{}
	source.setData(PollData{})
	broker := NewBroker(source, Options{
		PollInterval:      time.Hour,
		HeartbeatInterval: time.Hour,
		RecheckInterval:   time.Hour,
		MaxStreamDuration: 50 * time.Millisecond,
		PollTimeout:       time.Second,
	})
	t.Cleanup(broker.Close)
	stream := startSSEStream(t, broker, Session{})
	require.NotNil(t, stream.nextFrame(time.Second))
	require.True(t, stream.waitClosed(time.Second))
}

func TestBrokerPollerOnlyWithClientsAndShared(t *testing.T) {
	source := &fakeSource{
		data: PollData{NodesKnown: true, SchedulerKnown: true},
	}
	source.pollDelay = 10 * time.Millisecond
	broker := NewBroker(source, Options{
		PollInterval:      30 * time.Millisecond,
		HeartbeatInterval: time.Hour,
		RecheckInterval:   time.Hour,
		MaxStreamDuration: time.Hour,
		PollTimeout:       time.Second,
	})
	t.Cleanup(broker.Close)

	time.Sleep(90 * time.Millisecond)
	assert.Equal(t, int64(0), source.polls.Load(), "no polling without clients")

	first := startSSEStream(t, broker, Session{})
	require.NotNil(t, first.nextFrame(time.Second))
	require.True(t, waitFor(t, time.Second, func() bool { return source.polls.Load() >= 2 }))

	second := startSSEStream(t, broker, Session{})
	require.NotNil(t, second.nextFrame(time.Second))
	before := source.polls.Load()
	time.Sleep(200 * time.Millisecond)
	after := source.polls.Load()
	assert.Greater(t, after, before)
	assert.LessOrEqual(t, after-before, int64(9), "clients must share one poller")
	assert.Equal(t, int64(1), source.maxConcurrent.Load(), "poller must not run two polls concurrently")

	first.close()
	second.close()
	require.True(t, waitFor(t, time.Second, func() bool {
		broker.clientsMu.Lock()
		clients := len(broker.clients)
		broker.clientsMu.Unlock()
		broker.pollerMu.Lock()
		running := broker.running
		broker.pollerMu.Unlock()
		return clients == 0 && !running
	}))
	stoppedAt := source.polls.Load()
	time.Sleep(120 * time.Millisecond)
	assert.Equal(t, stoppedAt, source.polls.Load(), "poller must stop after last client disconnects")
}

type blockingWriter struct {
	header          http.Header
	mu              sync.Mutex
	body            bytes.Buffer
	written         atomic.Int64
	snapshotWritten chan struct{}
	blockStarted    chan struct{}
	allowWrite      chan struct{}
	blockOnce       sync.Once
	unblockOnce     sync.Once
}

func newBlockingWriter() *blockingWriter {
	return &blockingWriter{
		header:          http.Header{},
		snapshotWritten: make(chan struct{}),
		blockStarted:    make(chan struct{}),
		allowWrite:      make(chan struct{}),
	}
}

func (w *blockingWriter) Header() http.Header { return w.header }
func (w *blockingWriter) WriteHeader(int)     {}
func (w *blockingWriter) Flush()              {}
func (w *blockingWriter) Write(p []byte) (int, error) {
	w.written.Add(int64(len(p)))
	if strings.Contains(string(p), "event: snapshot") {
		w.mu.Lock()
		w.body.Write(p)
		w.mu.Unlock()
		select {
		case <-w.snapshotWritten:
		default:
			close(w.snapshotWritten)
		}
		return len(p), nil
	}
	w.blockOnce.Do(func() {
		close(w.blockStarted)
		<-w.allowWrite
	})
	w.mu.Lock()
	w.body.Write(p)
	w.mu.Unlock()
	return len(p), nil
}

func (w *blockingWriter) release() {
	w.unblockOnce.Do(func() { close(w.allowWrite) })
}

func TestBrokerSlowClientDoesNotBlockOthersAndOverflows(t *testing.T) {
	source := &fakeSource{}
	source.setData(PollData{})
	broker := NewBroker(source, Options{
		PollInterval:      time.Hour,
		HeartbeatInterval: time.Hour,
		RecheckInterval:   time.Hour,
		MaxStreamDuration: time.Hour,
		PollTimeout:       time.Second,
		WriteTimeout:      time.Hour,
		QueueSize:         3,
	})
	t.Cleanup(broker.Close)

	slowWriter := newBlockingWriter()
	slowDone := make(chan struct{})
	slowSession := Session{Permissions: map[domain.PermissionKey]bool{domain.SchedulerConfigRead: true}}
	go func() {
		defer close(slowDone)
		_ = broker.Serve(context.Background(), slowWriter, slowSession)
	}()
	select {
	case <-slowWriter.snapshotWritten:
	case <-time.After(time.Second):
		t.Fatal("slow client did not receive snapshot")
	}

	fastSession := Session{Permissions: map[domain.PermissionKey]bool{domain.SchedulerConfigRead: true}}
	fast := startSSEStream(t, broker, fastSession)
	require.NotNil(t, fast.nextFrame(time.Second))

	event := func(count int64) Event {
		return Event{
			Type:       EventSchedulerRestarted,
			Severity:   SeverityWarning,
			NodeID:     "node-a",
			Permission: domain.SchedulerConfigRead,
			Data:       SchedulerRestartedData{RestartCount: count},
		}
	}
	broker.Publish(event(1))
	select {
	case <-slowWriter.blockStarted:
	case <-time.After(time.Second):
		t.Fatal("slow client did not block on write")
	}
	require.NotNil(t, fast.nextFrame(time.Second))

	const rest = 10
	for i := int64(2); i < 2+rest; i++ {
		broker.Publish(event(i))
		// Give the fast client's writer goroutine a chance to drain so only
		// the intentionally blocked client overflows its bounded queue.
		time.Sleep(2 * time.Millisecond)
	}
	for i := 0; i < rest; i++ {
		frame := fast.nextFrame(time.Second)
		require.NotNil(t, frame, "fast client missed event %d", i)
		assert.Equal(t, EventSchedulerRestarted, frame.event)
	}

	// The overflowing slow client is removed from the hub without waiting for
	// its blocked write.
	require.True(t, waitFor(t, time.Second, func() bool {
		broker.clientsMu.Lock()
		defer broker.clientsMu.Unlock()
		return len(broker.clients) == 1
	}))
	slowWriter.release()
	select {
	case <-slowDone:
	case <-time.After(time.Second):
		t.Fatal("slow client stream did not exit after overflow")
	}
}

func TestBrokerDisconnectLeavesNoGoroutines(t *testing.T) {
	source := &fakeSource{}
	source.setData(PollData{NodesKnown: true, SchedulerKnown: true})
	broker := NewBroker(source, Options{
		PollInterval:      time.Hour,
		HeartbeatInterval: time.Hour,
		RecheckInterval:   time.Hour,
		MaxStreamDuration: time.Hour,
		PollTimeout:       time.Second,
	})
	t.Cleanup(broker.Close)

	// Warm up the test HTTP server before taking the goroutine baseline.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = broker.Serve(r.Context(), w, Session{})
	}))
	defer server.Close()
	warm := startSSEOnServer(t, server)
	require.NotNil(t, warm.nextFrame(time.Second))
	warm.close()
	require.True(t, waitFor(t, time.Second, func() bool { return !broker.hasClients() && !brokerPolling(broker) }))
	time.Sleep(30 * time.Millisecond)
	baseline := runtime.NumGoroutine()

	for i := 0; i < 5; i++ {
		stream := startSSEOnServer(t, server)
		require.NotNil(t, stream.nextFrame(time.Second))
		stream.close()
	}
	require.True(t, waitFor(t, time.Second, func() bool { return !broker.hasClients() && !brokerPolling(broker) }))
	deadline := time.Now().Add(2 * time.Second)
	for {
		runtime.GC()
		if runtime.NumGoroutine() <= baseline+2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutine leak after disconnect: baseline=%d now=%d", baseline, runtime.NumGoroutine())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func brokerPolling(b *Broker) bool {
	b.pollerMu.Lock()
	defer b.pollerMu.Unlock()
	return b.running
}

func startSSEOnServer(t *testing.T, server *httptest.Server) *sseStream {
	t.Helper()
	transport := &http.Transport{}
	client := &http.Client{Transport: transport}
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	require.NoError(t, err)
	resp, err := client.Do(req)
	require.NoError(t, err)
	lines := make(chan string, 64)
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
	stream := &sseStream{t: t, ctx: ctx, cancel: cancel, resp: resp, lines: lines, client: client}
	t.Cleanup(stream.close)
	return stream
}

func TestBrokerOverlappingStopRelaunchesWithCurrentGeneration(t *testing.T) {
	source := &fakeSource{}
	source.setData(PollData{NodesKnown: true, SchedulerKnown: true})
	broker := NewBroker(source, Options{
		PollInterval:      time.Hour,
		HeartbeatInterval: time.Hour,
		RecheckInterval:   time.Hour,
		MaxStreamDuration: time.Hour,
		PollTimeout:       time.Second,
	})
	t.Cleanup(broker.Close)

	// Put the broker in the running state with a controllable poller done
	// channel so two stop transitions overlap deterministically.
	broker.pollerMu.Lock()
	broker.resetStateLocked()
	done := make(chan struct{})
	broker.running = true
	broker.cancel = func() {}
	broker.done = done
	broker.pollerMu.Unlock()

	var stops sync.WaitGroup
	stops.Add(2)
	for i := 0; i < 2; i++ {
		go func() {
			defer stops.Done()
			broker.stopPoller()
		}()
	}
	require.True(t, waitFor(t, time.Second, func() bool {
		broker.stateMu.RLock()
		defer broker.stateMu.RUnlock()
		return broker.generation >= 2
	}))
	// Give the second stop call time to overlap the first one.
	time.Sleep(25 * time.Millisecond)

	c := newClient(4, nil)
	added := make(chan bool, 1)
	go func() { added <- broker.addClient(c) }()
	require.True(t, waitFor(t, time.Second, broker.hasClients))
	close(done)
	require.True(t, <-added)
	stops.Wait()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	data, err := broker.waitForSnapshot(ctx, c)
	require.NoError(t, err)
	assert.True(t, data.NodesKnown)
	assert.True(t, data.SchedulerKnown)
	assert.Greater(t, source.polls.Load(), int64(0))

	broker.stateMu.RLock()
	generation := broker.generation
	broker.stateMu.RUnlock()
	assert.Equal(t, uint64(2), generation, "overlapping stops must not reset the generation twice")
}

func TestBrokerResetWakesSnapshotWaiters(t *testing.T) {
	broker := NewBroker(&fakeSource{}, Options{
		PollInterval: time.Hour,
		PollTimeout:  time.Second,
	})
	t.Cleanup(broker.Close)

	broker.pollerMu.Lock()
	broker.resetStateLocked()
	broker.pollerMu.Unlock()

	c := newClient(4, nil)
	type snapshotResult struct {
		data PollData
		err  error
	}
	results := make(chan snapshotResult, 1)
	go func() {
		data, err := broker.waitForSnapshot(context.Background(), c)
		results <- snapshotResult{data: data, err: err}
	}()
	// Let the waiter capture the current ready channel before it is replaced.
	time.Sleep(25 * time.Millisecond)

	broker.pollerMu.Lock()
	generation := broker.resetStateLocked()
	broker.pollerMu.Unlock()
	time.Sleep(25 * time.Millisecond)
	broker.applyPollData(generation, PollData{NodesKnown: true, SchedulerKnown: true})

	select {
	case result := <-results:
		require.NoError(t, result.err)
		assert.True(t, result.data.NodesKnown)
	case <-time.After(time.Second):
		t.Fatal("snapshot waiter did not wake after readyCh replacement")
	}
}

func TestBrokerRecheckContextIsBoundedAndCanceledOnShutdown(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		source := &fakeSource{}
		source.setData(PollData{})
		broker := NewBroker(source, Options{
			PollInterval:      time.Hour,
			HeartbeatInterval: time.Hour,
			RecheckInterval:   10 * time.Millisecond,
			RecheckTimeout:    40 * time.Millisecond,
			MaxStreamDuration: time.Hour,
			PollTimeout:       time.Second,
		})
		t.Cleanup(broker.Close)

		started := make(chan struct{})
		var once sync.Once
		recheckErr := make(chan error, 1)
		stream := startSSEStream(t, broker, Session{
			Recheck: func(ctx context.Context) (RecheckResult, error) {
				if _, ok := ctx.Deadline(); !ok {
					recheckErr <- context.DeadlineExceeded
					return RecheckResult{}, context.DeadlineExceeded
				}
				once.Do(func() { close(started) })
				<-ctx.Done()
				recheckErr <- ctx.Err()
				return RecheckResult{}, ctx.Err()
			},
		})
		require.NotNil(t, stream.nextFrame(time.Second))
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("recheck did not start")
		}
		select {
		case err := <-recheckErr:
			assert.ErrorIs(t, err, context.DeadlineExceeded)
		case <-time.After(time.Second):
			t.Fatal("recheck context was not bounded by RecheckTimeout")
		}
		start := time.Now()
		require.True(t, stream.waitClosed(time.Second))
		assert.Less(t, time.Since(start), time.Second)
	})

	t.Run("shutdown", func(t *testing.T) {
		source := &fakeSource{}
		source.setData(PollData{})
		broker := NewBroker(source, Options{
			PollInterval:      time.Hour,
			HeartbeatInterval: time.Hour,
			RecheckInterval:   10 * time.Millisecond,
			RecheckTimeout:    time.Hour,
			MaxStreamDuration: time.Hour,
			PollTimeout:       time.Second,
		})
		t.Cleanup(broker.Close)

		started := make(chan struct{})
		var once sync.Once
		canceled := make(chan error, 1)
		stream := startSSEStream(t, broker, Session{
			Recheck: func(ctx context.Context) (RecheckResult, error) {
				once.Do(func() { close(started) })
				<-ctx.Done()
				canceled <- ctx.Err()
				return RecheckResult{}, ctx.Err()
			},
		})
		require.NotNil(t, stream.nextFrame(time.Second))
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("recheck did not start")
		}
		broker.Close()
		select {
		case err := <-canceled:
			assert.ErrorIs(t, err, context.Canceled)
		case <-time.After(time.Second):
			t.Fatal("broker shutdown did not cancel the recheck context")
		}
		require.True(t, stream.waitClosed(time.Second))
	})
}

func TestBrokerPreSnapshotOverflowCancelsSnapshotWait(t *testing.T) {
	source := &fakeSource{pollDelay: time.Hour}
	broker := NewBroker(source, Options{
		PollInterval:      time.Hour,
		HeartbeatInterval: time.Hour,
		RecheckInterval:   time.Hour,
		MaxStreamDuration: time.Hour,
		PollTimeout:       time.Hour,
		WriteTimeout:      time.Second,
		QueueSize:         1,
	})
	t.Cleanup(broker.Close)

	writer := newBlockingWriter()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = broker.Serve(context.Background(), writer, Session{
			Permissions: map[domain.PermissionKey]bool{domain.SchedulerConfigRead: true},
		})
	}()
	require.True(t, waitFor(t, time.Second, broker.hasClients))

	event := Event{
		Type:       EventSchedulerRestarted,
		Severity:   SeverityWarning,
		NodeID:     "node-a",
		Permission: domain.SchedulerConfigRead,
		Data:       SchedulerRestartedData{RestartCount: 1},
	}
	broker.Publish(event)
	broker.Publish(event)

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("pre-snapshot overflow did not cancel waitForSnapshot")
	}
	assert.Equal(t, int64(0), writer.written.Load(), "overflowed client must not receive a snapshot")
}

func TestBrokerMaxDurationCancelsStalledRecheck(t *testing.T) {
	source := &fakeSource{}
	source.setData(PollData{})
	broker := NewBroker(source, Options{
		PollInterval:      time.Hour,
		HeartbeatInterval: time.Hour,
		RecheckInterval:   5 * time.Millisecond,
		RecheckTimeout:    time.Hour,
		MaxStreamDuration: 40 * time.Millisecond,
		PollTimeout:       time.Second,
	})
	t.Cleanup(broker.Close)

	canceled := make(chan error, 1)
	stream := startSSEStream(t, broker, Session{
		Recheck: func(ctx context.Context) (RecheckResult, error) {
			<-ctx.Done()
			select {
			case canceled <- ctx.Err():
			default:
			}
			return RecheckResult{}, ctx.Err()
		},
	})
	require.NotNil(t, stream.nextFrame(time.Second))
	select {
	case err := <-canceled:
		assert.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("maximum stream duration did not cancel the recheck context")
	}
	require.True(t, stream.waitClosed(time.Second))
}
