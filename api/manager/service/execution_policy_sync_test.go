package service

import (
	"context"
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
		{Name: "d0", K8SNamespace: "llm", PodID: "p0", NodeID: "node-a", Labels: map[string]string{"role": "decode"}},
		{Name: "pf", K8SNamespace: "llm", PodID: "p1", NodeID: "node-a", Labels: map[string]string{"role": "prefill"}},
	}, nil).Once()

	svc := &Service{K8SAdapter: k8s, DMAdapter: dm}
	require.NoError(t, svc.syncExecutionPoliciesToDMs(context.Background()))

	a := dm.sent["node-a"]
	require.Len(t, a.Policies, 1, "invalid policies are skipped")
	assert.Equal(t, "decode", a.Policies[0].Policy.Name)
	require.Len(t, a.Policies[0].Workloads, 1)
	assert.Equal(t, "d0", a.Policies[0].Workloads[0].Name)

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
