package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	dmdomain "github.com/Gthulhu/api/decisionmaker/domain"
	"github.com/Gthulhu/api/manager/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
)

type bindingK8S struct {
	*domain.MockK8SAdapter
	bindings []domain.ClaimDeviceBinding
	synced   bool
}

func (b *bindingK8S) QueryClaimDeviceBindings(types.UID) ([]domain.ClaimDeviceBinding, bool) {
	return b.bindings, b.synced
}

type bindingDM struct {
	*domain.MockDecisionMakerAdapter
	mu   sync.Mutex
	sent map[string]dmdomain.ClaimBindingSnapshot
	fail map[string]bool
	hang map[string]bool
}

func (b *bindingDM) SendClaimBindings(ctx context.Context, dm *domain.DecisionMakerPod, s dmdomain.ClaimBindingSnapshot) error {
	if b.hang[dm.NodeID] {
		<-ctx.Done() // a DM that accepts the connection but never answers
		return ctx.Err()
	}
	if b.fail[dm.NodeID] {
		return errors.New("unreachable")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sent[dm.NodeID] = s
	return nil
}

func testBinding(node, pod, device string) domain.ClaimDeviceBinding {
	return domain.ClaimDeviceBinding{
		ClaimUID: types.UID("uid-" + device), ClaimGeneration: 2, ClaimNamespace: "ns", ClaimName: "claim-" + device,
		PodUID: types.UID(pod), PodClaimName: "gpu", NodeName: node, NodeEligibility: domain.NodeEligible,
		Request: "gpu", Driver: "gpu.example.com", Pool: "pool", Device: device, NUMANodes: []int{1}, PCIeRoot: "pci0000:00",
	}
}

func TestSyncClaimBindingsToDMs(t *testing.T) {
	k8s := &bindingK8S{
		MockK8SAdapter: domain.NewMockK8SAdapter(t),
		bindings: []domain.ClaimDeviceBinding{
			testBinding("node-a", "pod-1", "gpu0"),
			testBinding("node-a", "pod-2", "gpu1"),
			testBinding("node-b", "pod-3", "gpu0"),
		},
		synced: true,
	}
	dm := &bindingDM{MockDecisionMakerAdapter: domain.NewMockDecisionMakerAdapter(t), sent: map[string]dmdomain.ClaimBindingSnapshot{},
		fail: map[string]bool{"node-d": true}}
	k8s.EXPECT().QueryDecisionMakerPods(mock.Anything, &domain.QueryDecisionMakerPodsOptions{
		DecisionMakerLabel: domain.LabelSelector{Key: "app", Value: "decisionmaker"},
	}).Return([]*domain.DecisionMakerPod{
		{NodeID: "node-a", State: domain.NodeStateOnline},
		{NodeID: "node-b", State: domain.NodeStateOnline},
		{NodeID: "node-c", State: domain.NodeStateOnline},
		{NodeID: "node-d", State: domain.NodeStateOnline},
		{NodeID: "node-e", State: domain.NodeStateOffline},
	}, nil)

	svc := &Service{K8SAdapter: k8s, DMAdapter: dm}
	require.NoError(t, svc.syncClaimBindingsToDMs(context.Background()))

	require.Len(t, dm.sent, 3, "online, reachable DMs only")
	a := dm.sent["node-a"]
	assert.Equal(t, "node-a", a.NodeName)
	assert.True(t, a.Synced)
	require.Len(t, a.Bindings, 2)
	assert.Equal(t, dmdomain.ClaimBinding{
		ClaimUID: "uid-gpu0", ClaimGeneration: 2, ClaimNamespace: "ns", ClaimName: "claim-gpu0",
		PodUID: "pod-1", PodClaimName: "gpu", NodeName: "node-a", NodeEligibility: "Eligible",
		Request: "gpu", Driver: "gpu.example.com", Pool: "pool", Device: "gpu0", NUMANodes: []int{1}, PCIeRoot: "pci0000:00",
	}, a.Bindings[0])
	assert.Len(t, dm.sent["node-b"].Bindings, 1)

	c := dm.sent["node-c"]
	assert.Equal(t, "node-c", c.NodeName, "nodes without bindings get an empty snapshot that clears old ones")
	assert.NotNil(t, c.Bindings)
	assert.Empty(t, c.Bindings)
}

func TestSyncClaimBindingsCarriesUnsyncedFlag(t *testing.T) {
	k8s := &bindingK8S{MockK8SAdapter: domain.NewMockK8SAdapter(t), synced: false}
	dm := &bindingDM{MockDecisionMakerAdapter: domain.NewMockDecisionMakerAdapter(t), sent: map[string]dmdomain.ClaimBindingSnapshot{}}
	k8s.EXPECT().QueryDecisionMakerPods(mock.Anything, mock.Anything).
		Return([]*domain.DecisionMakerPod{{NodeID: "node-a", State: domain.NodeStateOnline}}, nil)

	svc := &Service{K8SAdapter: k8s, DMAdapter: dm}
	require.NoError(t, svc.syncClaimBindingsToDMs(context.Background()))
	assert.False(t, dm.sent["node-a"].Synced)
}

func TestSyncClaimBindingsWithoutObserverIsNoop(t *testing.T) {
	// Plain mocks implement neither ClaimBindingReader nor ClaimBindingSender.
	svc := &Service{K8SAdapter: domain.NewMockK8SAdapter(t), DMAdapter: domain.NewMockDecisionMakerAdapter(t)}
	require.NoError(t, svc.syncClaimBindingsToDMs(context.Background()))
}

func TestSyncClaimBindingsDoesNotStallOnHungDM(t *testing.T) {
	k8s := &bindingK8S{MockK8SAdapter: domain.NewMockK8SAdapter(t), synced: true}
	dm := &bindingDM{MockDecisionMakerAdapter: domain.NewMockDecisionMakerAdapter(t), sent: map[string]dmdomain.ClaimBindingSnapshot{},
		hang: map[string]bool{"node-a": true}}
	k8s.EXPECT().QueryDecisionMakerPods(mock.Anything, mock.Anything).Return([]*domain.DecisionMakerPod{
		{NodeID: "node-a", State: domain.NodeStateOnline},
		{NodeID: "node-b", State: domain.NodeStateOnline},
	}, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 2*dmSyncTimeout)
	defer cancel()
	start := time.Now()
	require.NoError(t, (&Service{K8SAdapter: k8s, DMAdapter: dm}).syncClaimBindingsToDMs(ctx))
	assert.Less(t, time.Since(start), dmSyncTimeout+time.Second, "the hung node is bounded by its own deadline")
	assert.Contains(t, dm.sent, "node-b", "other nodes are still refreshed")
}
