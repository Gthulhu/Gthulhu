package service

import (
	"context"
	"testing"
	"time"

	"github.com/Gthulhu/api/decisionmaker/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func bindingSnapshot(node string, synced bool) domain.ClaimBindingSnapshot {
	return domain.ClaimBindingSnapshot{NodeName: node, Synced: synced, Bindings: []domain.ClaimBinding{{
		ClaimUID: "uid", ClaimGeneration: 1, ClaimNamespace: "ns", ClaimName: "c", PodUID: "pod", PodClaimName: "gpu",
		NodeName: node, NodeEligibility: "Eligible", Driver: "gpu.example.com", Device: "gpu0", NUMANodes: []int{1},
	}}}
}

func TestClaimBindingsLifecycle(t *testing.T) {
	t.Setenv("NODE_NAME", "node-a")
	now := time.Unix(1000, 0)
	svc := &Service{}
	svc.claimBindings.now = func() time.Time { return now }

	state := svc.ClaimBindings()
	assert.True(t, state.Stale, "nothing received yet")
	assert.False(t, state.Usable)
	assert.NotNil(t, state.Snapshot.Bindings)

	require.NoError(t, svc.ReplaceClaimBindings(context.Background(), bindingSnapshot("node-a", true)))
	state = svc.ClaimBindings()
	assert.True(t, state.Usable)
	assert.False(t, state.Stale)
	require.Len(t, state.Snapshot.Bindings, 1)
	assert.Equal(t, now, state.ReceivedAt)

	// Detached: mutating the result does not change the cache.
	state.Snapshot.Bindings[0].NUMANodes[0] = 9
	assert.Equal(t, []int{1}, svc.ClaimBindings().Snapshot.Bindings[0].NUMANodes)

	// Not refreshed for longer than the max age: stale, not usable.
	now = now.Add(DefaultClaimBindingMaxAge + time.Second)
	state = svc.ClaimBindings()
	assert.True(t, state.Stale)
	assert.False(t, state.Usable)

	// A refresh replaces the snapshot as a whole.
	require.NoError(t, svc.ReplaceClaimBindings(context.Background(), domain.ClaimBindingSnapshot{NodeName: "node-a", Synced: true}))
	state = svc.ClaimBindings()
	assert.True(t, state.Usable)
	assert.Empty(t, state.Snapshot.Bindings)
}

func TestClaimBindingsUnsyncedIsNotUsable(t *testing.T) {
	t.Setenv("NODE_NAME", "node-a")
	svc := &Service{}
	require.NoError(t, svc.ReplaceClaimBindings(context.Background(), bindingSnapshot("node-a", false)))
	state := svc.ClaimBindings()
	assert.False(t, state.Stale)
	assert.False(t, state.Usable, "an unsynced observer may have sent an incomplete snapshot")
}

func TestClaimBindingsRejectForeignNode(t *testing.T) {
	t.Setenv("NODE_NAME", "node-a")
	svc := &Service{}
	require.Error(t, svc.ReplaceClaimBindings(context.Background(), bindingSnapshot("node-b", true)))

	mixed := bindingSnapshot("node-a", true)
	mixed.Bindings[0].NodeName = "node-b"
	require.Error(t, svc.ReplaceClaimBindings(context.Background(), mixed))
	assert.True(t, svc.ClaimBindings().Stale, "rejected snapshots are not stored")
}

func TestClaimBindingsRequireNodeName(t *testing.T) {
	t.Setenv("NODE_NAME", "node-a")
	svc := &Service{}
	anonymous := bindingSnapshot("node-b", true)
	anonymous.NodeName = ""
	require.Error(t, svc.ReplaceClaimBindings(context.Background(), anonymous), "a snapshot without node name cannot be checked")
	assert.True(t, svc.ClaimBindings().Stale)
}
