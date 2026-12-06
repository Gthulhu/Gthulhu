package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Gthulhu/api/manager/domain"
	"github.com/Gthulhu/api/pkg/executionpolicy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type fakePreviewer struct {
	*domain.MockDecisionMakerAdapter
	mu       sync.Mutex
	requests map[string]executionpolicy.PreviewRequest
	fail     map[string]bool
	hang     map[string]bool
}

func (f *fakePreviewer) PreviewExecutionPlans(ctx context.Context, dm *domain.DecisionMakerPod, req executionpolicy.PreviewRequest) (*executionpolicy.NodePreview, error) {
	if f.hang[dm.NodeID] {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if f.fail[dm.NodeID] {
		return nil, errors.New("dm unreachable")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests[dm.NodeID] = req
	return &executionpolicy.NodePreview{Node: dm.NodeID, BindingsUsable: true, Plans: []executionpolicy.ExecutionPlan{
		{PolicyName: "decode", State: executionpolicy.PlanReady},
		{PolicyName: "decode", State: executionpolicy.PlanFallback},
	}}, nil
}

func managerPreviewPolicy() *executionpolicy.DRAExecutionPolicy {
	return &executionpolicy.DRAExecutionPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "decode", Namespace: "llm"},
		Spec: executionpolicy.DRAExecutionPolicySpec{
			WorkloadSelector: metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{
				{Key: "role", Operator: metav1.LabelSelectorOpIn, Values: []string{"decode"}},
			}},
			ResourceClaims: []string{"gpu"},
			TaskRoles: []executionpolicy.TaskRole{{Name: "decode", Selector: executionpolicy.TaskRoleSelector{RegisteredRole: "decode"},
				ExecutionClass: executionpolicy.ClassLatencyCritical}},
		},
	}
}

func TestPreviewDRAExecutionPolicy(t *testing.T) {
	k8s := domain.NewMockK8SAdapter(t)
	dm := &fakePreviewer{MockDecisionMakerAdapter: domain.NewMockDecisionMakerAdapter(t),
		requests: map[string]executionpolicy.PreviewRequest{}, fail: map[string]bool{"node-c": true}}
	k8s.EXPECT().QueryPods(mock.Anything, &domain.QueryPodsOptions{K8SNamespace: []string{"llm"}}).Return([]*domain.Pod{
		{Name: "d0", K8SNamespace: "llm", PodID: "p0", NodeID: "node-a", Labels: map[string]string{"role": "decode"}},
		{Name: "d1", K8SNamespace: "llm", PodID: "p1", NodeID: "node-a", Labels: map[string]string{"role": "decode"}},
		{Name: "pf", K8SNamespace: "llm", PodID: "p2", NodeID: "node-a", Labels: map[string]string{"role": "prefill"}},
		{Name: "d2", K8SNamespace: "llm", PodID: "p3", NodeID: "node-b", Labels: map[string]string{"role": "decode"}},
		{Name: "d3", K8SNamespace: "llm", PodID: "p4", NodeID: "node-c", Labels: map[string]string{"role": "decode"}},
		{Name: "pending", K8SNamespace: "llm", PodID: "p5", Labels: map[string]string{"role": "decode"}},
	}, nil)
	k8s.EXPECT().QueryDecisionMakerPods(mock.Anything, &domain.QueryDecisionMakerPodsOptions{
		NodeIDs:            []string{"node-a", "node-b", "node-c"},
		DecisionMakerLabel: domain.LabelSelector{Key: "app", Value: "decisionmaker"},
	}).Return([]*domain.DecisionMakerPod{
		{NodeID: "node-a", State: domain.NodeStateOnline},
		{NodeID: "node-c", State: domain.NodeStateOnline},
	}, nil)

	svc := &Service{K8SAdapter: k8s, DMAdapter: dm, planApprovals: &planApprovals{}}
	result, err := svc.PreviewDRAExecutionPolicy(context.Background(), managerPreviewPolicy())
	require.NoError(t, err)

	require.Len(t, result.Nodes, 1)
	assert.Equal(t, "node-a", result.Nodes[0].Node)
	names := []string{}
	for _, w := range dm.requests["node-a"].Workloads {
		names = append(names, w.Name)
	}
	assert.Equal(t, []string{"d0", "d1"}, names, "only selected Pods of that node")
	assert.Equal(t, []string{(&executionpolicy.ExecutionPlan{PolicyName: "decode", State: executionpolicy.PlanReady}).Fingerprint()},
		svc.planApprovals.forNode("node-a"), "only Ready plans served through preview are approved")
	assert.Empty(t, svc.planApprovals.forNode("node-c"))
	assert.Equal(t, []executionpolicy.NodeError{
		{Node: "node-b", Error: "no online decision maker on node"},
		{Node: "node-c", Error: "dm unreachable"},
	}, result.Errors)
}

func TestPreviewDRAExecutionPolicyValidation(t *testing.T) {
	svc := &Service{K8SAdapter: domain.NewMockK8SAdapter(t), DMAdapter: &fakePreviewer{MockDecisionMakerAdapter: domain.NewMockDecisionMakerAdapter(t)}}
	_, err := svc.PreviewDRAExecutionPolicy(context.Background(), nil)
	require.Error(t, err)

	invalid := managerPreviewPolicy()
	invalid.Spec.ResourceClaims = nil
	_, err = svc.PreviewDRAExecutionPolicy(context.Background(), invalid)
	require.Error(t, err)

	noNS := managerPreviewPolicy()
	noNS.Namespace = ""
	_, err = svc.PreviewDRAExecutionPolicy(context.Background(), noNS)
	require.Error(t, err)
}

func TestPreviewDRAExecutionPolicyBoundsHungNodes(t *testing.T) {
	k8s := domain.NewMockK8SAdapter(t)
	dm := &fakePreviewer{MockDecisionMakerAdapter: domain.NewMockDecisionMakerAdapter(t),
		requests: map[string]executionpolicy.PreviewRequest{}, hang: map[string]bool{"node-a": true}}
	k8s.EXPECT().QueryPods(mock.Anything, mock.Anything).Return([]*domain.Pod{
		{Name: "d0", K8SNamespace: "llm", PodID: "p0", NodeID: "node-a", Labels: map[string]string{"role": "decode"}},
		{Name: "d1", K8SNamespace: "llm", PodID: "p1", NodeID: "node-b", Labels: map[string]string{"role": "decode"}},
	}, nil)
	k8s.EXPECT().QueryDecisionMakerPods(mock.Anything, mock.Anything).Return([]*domain.DecisionMakerPod{
		{NodeID: "node-a", State: domain.NodeStateOnline}, {NodeID: "node-b", State: domain.NodeStateOnline},
	}, nil)

	start := time.Now()
	result, err := (&Service{K8SAdapter: k8s, DMAdapter: dm}).PreviewDRAExecutionPolicy(context.Background(), managerPreviewPolicy())
	require.NoError(t, err)
	assert.Less(t, time.Since(start), nodePreviewTimeout+time.Second)
	require.Len(t, result.Nodes, 1)
	assert.Equal(t, "node-b", result.Nodes[0].Node)
	require.Len(t, result.Errors, 1)
	assert.Equal(t, "node-a", result.Errors[0].Node)
}
