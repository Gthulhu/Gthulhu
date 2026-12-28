package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Gthulhu/api/manager/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/rest"
	ktesting "k8s.io/client-go/testing"
)

func TestCRNodePolicyGenerationRoundTrip(t *testing.T) {
	fake := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{
			nodePolicyGVR: "NodeSchedulingPolicyList", nodeIntentGVR: "NodeSchedulingIntentList",
		})
	// The dynamic fake has no apiserver strategy to set metadata.generation.
	fake.PrependReactor("create", nodePolicyGVR.Resource, func(action ktesting.Action) (bool, runtime.Object, error) {
		obj := action.(ktesting.CreateAction).GetObject().(*unstructured.Unstructured)
		assert.Zero(t, obj.GetGeneration(), "Manager does not write policy generation")
		obj.SetGeneration(1)
		obj.SetResourceVersion("1")
		return false, nil, nil
	})
	fake.PrependReactor("update", nodePolicyGVR.Resource, func(action ktesting.Action) (bool, runtime.Object, error) {
		obj := action.(ktesting.UpdateAction).GetObject().(*unstructured.Unstructured)
		assert.Equal(t, "1", obj.GetResourceVersion())
		assert.Zero(t, obj.GetGeneration())
		obj.SetGeneration(2)
		obj.SetResourceVersion("2")
		return false, nil, nil
	})

	ctx := context.Background()
	r := &repo{k8sDynamic: fake, crNamespace: "test"}
	policy := &domain.NodeSchedulingPolicy{CommandRegex: "^worker$", NodeNames: []string{"node-a"}}
	node := &domain.Node{Name: "node-a"}
	intent := domain.NewNodeSchedulingIntent(policy, node)
	require.NoError(t, r.InsertNodePolicyAndIntents(ctx, policy, []*domain.NodeSchedulingIntent{&intent}))
	assert.Equal(t, int64(1), policy.Generation)
	assert.Equal(t, int64(1), intent.Generation)

	policy.CommandRegex = "^updated$"
	require.NoError(t, r.UpdateNodePolicy(ctx, policy))
	assert.Equal(t, int64(2), policy.Generation)
	opt := &domain.QueryNodePolicyOptions{IDs: []bson.ObjectID{policy.ID}}
	require.NoError(t, r.QueryNodePolicies(ctx, opt))
	require.Len(t, opt.Result, 1)
	assert.Equal(t, int64(2), opt.Result[0].Generation)

	secondIntent := domain.NewNodeSchedulingIntent(opt.Result[0], node)
	require.NoError(t, r.InsertNodeIntents(ctx, []*domain.NodeSchedulingIntent{&secondIntent}))
	require.NoError(t, r.BatchUpdateNodeIntentsState(ctx, []bson.ObjectID{secondIntent.ID}, domain.IntentStateSent))

	intentOpt := &domain.QueryNodeIntentOptions{IDs: []bson.ObjectID{intent.ID, secondIntent.ID}}
	require.NoError(t, r.QueryNodeIntents(ctx, intentOpt))
	require.Len(t, intentOpt.Result, 2)
	assert.Equal(t, int64(1), intentOpt.Result[0].Generation)
	assert.Equal(t, int64(2), intentOpt.Result[1].Generation)
	assert.Equal(t, domain.IntentStateSent, intentOpt.Result[1].State)

	obj, err := fake.Resource(nodeIntentGVR).Namespace(r.crNamespace).Get(ctx, secondIntent.ID.Hex(), metav1.GetOptions{})
	require.NoError(t, err)
	generation, found, err := unstructured.NestedInt64(obj.Object, "spec", "generation")
	assert.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, int64(2), generation)
	unstructured.RemoveNestedField(obj.Object, "spec", "generation")
	legacyIntent, err := unstructuredToDomainNodeIntent(obj)
	require.NoError(t, err)
	assert.Zero(t, legacyIntent.Generation)
}

// oldCRDServer imitates an API server whose NodeSchedulingPolicy CRD has no draSelectors[].driver. Like
// the real one, it refuses the unknown field under strict validation and otherwise drops it silently.
// The dynamic fake client can't be used for this: it ignores fieldValidation.
func oldCRDServer(t *testing.T) *httptest.Server {
	var stored map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			assert.NoError(t, json.NewEncoder(w).Encode(stored))
			return
		}
		var obj map[string]interface{}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&obj))
		selectors, _, _ := unstructured.NestedSlice(obj, "spec", "draSelectors")
		for i, s := range selectors {
			selector := s.(map[string]interface{})
			if _, ok := selector["driver"]; !ok {
				continue
			}
			if r.URL.Query().Get("fieldValidation") == metav1.FieldValidationStrict {
				status := k8serrors.NewBadRequest(fmt.Sprintf("strict decoding error: unknown field \"spec.draSelectors[%d].driver\"", i)).Status()
				status.TypeMeta = metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}
				w.WriteHeader(http.StatusBadRequest)
				assert.NoError(t, json.NewEncoder(w).Encode(status))
				return
			}
			delete(selector, "driver")
		}
		assert.NoError(t, unstructured.SetNestedSlice(obj, selectors, "spec", "draSelectors"))
		stored = obj
		assert.NoError(t, json.NewEncoder(w).Encode(stored))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCRNodePolicyWithOldCRD(t *testing.T) {
	client, err := dynamic.NewForConfig(&rest.Config{Host: oldCRDServer(t).URL})
	require.NoError(t, err)
	ctx := context.Background()
	r := &repo{k8sDynamic: client, crNamespace: "test"}
	withDriver := []domain.DRASelector{{Driver: "gpu.example.com"}}

	err = r.InsertNodePolicyAndIntents(ctx, &domain.NodeSchedulingPolicy{DRASelectors: withDriver}, []*domain.NodeSchedulingIntent{})
	require.ErrorIs(t, err, domain.ErrNodePolicyCRDRejected)
	assert.Contains(t, err.Error(), "draSelectors[0].driver")

	// A policy that doesn't use the new field still works with the old CRD.
	policy := &domain.NodeSchedulingPolicy{DRASelectors: []domain.DRASelector{{DeviceClass: "gpu"}}}
	require.NoError(t, r.InsertNodePolicyAndIntents(ctx, policy, []*domain.NodeSchedulingIntent{}))
	policy.DRASelectors = withDriver
	require.ErrorIs(t, r.UpdateNodePolicy(ctx, policy), domain.ErrNodePolicyCRDRejected)

	// Another client, or an older Manager, can still store a policy that loses its driver this way.
	// It reads back as an empty selector, which validation rejects.
	written, err := client.Resource(nodePolicyGVR).Namespace("test").Update(ctx, domainNodePolicyToUnstructured(policy, "test"), metav1.UpdateOptions{})
	require.NoError(t, err)
	read, err := unstructuredToDomainNodePolicy(written)
	require.NoError(t, err)
	require.ErrorIs(t, domain.ValidateDRASelectors(read.DRASelectors), domain.ErrEmptyDRASelector)
}
