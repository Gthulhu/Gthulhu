package service

import (
	"context"

	"github.com/Gthulhu/api/manager/domain"
	"github.com/Gthulhu/api/pkg/executionpolicy"
	"github.com/Gthulhu/api/pkg/logger"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
)

// syncExecutionPoliciesToDMs pushes every online Decision Maker the
// complete set of DRAExecutionPolicies that select Pods on its node, with
// those Pods. Invalid policies are skipped (and logged); a node with no
// matching policy gets an empty set, which removes its plans.
func (svc *Service) syncExecutionPoliciesToDMs(ctx context.Context) error {
	source, ok := svc.K8SAdapter.(domain.ExecutionPolicySource)
	if !ok {
		return nil
	}
	sender, ok := svc.DMAdapter.(domain.ExecutionPolicySender)
	if !ok {
		return nil
	}
	policies, err := source.ListDRAExecutionPolicies(ctx)
	if err != nil {
		return err
	}
	dms, err := svc.K8SAdapter.QueryDecisionMakerPods(ctx, &domain.QueryDecisionMakerPodsOptions{
		DecisionMakerLabel: domain.LabelSelector{Key: "app", Value: "decisionmaker"},
	})
	if err != nil {
		return err
	}

	// Every valid policy goes to every node, with that node's selected
	// Pods (possibly none): the Decision Maker can then tell "the policy no
	// longer selects this Pod" from "the policy was deleted".
	sets := make(map[string]*executionpolicy.NodePolicySet)
	for _, dm := range dms {
		sets[dm.NodeID] = &executionpolicy.NodePolicySet{NodeName: dm.NodeID, Policies: []executionpolicy.PolicyWorkloads{}}
	}
	podsByNamespace := make(map[string][]*domain.Pod)
	for i := range policies {
		policy := policies[i]
		if err := executionpolicy.Validate(&policy, executionpolicy.DefaultClasses()); err != nil || policy.Namespace == "" {
			logger.Logger(ctx).Warn().Err(err).Msgf("skipping invalid DRAExecutionPolicy %s/%s", policy.Namespace, policy.Name)
			continue
		}
		selector, err := metav1.LabelSelectorAsSelector(&policy.Spec.WorkloadSelector)
		if err != nil {
			continue
		}
		pods, cached := podsByNamespace[policy.Namespace]
		if !cached {
			pods, err = svc.K8SAdapter.QueryPods(ctx, &domain.QueryPodsOptions{K8SNamespace: []string{policy.Namespace}})
			if err != nil {
				return err
			}
			podsByNamespace[policy.Namespace] = pods
		}
		perNode := make(map[string][]executionpolicy.PreviewWorkload)
		for _, pod := range pods {
			if pod.NodeID == "" || pod.K8SNamespace != policy.Namespace || !selector.Matches(labels.Set(pod.Labels)) {
				continue
			}
			perNode[pod.NodeID] = append(perNode[pod.NodeID], executionpolicy.PreviewWorkload{
				PodUID: types.UID(pod.PodID), Namespace: pod.K8SNamespace, Name: pod.Name, Labels: pod.Labels,
			})
		}
		for node, set := range sets {
			workloads := perNode[node]
			if workloads == nil {
				workloads = []executionpolicy.PreviewWorkload{}
			}
			set.Policies = append(set.Policies, executionpolicy.PolicyWorkloads{Policy: policy, Workloads: workloads})
		}
	}

	online := make([]*domain.DecisionMakerPod, 0, len(dms))
	for _, dm := range dms {
		if dm.State == domain.NodeStateOnline {
			online = append(online, dm)
		}
	}
	forEachDM(ctx, online, dmSyncTimeout, func(callCtx context.Context, dm *domain.DecisionMakerPod) {
		set := sets[dm.NodeID]
		if set == nil {
			set = &executionpolicy.NodePolicySet{NodeName: dm.NodeID, Policies: []executionpolicy.PolicyWorkloads{}}
		}
		set.ApprovedPlans = svc.planApprovals.forNode(dm.NodeID)
		if err := sender.SendExecutionPolicies(callCtx, dm, *set); err != nil {
			logger.Logger(ctx).Warn().Err(err).Msgf("failed to send %d execution policies to dm %s", len(set.Policies), dm)
		}
	})
	return nil
}
