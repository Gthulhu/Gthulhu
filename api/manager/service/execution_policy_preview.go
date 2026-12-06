package service

import (
	"context"
	"net/http"
	"sort"

	"github.com/Gthulhu/api/manager/domain"
	"github.com/Gthulhu/api/manager/errs"
	"github.com/Gthulhu/api/pkg/executionpolicy"
	"github.com/Gthulhu/api/pkg/logger"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
)

// PreviewDRAExecutionPolicy selects the Pods a DRAExecutionPolicy applies to
// and asks the Decision Maker on each of their nodes to compile plans with
// its node-local inputs. Nothing is persisted or applied. A node whose
// Decision Maker cannot be asked is reported in Errors without failing the
// other nodes.
func (svc *Service) PreviewDRAExecutionPolicy(ctx context.Context, policy *executionpolicy.DRAExecutionPolicy) (*executionpolicy.ClusterPreview, error) {
	if policy == nil {
		return nil, errs.NewHTTPStatusError(http.StatusBadRequest, "policy is required", nil)
	}
	if err := executionpolicy.Validate(policy, executionpolicy.DefaultClasses()); err != nil {
		return nil, errs.NewHTTPStatusError(http.StatusBadRequest, err.Error(), err)
	}
	if policy.Namespace == "" {
		return nil, errs.NewHTTPStatusError(http.StatusBadRequest, "metadata.namespace is required", nil)
	}
	if svc.K8SAdapter == nil {
		return nil, domain.ErrNoClient
	}
	previewer, ok := svc.DMAdapter.(domain.ExecutionPlanPreviewer)
	if !ok {
		return nil, errs.NewHTTPStatusError(http.StatusNotImplemented, "decision maker client does not support execution plan preview", nil)
	}
	selector, err := metav1.LabelSelectorAsSelector(&policy.Spec.WorkloadSelector)
	if err != nil {
		return nil, errs.NewHTTPStatusError(http.StatusBadRequest, "invalid workloadSelector", err)
	}

	pods, err := svc.K8SAdapter.QueryPods(ctx, &domain.QueryPodsOptions{K8SNamespace: []string{policy.Namespace}})
	if err != nil {
		return nil, err
	}
	workloadsByNode := make(map[string][]executionpolicy.PreviewWorkload)
	for _, pod := range pods {
		if pod.NodeID == "" || pod.K8SNamespace != policy.Namespace || !selector.Matches(labels.Set(pod.Labels)) {
			continue
		}
		workloadsByNode[pod.NodeID] = append(workloadsByNode[pod.NodeID], executionpolicy.PreviewWorkload{
			PodUID: types.UID(pod.PodID), Namespace: pod.K8SNamespace, Name: pod.Name, Labels: pod.Labels,
		})
	}

	result := &executionpolicy.ClusterPreview{Policy: *policy, Nodes: []executionpolicy.NodePreview{}, Errors: []executionpolicy.NodeError{}}
	if len(workloadsByNode) == 0 {
		return result, nil
	}
	nodes := make([]string, 0, len(workloadsByNode))
	for node := range workloadsByNode {
		nodes = append(nodes, node)
	}
	sort.Strings(nodes)

	dms, err := svc.K8SAdapter.QueryDecisionMakerPods(ctx, &domain.QueryDecisionMakerPodsOptions{
		NodeIDs:            nodes,
		DecisionMakerLabel: domain.LabelSelector{Key: "app", Value: "decisionmaker"},
	})
	if err != nil {
		return nil, err
	}
	dmByNode := make(map[string]*domain.DecisionMakerPod, len(dms))
	for _, dm := range dms {
		if dm.State == domain.NodeStateOnline {
			dmByNode[dm.NodeID] = dm
		}
	}

	for _, node := range nodes {
		dm := dmByNode[node]
		if dm == nil {
			result.Errors = append(result.Errors, executionpolicy.NodeError{Node: node, Error: "no online decision maker on node"})
			continue
		}
		preview, err := previewer.PreviewExecutionPlans(ctx, dm, executionpolicy.PreviewRequest{Policy: *policy, Workloads: workloadsByNode[node]})
		if err != nil {
			logger.Logger(ctx).Warn().Err(err).Msgf("execution plan preview failed on dm %s", dm)
			result.Errors = append(result.Errors, executionpolicy.NodeError{Node: node, Error: err.Error()})
			continue
		}
		var approved []string
		for i := range preview.Plans {
			if preview.Plans[i].State == executionpolicy.PlanReady {
				approved = append(approved, preview.Plans[i].Fingerprint())
			}
		}
		svc.planApprovals.add(node, approved...)
		result.Nodes = append(result.Nodes, *preview)
	}
	return result, nil
}
