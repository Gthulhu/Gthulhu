package service

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Gthulhu/api/manager/domain"
	"github.com/Gthulhu/api/manager/events"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type staticServiceEventSource struct{}

func (staticServiceEventSource) PollEvents(context.Context) events.PollData {
	return events.PollData{NodesKnown: true, SchedulerKnown: true}
}

type serviceTestStream struct {
	lines chan string
	resp  *http.Response
}

func startServiceEventStream(t *testing.T, svc *Service) *serviceTestStream {
	t.Helper()
	svc.eventState = &serviceEventState{}
	svc.EventOptions = events.Options{
		PollInterval:      time.Hour,
		HeartbeatInterval: time.Hour,
		RecheckInterval:   time.Hour,
		MaxStreamDuration: time.Hour,
		PollTimeout:       time.Second,
		WriteTimeout:      time.Second,
	}
	svc.eventState.broker = events.NewBroker(staticServiceEventSource{}, svc.EventOptions)
	broker := svc.eventState.broker
	t.Cleanup(broker.Close)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = broker.Serve(r.Context(), w, events.Session{
			Permissions: map[domain.PermissionKey]bool{
				domain.SchedulerConfigRead:      true,
				domain.PodPIDMappingRead:        true,
				domain.ScheduleStrategyRead:     true,
				domain.ScheduleIntentRead:       true,
				domain.NodeSchedulingPolicyRead: true,
				domain.NodeSchedulingIntentRead: true,
				domain.PSMRead:                  true,
			},
		})
	}))
	t.Cleanup(server.Close)
	resp, err := http.Get(server.URL)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	lines := make(chan string, 128)
	go func() {
		defer close(lines)
		reader := bufio.NewReader(resp.Body)
		for {
			line, err := reader.ReadString('\n')
			if len(line) > 0 {
				lines <- strings.TrimRight(line, "\r\n")
			}
			if err != nil {
				return
			}
		}
	}()
	stream := &serviceTestStream{lines: lines, resp: resp}
	// Consume the initial snapshot.
	frame := stream.readFrame(t, time.Second)
	require.NotNil(t, frame)
	assert.Equal(t, events.EventSnapshot, frame.event)
	return stream
}

type serviceTestFrame struct {
	event string
	data  map[string]any
}

func (s *serviceTestStream) readFrame(t *testing.T, timeout time.Duration) *serviceTestFrame {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var frame serviceTestFrame
	var dataLine string
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil
		}
		select {
		case line, ok := <-s.lines:
			if !ok {
				return nil
			}
			if line == "" {
				if frame.event == "" && dataLine == "" {
					continue
				}
				require.NoError(t, json.Unmarshal([]byte(dataLine), &frame.data))
				return &frame
			}
			if strings.HasPrefix(line, ":") {
				continue
			}
			if strings.HasPrefix(line, "event: ") {
				frame.event = strings.TrimPrefix(line, "event: ")
			}
			if strings.HasPrefix(line, "data: ") {
				dataLine = strings.TrimPrefix(line, "data: ")
			}
		case <-time.After(remaining):
			return nil
		}
	}
}

func (s *serviceTestStream) noFrame(t *testing.T, wait time.Duration) {
	t.Helper()
	if frame := s.readFrame(t, wait); frame != nil {
		t.Fatalf("unexpected event %q: %+v", frame.event, frame.data)
	}
}

type fakeRuntimeConfigRepo struct {
	domain.Repository
	mu      sync.Mutex
	configs map[string]*domain.NodeRuntimeConfig
}

func newFakeRuntimeConfigRepo() *fakeRuntimeConfigRepo {
	return &fakeRuntimeConfigRepo{configs: map[string]*domain.NodeRuntimeConfig{}}
}

func (r *fakeRuntimeConfigRepo) QueryNodeRuntimeConfigs(_ context.Context, opt *domain.QueryNodeRuntimeConfigOptions) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, cfg := range r.configs {
		if len(opt.NodeIDs) == 0 || containsString(opt.NodeIDs, cfg.NodeID) {
			copied := *cfg
			opt.Result = append(opt.Result, &copied)
		}
	}
	return nil
}

func (r *fakeRuntimeConfigRepo) UpsertNodeRuntimeConfig(_ context.Context, cfg *domain.NodeRuntimeConfig) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	copied := *cfg
	r.configs[cfg.NodeID] = &copied
	return nil
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

type fakeRuntimeConfigK8S struct {
	domain.K8SAdapter
	dms   []*domain.DecisionMakerPod
	nodes []*domain.Node
}

func (k *fakeRuntimeConfigK8S) QueryDecisionMakerPods(context.Context, *domain.QueryDecisionMakerPodsOptions) ([]*domain.DecisionMakerPod, error) {
	return k.dms, nil
}

func (k *fakeRuntimeConfigK8S) ListNodes(context.Context) ([]*domain.Node, error) {
	return k.nodes, nil
}

type fakeRuntimeConfigDM struct {
	domain.DecisionMakerAdapter
	mu       sync.Mutex
	applyErr map[string]error
	status   map[string]domain.RuntimeConfigApplyResult
	statusFn func(ctx context.Context, dm *domain.DecisionMakerPod) (domain.RuntimeConfigApplyResult, error)
}

func (d *fakeRuntimeConfigDM) ApplyRuntimeConfig(_ context.Context, dm *domain.DecisionMakerPod, _ domain.RuntimeSchedulerConfig) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.applyErr[dm.NodeID]
}

func (d *fakeRuntimeConfigDM) GetRuntimeConfigStatus(ctx context.Context, dm *domain.DecisionMakerPod) (domain.RuntimeConfigApplyResult, error) {
	if d.statusFn != nil {
		return d.statusFn(ctx, dm)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if result, ok := d.status[dm.NodeID]; ok {
		return result, nil
	}
	return domain.RuntimeConfigApplyResult{NodeID: dm.NodeID, Success: true}, nil
}

func TestServiceApplyRuntimeConfigPublishesAppliedAndFailedOnce(t *testing.T) {
	svc := &Service{}
	stream := startServiceEventStream(t, svc)

	repo := newFakeRuntimeConfigRepo()
	dm := &fakeRuntimeConfigDM{
		applyErr: map[string]error{"node-b": assert.AnError},
	}
	svc.Repo = repo
	svc.K8SAdapter = &fakeRuntimeConfigK8S{dms: []*domain.DecisionMakerPod{
		{NodeID: "node-a", Host: "10.0.0.1", Port: 8080, State: domain.NodeStateOnline},
		{NodeID: "node-b", Host: "10.0.0.2", Port: 8080, State: domain.NodeStateOnline},
	}}
	svc.DMAdapter = dm

	opt := &domain.RuntimeConfigApplyOptions{
		Config: domain.RuntimeSchedulerConfig{ConfigVersion: "v1", Mode: domain.SchedulerModeGthulhu},
	}
	results, err := svc.ApplyRuntimeConfig(context.Background(), nil, opt)
	require.NoError(t, err)
	require.Len(t, results, 2)

	got := map[string]serviceTestFrame{}
	for i := 0; i < 2; i++ {
		frame := stream.readFrame(t, time.Second)
		require.NotNil(t, frame)
		got[frame.event] = *frame
	}
	applied, ok := got[events.EventRuntimeConfigApplied]
	require.True(t, ok)
	assert.Equal(t, "info", applied.data["severity"])
	data := applied.data["data"].(map[string]any)
	assert.Equal(t, "v1", data["configVersion"])
	failed, ok := got[events.EventRuntimeConfigFailed]
	require.True(t, ok)
	assert.Equal(t, "error", failed.data["severity"])
	data = failed.data["data"].(map[string]any)
	assert.Equal(t, "v1", data["configVersion"])
	assert.NotEmpty(t, data["error"])

	// Repeating the identical apply outcome is not announced again.
	_, err = svc.ApplyRuntimeConfig(context.Background(), nil, opt)
	require.NoError(t, err)
	stream.noFrame(t, 100*time.Millisecond)
}

func TestServiceReconcilePublishesApplyEventsOnChangeOnly(t *testing.T) {
	svc := &Service{}
	stream := startServiceEventStream(t, svc)

	repo := newFakeRuntimeConfigRepo()
	repo.configs["node-a"] = &domain.NodeRuntimeConfig{
		NodeID:        "node-a",
		ConfigVersion: "v1",
		Config:        domain.RuntimeSchedulerConfig{ConfigVersion: "v1", Mode: domain.SchedulerModeGthulhu},
		LastApplyResult: domain.RuntimeConfigApplyResult{
			NodeID:        "node-a",
			Success:       true,
			ConfigVersion: "v1",
		},
	}
	dm := &fakeRuntimeConfigDM{applyErr: map[string]error{}}
	svc.Repo = repo
	svc.K8SAdapter = &fakeRuntimeConfigK8S{dms: []*domain.DecisionMakerPod{
		{NodeID: "node-a", Host: "10.0.0.1", Port: 8080, State: domain.NodeStateOnline},
	}}
	svc.DMAdapter = dm

	// Same success result as the persisted baseline: no event.
	require.NoError(t, svc.resyncRuntimeConfigsToDMs(context.Background()))
	stream.noFrame(t, 100*time.Millisecond)

	// Failure is a change: one failed event.
	dm.mu.Lock()
	dm.applyErr["node-a"] = assert.AnError
	dm.mu.Unlock()
	require.NoError(t, svc.resyncRuntimeConfigsToDMs(context.Background()))
	frame := stream.readFrame(t, time.Second)
	require.NotNil(t, frame)
	assert.Equal(t, events.EventRuntimeConfigFailed, frame.event)
	data := frame.data["data"].(map[string]any)
	assert.Equal(t, "v1", data["configVersion"])
	assert.NotEmpty(t, data["error"])

	// Repeating the same failure is unchanged: no event.
	require.NoError(t, svc.resyncRuntimeConfigsToDMs(context.Background()))
	stream.noFrame(t, 100*time.Millisecond)

	// Recovering is a change: one applied event.
	dm.mu.Lock()
	delete(dm.applyErr, "node-a")
	dm.mu.Unlock()
	require.NoError(t, svc.resyncRuntimeConfigsToDMs(context.Background()))
	frame = stream.readFrame(t, time.Second)
	require.NotNil(t, frame)
	assert.Equal(t, events.EventRuntimeConfigApplied, frame.event)
	data = frame.data["data"].(map[string]any)
	assert.Equal(t, "v1", data["configVersion"])
}

func TestServicePublishesResourceChangedWithoutIdentifiers(t *testing.T) {
	svc := &Service{}
	stream := startServiceEventStream(t, svc)
	svc.publishResourceChanged(events.ResourceStrategies)

	frame := stream.readFrame(t, time.Second)
	require.NotNil(t, frame)
	assert.Equal(t, events.EventResourceChanged, frame.event)
	_, hasNode := frame.data["nodeId"]
	assert.False(t, hasNode)
	data := frame.data["data"].(map[string]any)
	assert.Equal(t, map[string]any{"resource": events.ResourceStrategies}, data)
}
