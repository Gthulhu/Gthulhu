package k8sadapter

import (
	"context"
	"fmt"
	"sort"

	"github.com/Gthulhu/api/pkg/executionpolicy"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var draExecutionPolicyGVR = schema.GroupVersionResource{
	Group: executionpolicy.Group, Version: executionpolicy.Version, Resource: "draexecutionpolicies",
}

// ListDRAExecutionPolicies lists DRAExecutionPolicy objects in all
// namespaces, sorted by namespace and name. If the CRD is not installed it
// returns no policies.
func (a *Adapter) ListDRAExecutionPolicies(ctx context.Context) ([]executionpolicy.DRAExecutionPolicy, error) {
	if a == nil || a.dynamicClient == nil {
		return nil, nil
	}
	list, err := a.dynamicClient.Resource(draExecutionPolicyGVR).List(ctx, metav1.ListOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list draexecutionpolicies: %w", err)
	}
	policies := make([]executionpolicy.DRAExecutionPolicy, 0, len(list.Items))
	for i := range list.Items {
		var p executionpolicy.DRAExecutionPolicy
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(list.Items[i].Object, &p); err != nil {
			return nil, fmt.Errorf("decode draexecutionpolicy %s/%s: %w", list.Items[i].GetNamespace(), list.Items[i].GetName(), err)
		}
		policies = append(policies, p)
	}
	sort.Slice(policies, func(i, j int) bool {
		if policies[i].Namespace != policies[j].Namespace {
			return policies[i].Namespace < policies[j].Namespace
		}
		return policies[i].Name < policies[j].Name
	})
	return policies, nil
}
