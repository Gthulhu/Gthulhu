package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Gthulhu/api/manager/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCollectRuntimeConfigStatusBudgetsAllWorkerBatches(t *testing.T) {
	dms := make([]*domain.DecisionMakerPod, 0, 17)
	slow := map[string]struct{}{}
	for i := 0; i < 16; i++ {
		nodeID := fmt.Sprintf("slow-%02d", i)
		slow[nodeID] = struct{}{}
		dms = append(dms, &domain.DecisionMakerPod{
			NodeID: nodeID,
			Host:   fmt.Sprintf("10.0.0.%d", i+1),
			State:  domain.NodeStateOnline,
		})
	}
	dms = append(dms, &domain.DecisionMakerPod{
		NodeID: "healthy",
		Host:   "10.0.1.1",
		State:  domain.NodeStateOnline,
	})

	dm := &fakeRuntimeConfigDM{
		statusFn: func(ctx context.Context, dm *domain.DecisionMakerPod) (domain.RuntimeConfigApplyResult, error) {
			if _, isSlow := slow[dm.NodeID]; isSlow {
				<-ctx.Done()
				return domain.RuntimeConfigApplyResult{}, ctx.Err()
			}
			return domain.RuntimeConfigApplyResult{NodeID: dm.NodeID, Success: true}, nil
		},
	}
	svc := &Service{
		Repo:       newFakeRuntimeConfigRepo(),
		K8SAdapter: &fakeRuntimeConfigK8S{dms: dms},
		DMAdapter:  dm,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel()
	start := time.Now()
	observations, err := svc.collectRuntimeConfigStatus(ctx, nil, true)
	require.NoError(t, err)
	assert.Less(t, time.Since(start), time.Second, "all worker batches must fit within the overall poll budget")

	byNode := map[string]runtimeConfigPollObservation{}
	for _, observation := range observations {
		byNode[observation.Result.NodeID] = observation
	}
	healthy, ok := byNode["healthy"]
	require.True(t, ok, "later healthy node must still be queried")
	assert.True(t, healthy.Result.Success)
	require.NotNil(t, healthy.DMOnline)
	assert.True(t, *healthy.DMOnline)
	assert.False(t, healthy.StatusFailed)

	for nodeID := range slow {
		observation, ok := byNode[nodeID]
		require.True(t, ok, "slow node %s should be reported offline", nodeID)
		require.NotNil(t, observation.DMOnline)
		assert.False(t, *observation.DMOnline)
		assert.True(t, observation.StatusFailed)
	}
}

func TestCollectRuntimeConfigStatusTreatsOverallCancellationAsUnknown(t *testing.T) {
	dms := []*domain.DecisionMakerPod{
		{NodeID: "node-a", Host: "10.0.0.1", State: domain.NodeStateOnline},
		{NodeID: "node-b", Host: "10.0.0.2", State: domain.NodeStateOnline},
	}
	dm := &fakeRuntimeConfigDM{
		statusFn: func(ctx context.Context, _ *domain.DecisionMakerPod) (domain.RuntimeConfigApplyResult, error) {
			<-ctx.Done()
			return domain.RuntimeConfigApplyResult{}, ctx.Err()
		},
	}
	svc := &Service{
		Repo:       newFakeRuntimeConfigRepo(),
		K8SAdapter: &fakeRuntimeConfigK8S{dms: dms},
		DMAdapter:  dm,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	observations, err := svc.collectRuntimeConfigStatus(ctx, nil, true)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Nil(t, observations)
}

func TestCollectRuntimeConfigStatusReportsPreviouslyObservedMissingDM(t *testing.T) {
	ctx := context.Background()
	dm := &fakeRuntimeConfigDM{}
	k8s := &fakeRuntimeConfigK8S{
		dms: []*domain.DecisionMakerPod{
			{NodeID: "node-a", Host: "10.0.0.1", State: domain.NodeStateOnline},
		},
		nodes: []*domain.Node{{Name: "node-a", Status: "Ready"}},
	}
	svc := &Service{
		Repo:       newFakeRuntimeConfigRepo(),
		K8SAdapter: k8s,
		DMAdapter:  dm,
	}

	observations, err := svc.collectRuntimeConfigStatus(ctx, nil, true)
	require.NoError(t, err)
	require.Len(t, observations, 1)
	assert.Equal(t, "node-a", observations[0].Result.NodeID)
	require.NotNil(t, observations[0].DMOnline)
	assert.True(t, *observations[0].DMOnline)

	// The pod disappears before any runtime config was persisted for the node.
	k8s.dms = nil
	observations, err = svc.collectRuntimeConfigStatus(ctx, nil, true)
	require.NoError(t, err)
	require.Len(t, observations, 1)
	assert.Equal(t, "node-a", observations[0].Result.NodeID)
	assert.Contains(t, observations[0].Result.Error, "not discovered")
	require.NotNil(t, observations[0].DMOnline)
	assert.False(t, *observations[0].DMOnline)
	assert.True(t, observations[0].StatusFailed)
}

func TestGetRuntimeConfigStatusDoesNotIncludeRequestedNodeWithoutDesiredConfig(t *testing.T) {
	svc := &Service{
		Repo:       newFakeRuntimeConfigRepo(),
		K8SAdapter: &fakeRuntimeConfigK8S{},
		DMAdapter:  &fakeRuntimeConfigDM{},
	}
	results, err := svc.GetRuntimeConfigStatus(context.Background(), []string{"node-missing"})
	require.NoError(t, err)
	assert.Empty(t, results)
}

func TestRememberedRuntimeNodesOnlyAffectPoller(t *testing.T) {
	ctx := context.Background()
	k8s := &fakeRuntimeConfigK8S{
		dms: []*domain.DecisionMakerPod{
			{NodeID: "node-a", Host: "10.0.0.1", State: domain.NodeStateOnline},
		},
		nodes: []*domain.Node{{Name: "node-a", Status: "Ready"}},
	}
	svc := &Service{
		Repo:       newFakeRuntimeConfigRepo(),
		K8SAdapter: k8s,
		DMAdapter:  &fakeRuntimeConfigDM{},
	}

	data := svc.PollEvents(ctx)
	require.True(t, data.SchedulerKnown)
	require.Len(t, data.Scheduler, 1)

	// The pod disappears while the Kubernetes node still exists. The poller
	// reports the missing Decision Maker, but the REST status does not include
	// remembered nodes that have no desired runtime config.
	k8s.dms = nil
	results, err := svc.GetRuntimeConfigStatus(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, results)

	data = svc.PollEvents(ctx)
	require.True(t, data.SchedulerKnown)
	require.Len(t, data.Scheduler, 1)
	assert.Equal(t, "node-a", data.Scheduler[0].Result.NodeID)
	assert.Contains(t, data.Scheduler[0].Result.Error, "not discovered")
	require.NotNil(t, data.Scheduler[0].DMOnline)
	assert.False(t, *data.Scheduler[0].DMOnline)
}

func TestPollEventsDropsDeletedObservedNodes(t *testing.T) {
	ctx := context.Background()
	k8s := &fakeRuntimeConfigK8S{
		dms: []*domain.DecisionMakerPod{
			{NodeID: "node-a", Host: "10.0.0.1", State: domain.NodeStateOnline},
		},
		nodes: []*domain.Node{{Name: "node-a", Status: "Ready"}},
	}
	svc := &Service{
		Repo:       newFakeRuntimeConfigRepo(),
		K8SAdapter: k8s,
		DMAdapter:  &fakeRuntimeConfigDM{},
	}
	data := svc.PollEvents(ctx)
	require.True(t, data.SchedulerKnown)
	require.Len(t, data.Scheduler, 1)

	// Delete the node from the cluster. Its remembered state must not keep it
	// in the poll results or in status responses.
	k8s.dms = nil
	k8s.nodes = nil
	data = svc.PollEvents(ctx)
	require.True(t, data.SchedulerKnown)
	assert.Empty(t, data.Scheduler)

	results, err := svc.GetRuntimeConfigStatus(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, results)

	state := svc.eventStateRef()
	state.observedRuntimeNodesMu.Lock()
	defer state.observedRuntimeNodesMu.Unlock()
	assert.Empty(t, state.observedRuntimeNodes)
}

func TestPollEventsIgnoresInventoryNodesWithoutObservedDM(t *testing.T) {
	svc := &Service{
		Repo: newFakeRuntimeConfigRepo(),
		K8SAdapter: &fakeRuntimeConfigK8S{
			nodes: []*domain.Node{{Name: "node-inventory", Status: "Ready"}},
		},
		DMAdapter: &fakeRuntimeConfigDM{},
	}
	data := svc.PollEvents(context.Background())
	require.True(t, data.NodesKnown)
	assert.True(t, data.SchedulerKnown)
	assert.Empty(t, data.Scheduler)
}
