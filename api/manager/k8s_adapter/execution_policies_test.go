package k8sadapter

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

func policyObject(ns, name string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "scheduling.gthulhu.io/v1alpha1",
		"kind":       "DRAExecutionPolicy",
		"metadata":   map[string]interface{}{"name": name, "namespace": ns, "generation": int64(4)},
		"spec": map[string]interface{}{
			"workloadSelector": map[string]interface{}{"matchLabels": map[string]interface{}{"role": "decode"}},
			"resourceClaims":   []interface{}{"gpu"},
			"taskRoles": []interface{}{map[string]interface{}{
				"name": "decode", "selector": map[string]interface{}{"registeredRole": "decode"},
				"executionClass": "latency-critical",
			}},
			"safety": map[string]interface{}{"maxBoostDuration": "10s"},
		},
	}}
}

func TestListDRAExecutionPolicies(t *testing.T) {
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{draExecutionPolicyGVR: "DRAExecutionPolicyList"},
		policyObject("llm", "b"), policyObject("llm", "a"), policyObject("app", "z"))
	a := &Adapter{dynamicClient: dyn}

	policies, err := a.ListDRAExecutionPolicies(context.Background())
	require.NoError(t, err)
	require.Len(t, policies, 3)
	assert.Equal(t, []string{"app/z", "llm/a", "llm/b"},
		[]string{policies[0].Namespace + "/" + policies[0].Name, policies[1].Namespace + "/" + policies[1].Name, policies[2].Namespace + "/" + policies[2].Name})
	assert.Equal(t, int64(4), policies[1].Generation)
	assert.Equal(t, "10s", policies[1].Spec.Safety.MaxBoostDuration.Duration.String())
	assert.Equal(t, "decode", policies[1].Spec.TaskRoles[0].Selector.RegisteredRole)
}

func TestListDRAExecutionPoliciesWithoutCRD(t *testing.T) {
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{draExecutionPolicyGVR: "DRAExecutionPolicyList"})
	dyn.PrependReactor("list", "draexecutionpolicies", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewNotFound(schema.GroupResource{Group: "scheduling.gthulhu.io", Resource: "draexecutionpolicies"}, "")
	})
	policies, err := (&Adapter{dynamicClient: dyn}).ListDRAExecutionPolicies(context.Background())
	require.NoError(t, err)
	assert.Empty(t, policies)
}
