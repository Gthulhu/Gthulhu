package service

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/Gthulhu/api/manager/domain"
	"github.com/Gthulhu/api/pkg/executionpolicy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type policyK8S struct {
	*domain.MockK8SAdapter
	policies []executionpolicy.DRAExecutionPolicy
}

func (p *policyK8S) ListDRAExecutionPolicies(context.Context) ([]executionpolicy.DRAExecutionPolicy, error) {
	return p.policies, nil
}

type policyDM struct {
	*domain.MockDecisionMakerAdapter
	mu   sync.Mutex
	sent map[string]executionpolicy.NodePolicySet
}

func (p *policyDM) SendExecutionPolicies(_ context.Context, dm *domain.DecisionMakerPod, set executionpolicy.NodePolicySet) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent[dm.NodeID] = set
	return nil
}

func TestSyncExecutionPoliciesToDMs(t *testing.T) {
	valid := *managerPreviewPolicy()
	invalid := *managerPreviewPolicy()
	invalid.Name = "broken"
	invalid.Spec.TaskRoles = nil

	k8s := &policyK8S{MockK8SAdapter: domain.NewMockK8SAdapter(t), policies: []executionpolicy.DRAExecutionPolicy{valid, invalid}}
	dm := &policyDM{MockDecisionMakerAdapter: domain.NewMockDecisionMakerAdapter(t), sent: map[string]executionpolicy.NodePolicySet{}}
	k8s.EXPECT().QueryDecisionMakerPods(mock.Anything, mock.Anything).Return([]*domain.DecisionMakerPod{
		{NodeID: "node-a", State: domain.NodeStateOnline},
		{NodeID: "node-b", State: domain.NodeStateOnline},
	}, nil)
	k8s.EXPECT().QueryPods(mock.Anything, &domain.QueryPodsOptions{K8SNamespace: []string{"llm"}}).Return([]*domain.Pod{
		{Name: "d0", K8SNamespace: "llm", PodID: "p0", NodeID: "node-a", Labels: map[string]string{"role": "decode"},
			Annotations: map[string]string{"role.scheduling.gthulhu.io/worker": "decode"},
			Containers:  []domain.Container{{Name: "worker", ContainerID: "containerd://abc", Command: []string{"serve", "--secret"}}}},
		{Name: "pf", K8SNamespace: "llm", PodID: "p1", NodeID: "node-a", Labels: map[string]string{"role": "prefill"}},
	}, nil).Once()

	svc := &Service{K8SAdapter: k8s, DMAdapter: dm, planApprovals: &planApprovals{}}
	svc.planApprovals.add("node-a", "fp-2", "fp-1", "fp-2")
	require.NoError(t, svc.syncExecutionPoliciesToDMs(context.Background()))

	a := dm.sent["node-a"]
	assert.Equal(t, []string{"fp-1", "fp-2"}, a.ApprovedPlans, "previewed plans are pushed with the set")
	assert.Empty(t, dm.sent["node-b"].ApprovedPlans)
	require.Len(t, a.Policies, 1, "invalid policies are skipped")
	assert.Equal(t, "decode", a.Policies[0].Policy.Name)
	require.Len(t, a.Policies[0].Workloads, 1)
	assert.Equal(t, executionpolicy.PreviewWorkload{
		PodUID: "p0", Namespace: "llm", Name: "d0", Labels: map[string]string{"role": "decode"},
		Annotations: map[string]string{"role.scheduling.gthulhu.io/worker": "decode"},
		Containers:  []executionpolicy.WorkloadContainer{{Name: "worker", ID: "containerd://abc"}},
	}, a.Policies[0].Workloads[0], "the adapters' hints travel with the policy")

	b, ok := dm.sent["node-b"]
	require.True(t, ok)
	assert.Equal(t, "node-b", b.NodeName)
	require.Len(t, b.Policies, 1, "the policy still exists, it just selects no Pod on node-b")
	assert.NotNil(t, b.Policies[0].Workloads)
	assert.Empty(t, b.Policies[0].Workloads)
}

func TestSyncExecutionPoliciesWithoutSourceIsNoop(t *testing.T) {
	svc := &Service{K8SAdapter: domain.NewMockK8SAdapter(t), DMAdapter: domain.NewMockDecisionMakerAdapter(t)}
	require.NoError(t, svc.syncExecutionPoliciesToDMs(context.Background()))
}

func TestPlanApprovalsAreBounded(t *testing.T) {
	var a planApprovals
	for i := 0; i < maxApprovalsPerNode+10; i++ {
		a.add("n", fmt.Sprintf("fp-%05d", i))
	}
	got := a.forNode("n")
	assert.Len(t, got, maxApprovalsPerNode)
	assert.Equal(t, "fp-00010", got[0], "oldest approvals are forgotten first")
}
