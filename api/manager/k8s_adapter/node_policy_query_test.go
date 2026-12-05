package k8sadapter

import (
	"context"
	"testing"

	"github.com/Gthulhu/api/manager/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiv1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func newTestNode(name string, labels map[string]string) *apiv1.Node {
	return &apiv1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:   name,
			Labels: labels,
		},
		Status: apiv1.NodeStatus{
			Conditions: []apiv1.NodeCondition{
				{Type: apiv1.NodeReady, Status: apiv1.ConditionTrue},
			},
		},
	}
}

func TestQueryNodesBySelectorsLabelOnly(t *testing.T) {
	client := fake.NewSimpleClientset(
		newTestNode("node-a", map[string]string{"gpu": "true"}),
		newTestNode("node-b", map[string]string{"gpu": "false"}),
	)
	adapter := &Adapter{client: client}

	nodes, err := adapter.QueryNodesBySelectors(context.Background(), &domain.QueryNodesOptions{
		NodeSelectors: []domain.LabelSelector{{Key: "gpu", Value: "true"}},
	})
	require.NoError(t, err)
	require.Len(t, nodes, 1)
	assert.Equal(t, "node-a", nodes[0].Name)
}

func TestQueryNodesBySelectorsNameFilter(t *testing.T) {
	client := fake.NewSimpleClientset(
		newTestNode("node-a", map[string]string{"gpu": "true"}),
		newTestNode("node-b", map[string]string{"gpu": "true"}),
	)
	adapter := &Adapter{client: client}

	nodes, err := adapter.QueryNodesBySelectors(context.Background(), &domain.QueryNodesOptions{
		NodeSelectors: []domain.LabelSelector{{Key: "gpu", Value: "true"}},
		NodeNames:     []string{"node-b"},
	})
	require.NoError(t, err)
	require.Len(t, nodes, 1)
	assert.Equal(t, "node-b", nodes[0].Name)
}

func TestQueryNodesBySelectorsNilOptReturnsError(t *testing.T) {
	adapter := &Adapter{client: fake.NewSimpleClientset()}
	_, err := adapter.QueryNodesBySelectors(context.Background(), nil)
	require.Error(t, err)
}

func TestQueryNodesBySelectorsNoClientReturnsError(t *testing.T) {
	adapter := &Adapter{}
	_, err := adapter.QueryNodesBySelectors(context.Background(), &domain.QueryNodesOptions{})
	require.Error(t, err)
}
