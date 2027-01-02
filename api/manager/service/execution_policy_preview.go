package service

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"sync"

	"github.com/Gthulhu/api/manager/domain"
	"github.com/Gthulhu/api/manager/errs"
	"github.com/Gthulhu/api/pkg/executionpolicy"
	"github.com/Gthulhu/api/pkg/logger"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
)

// workloadOf is the Pod metadata a Decision Maker gets with a policy.
func workloadOf(pod *domain.Pod) executionpolicy.PreviewWorkload {
	containers := make([]executionpolicy.WorkloadContainer, 0, len(pod.Containers))
	for _, c := range pod.Containers {
		containers = append(containers, executionpolicy.WorkloadContainer{Name: c.Name, ID: c.ContainerID})
	}
	return executionpolicy.PreviewWorkload{
		PodUID: types.UID(pod.PodID), Namespace: pod.K8SNamespace, Name: pod.Name,
		Labels: pod.Labels, Annotations: pod.Annotations, Containers: containers,
	}
}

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
		workloadsByNode[pod.NodeID] = append(workloadsByNode[pod.NodeID], workloadOf(pod))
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

	// Ask the nodes concurrently, each with its own deadline (covering
	// token acquisition), so a Decision Maker that never answers cannot
	// hang the preview or delay the other nodes.
	targets := make([]*domain.DecisionMakerPod, 0, len(nodes))
	for _, node := range nodes {
		if dm := dmByNode[node]; dm != nil {
			targets = append(targets, dm)
		}
	}
	var mu sync.Mutex
	previews := make(map[string]*executionpolicy.NodePreview)
	failures := make(map[string]error)
	fanoutCtx, cancel := context.WithTimeout(ctx, nodePreviewTotalTimeout)
	defer cancel()
	forEachDM(fanoutCtx, targets, nodePreviewTimeout, func(callCtx context.Context, dm *domain.DecisionMakerPod) {
		preview, err := previewer.PreviewExecutionPlans(callCtx, dm, executionpolicy.PreviewRequest{Policy: *policy, Workloads: workloadsByNode[dm.NodeID]})
		if err == nil && preview == nil {
			err = errors.New("empty preview")
		}
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			failures[dm.NodeID] = err
			return
		}
		previews[dm.NodeID] = preview
	})

	for _, node := range nodes {
		switch {
		case dmByNode[node] == nil:
			result.Errors = append(result.Errors, executionpolicy.NodeError{Node: node, Error: "no online decision maker on node"})
		case failures[node] != nil:
			logger.Logger(ctx).Warn().Err(failures[node]).Msgf("execution plan preview failed on node %s", node)
			result.Errors = append(result.Errors, executionpolicy.NodeError{Node: node, Error: failures[node].Error()})
		default:
			var approved []string
			for i := range previews[node].Plans {
				if previews[node].Plans[i].State == executionpolicy.PlanReady {
					approved = append(approved, previews[node].Plans[i].Fingerprint())
				}
			}
			svc.planApprovals.add(node, approved...)
			result.Nodes = append(result.Nodes, *previews[node])
		}
	}
	return result, nil
}
