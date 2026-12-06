package service

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/Gthulhu/api/decisionmaker/domain"
)

// DefaultClaimBindingMaxAge is how long a pushed snapshot stays usable. The
// Manager refreshes it on every reconciliation (30s), so three missed
// refreshes mark it stale.
const DefaultClaimBindingMaxAge = 90 * time.Second

// claimBindingCache is the node-local copy of the Manager's ResourceClaim
// bindings for this node. Snapshots replace each other atomically. Reads
// never reach Kubernetes or the Manager (Claim2Core invariant I10).
type claimBindingCache struct {
	mu         sync.RWMutex
	snapshot   *domain.ClaimBindingSnapshot
	receivedAt time.Time
	maxAge     time.Duration
	now        func() time.Time
}

func (c *claimBindingCache) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// ReplaceClaimBindings stores a new snapshot for this node. A snapshot for
// another node is rejected so a misrouted push cannot leak foreign
// allocations into this node's plans.
func (svc *Service) ReplaceClaimBindings(_ context.Context, snapshot domain.ClaimBindingSnapshot) error {
	node := localNodeName()
	if snapshot.NodeName == "" {
		return fmt.Errorf("claim bindings snapshot has no nodeName")
	}
	if snapshot.NodeName != node {
		return fmt.Errorf("claim bindings are for node %q, this decision maker runs on %q (set NODE_NAME from spec.nodeName)", snapshot.NodeName, node)
	}
	bindings := make([]domain.ClaimBinding, 0, len(snapshot.Bindings))
	for _, b := range snapshot.Bindings {
		if b.NodeName != snapshot.NodeName {
			return fmt.Errorf("binding for claim %s/%s is on node %q, snapshot is for %q", b.ClaimNamespace, b.ClaimName, b.NodeName, snapshot.NodeName)
		}
		b.NUMANodes = append([]int(nil), b.NUMANodes...)
		bindings = append(bindings, b)
	}
	stored := domain.ClaimBindingSnapshot{NodeName: snapshot.NodeName, Synced: snapshot.Synced, Bindings: bindings}

	c := &svc.claimBindings
	c.mu.Lock()
	c.snapshot = &stored
	c.receivedAt = c.clock()
	c.mu.Unlock()
	return nil
}

// ClaimBindings returns a detached copy of the current snapshot and whether
// it may be used. Consumers must fail closed unless state.Usable.
func (svc *Service) ClaimBindings() domain.ClaimBindingState {
	c := &svc.claimBindings
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.snapshot == nil {
		return domain.ClaimBindingState{Snapshot: domain.ClaimBindingSnapshot{Bindings: []domain.ClaimBinding{}}, Stale: true}
	}
	maxAge := c.maxAge
	if maxAge <= 0 {
		maxAge = DefaultClaimBindingMaxAge
	}
	state := domain.ClaimBindingState{
		Snapshot: domain.ClaimBindingSnapshot{
			NodeName: c.snapshot.NodeName, Synced: c.snapshot.Synced,
			Bindings: make([]domain.ClaimBinding, 0, len(c.snapshot.Bindings)),
		},
		ReceivedAt: c.receivedAt,
		Stale:      c.clock().Sub(c.receivedAt) > maxAge,
	}
	for _, b := range c.snapshot.Bindings {
		b.NUMANodes = append([]int(nil), b.NUMANodes...)
		state.Snapshot.Bindings = append(state.Snapshot.Bindings, b)
	}
	state.Usable = state.Snapshot.Synced && !state.Stale
	return state
}
