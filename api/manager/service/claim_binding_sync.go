package service

import (
	"context"

	dmdomain "github.com/Gthulhu/api/decisionmaker/domain"
	"github.com/Gthulhu/api/manager/domain"
	"github.com/Gthulhu/api/pkg/logger"
)

// syncClaimBindingsToDMs pushes every online Decision Maker a complete
// snapshot of the ResourceClaim bindings of Pods on its node, together with
// the observer's synced flag. It runs on every reconciliation, so the
// Decision Maker can treat a snapshot that stops being refreshed as stale.
// Nodes without bindings receive an empty snapshot, which clears old ones.
func (svc *Service) syncClaimBindingsToDMs(ctx context.Context) error {
	reader, ok := svc.K8SAdapter.(domain.ClaimBindingReader)
	if !ok {
		return nil
	}
	sender, ok := svc.DMAdapter.(domain.ClaimBindingSender)
	if !ok {
		return nil
	}
	dms, err := svc.K8SAdapter.QueryDecisionMakerPods(ctx, &domain.QueryDecisionMakerPodsOptions{
		DecisionMakerLabel: domain.LabelSelector{Key: "app", Value: "decisionmaker"},
	})
	if err != nil {
		return err
	}
	bindings, synced := reader.QueryClaimDeviceBindings("")
	snapshots := buildClaimBindingSnapshots(bindings, synced)

	online := make([]*domain.DecisionMakerPod, 0, len(dms))
	for _, dm := range dms {
		if dm.State == domain.NodeStateOnline {
			online = append(online, dm)
		}
	}
	forEachDM(ctx, online, dmSyncTimeout, func(callCtx context.Context, dm *domain.DecisionMakerPod) {
		snapshot, found := snapshots[dm.NodeID]
		if !found {
			snapshot = dmdomain.ClaimBindingSnapshot{NodeName: dm.NodeID, Synced: synced, Bindings: []dmdomain.ClaimBinding{}}
		}
		if err := sender.SendClaimBindings(callCtx, dm, snapshot); err != nil {
			logger.Logger(ctx).Warn().Err(err).Msgf("failed to send %d claim bindings to dm %s", len(snapshot.Bindings), dm)
		}
	})
	return nil
}

// buildClaimBindingSnapshots groups bindings by node. The Manager uses the
// Kubernetes node name as the Decision Maker's node ID.
func buildClaimBindingSnapshots(bindings []domain.ClaimDeviceBinding, synced bool) map[string]dmdomain.ClaimBindingSnapshot {
	result := make(map[string]dmdomain.ClaimBindingSnapshot)
	for _, b := range bindings {
		if b.NodeName == "" {
			continue
		}
		snapshot := result[b.NodeName]
		snapshot.NodeName = b.NodeName
		snapshot.Synced = synced
		snapshot.Bindings = append(snapshot.Bindings, b.ToDecisionMakerBinding())
		result[b.NodeName] = snapshot
	}
	return result
}
