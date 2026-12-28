package k8sadapter

import (
	"context"
	"testing"

	"github.com/Gthulhu/api/manager/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiv1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

const testDriver = "gpu.example.com"

// draSlice builds a resource.k8s.io/v1 ResourceSlice. scope holds the
// slice-level node scope fields (nodeName / nodeSelector / allNodes /
// perDeviceNodeSelection).
func draSlice(name, driver string, scope map[string]interface{}, devices ...map[string]interface{}) *unstructured.Unstructured {
	spec := map[string]interface{}{
		"driver": driver,
		"pool":   map[string]interface{}{"name": name + "-pool", "generation": int64(1), "resourceSliceCount": int64(1)},
	}
	for k, v := range scope {
		spec[k] = v
	}
	devs := make([]interface{}, len(devices))
	for i, d := range devices {
		devs[i] = d
	}
	spec["devices"] = devs
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "resource.k8s.io/v1",
		"kind":       "ResourceSlice",
		"metadata":   map[string]interface{}{"name": name},
		"spec":       spec,
	}}
}

func draDevice(name string, attrs map[string]interface{}) map[string]interface{} {
	d := map[string]interface{}{"name": name}
	if attrs != nil {
		d["attributes"] = attrs
	}
	return d
}

func strAttr(v string) map[string]interface{} { return map[string]interface{}{"string": v} }

func deviceClass(name string, expressions ...string) *unstructured.Unstructured {
	selectors := make([]interface{}, len(expressions))
	for i, e := range expressions {
		selectors[i] = map[string]interface{}{"cel": map[string]interface{}{"expression": e}}
	}
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "resource.k8s.io/v1",
		"kind":       "DeviceClass",
		"metadata":   map[string]interface{}{"name": name},
		"spec":       map[string]interface{}{"selectors": selectors},
	}}
}

func draAdapter(t *testing.T, nodes []*apiv1.Node, objects ...runtime.Object) (*Adapter, *dynamicfake.FakeDynamicClient) {
	t.Helper()
	nodeObjs := make([]runtime.Object, len(nodes))
	for i, n := range nodes {
		nodeObjs[i] = n
	}
	listKinds := map[schema.GroupVersionResource]string{}
	for _, v := range draAPIVersions {
		listKinds[resourceSliceGVRFor(v)] = "ResourceSliceList"
		listKinds[deviceClassGVRFor(v)] = "DeviceClassList"
	}
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), listKinds, objects...)
	return &Adapter{client: fake.NewSimpleClientset(nodeObjs...), dynamicClient: dyn}, dyn
}

func queryDRA(t *testing.T, a *Adapter, selectors ...domain.DRASelector) []string {
	t.Helper()
	nodes, err := a.QueryNodesByDRA(context.Background(), &domain.QueryNodesByDRAOptions{DRASelectors: selectors})
	require.NoError(t, err)
	names := make([]string, 0, len(nodes))
	for _, n := range nodes {
		names = append(names, n.Name)
	}
	return names
}

func threeNodes() []*apiv1.Node {
	return []*apiv1.Node{
		newTestNode("node-a", map[string]string{"zone": "a", "gpu": "true"}),
		newTestNode("node-b", map[string]string{"zone": "b", "gpu": "true"}),
		newTestNode("node-c", map[string]string{"zone": "c"}),
	}
}

func TestQueryNodesByDRAUsesV1NodeName(t *testing.T) {
	a, dyn := draAdapter(t, threeNodes(),
		draSlice("s1", testDriver, map[string]interface{}{"nodeName": "node-a"}, draDevice("dev0", nil)))

	assert.Equal(t, []string{"node-a"}, queryDRA(t, a, domain.DRASelector{Driver: testDriver}))
	assert.Empty(t, queryDRA(t, a, domain.DRASelector{Driver: "nic.example.com"}))

	for _, action := range dyn.Actions() {
		assert.Equal(t, "v1", action.GetResource().Version, "must query resource.k8s.io/v1, not v1alpha3")
	}
}

func TestQueryNodesByDRAAllNodes(t *testing.T) {
	a, _ := draAdapter(t, threeNodes(),
		draSlice("s1", testDriver, map[string]interface{}{"allNodes": true}, draDevice("dev0", nil)))

	assert.ElementsMatch(t, []string{"node-a", "node-b", "node-c"}, queryDRA(t, a, domain.DRASelector{Driver: testDriver}))
}

func TestQueryNodesByDRANodeSelector(t *testing.T) {
	selector := map[string]interface{}{
		"nodeSelectorTerms": []interface{}{
			map[string]interface{}{"matchExpressions": []interface{}{
				map[string]interface{}{"key": "zone", "operator": "In", "values": []interface{}{"a", "c"}},
			}},
		},
	}
	a, _ := draAdapter(t, threeNodes(),
		draSlice("s1", testDriver, map[string]interface{}{"nodeSelector": selector}, draDevice("dev0", nil)))

	assert.ElementsMatch(t, []string{"node-a", "node-c"}, queryDRA(t, a, domain.DRASelector{Driver: testDriver}))
}

func TestQueryNodesByDRAPerDeviceNodeSelection(t *testing.T) {
	devOnA := draDevice("dev-a", map[string]interface{}{"model": strAttr("a100")})
	devOnA["nodeName"] = "node-a"
	devOnB := draDevice("dev-b", map[string]interface{}{"model": strAttr("h100")})
	devOnB["nodeName"] = "node-b"
	a, _ := draAdapter(t, threeNodes(),
		draSlice("s1", testDriver, map[string]interface{}{"perDeviceNodeSelection": true}, devOnA, devOnB))

	assert.Equal(t, []string{"node-b"}, queryDRA(t, a, domain.DRASelector{
		Driver:     testDriver,
		Attributes: []domain.LabelSelector{{Key: "model", Value: "h100"}},
	}))
	assert.ElementsMatch(t, []string{"node-a", "node-b"}, queryDRA(t, a, domain.DRASelector{Driver: testDriver}))
}

func TestQueryNodesByDRAResolvesDeviceClassToDriver(t *testing.T) {
	// The class name deliberately differs from the driver name.
	a, _ := draAdapter(t, threeNodes(),
		deviceClass("example-gpu", `device.driver == "gpu.example.com" && device.attributes["gpu.example.com"].type != "vgpu"`),
		draSlice("s1", testDriver, map[string]interface{}{"nodeName": "node-a"}, draDevice("dev0", nil)),
		draSlice("s2", "nic.example.com", map[string]interface{}{"nodeName": "node-b"}, draDevice("dev0", nil)))

	assert.Equal(t, []string{"node-a"}, queryDRA(t, a, domain.DRASelector{DeviceClass: "example-gpu"}))
	// Driver and class that disagree match nothing.
	assert.Empty(t, queryDRA(t, a, domain.DRASelector{DeviceClass: "example-gpu", Driver: "nic.example.com"}))
}

func TestQueryNodesByDRADeviceClassIsNotComparedToDriverName(t *testing.T) {
	// No DeviceClass object named like the driver exists: the old code matched
	// this by string coincidence, the new code must look the class up.
	a, _ := draAdapter(t, threeNodes(),
		draSlice("s1", testDriver, map[string]interface{}{"nodeName": "node-a"}, draDevice("dev0", nil)))

	_, err := a.QueryNodesByDRA(context.Background(), &domain.QueryNodesByDRAOptions{
		DRASelectors: []domain.DRASelector{{DeviceClass: testDriver}},
	})
	require.Error(t, err)
}

func TestQueryNodesByDRAUnresolvableDeviceClass(t *testing.T) {
	a, _ := draAdapter(t, threeNodes(),
		deviceClass("any-gpu", `device.driver == "a.example.com" || device.driver == "b.example.com"`),
		draSlice("s1", testDriver, map[string]interface{}{"nodeName": "node-a"}, draDevice("dev0", nil)))

	_, err := a.QueryNodesByDRA(context.Background(), &domain.QueryNodesByDRAOptions{
		DRASelectors: []domain.DRASelector{{DeviceClass: "any-gpu"}},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "driver field")
}

func TestQueryNodesByDRAQualifiedAttributeNames(t *testing.T) {
	a, _ := draAdapter(t, threeNodes(),
		draSlice("s1", testDriver, map[string]interface{}{"nodeName": "node-a"}, draDevice("dev0", map[string]interface{}{
			"gpu.example.com/family": strAttr("ampere"),
			"model":                  strAttr("a100"),
		})))

	// Bare selector key vs qualified device attribute.
	assert.Equal(t, []string{"node-a"}, queryDRA(t, a, domain.DRASelector{
		Driver: testDriver, Attributes: []domain.LabelSelector{{Key: "family", Value: "ampere"}},
	}))
	// Qualified selector key vs bare device attribute (driver domain).
	assert.Equal(t, []string{"node-a"}, queryDRA(t, a, domain.DRASelector{
		Driver: testDriver, Attributes: []domain.LabelSelector{{Key: "gpu.example.com/model", Value: "a100"}},
	}))
	// Same name in another domain does not match.
	assert.Empty(t, queryDRA(t, a, domain.DRASelector{
		Driver: testDriver, Attributes: []domain.LabelSelector{{Key: "other.example.com/family"}},
	}))
	// Value mismatch.
	assert.Empty(t, queryDRA(t, a, domain.DRASelector{
		Driver: testDriver, Attributes: []domain.LabelSelector{{Key: "family", Value: "hopper"}},
	}))
}

func TestQueryNodesByDRAIgnoresStalePoolGeneration(t *testing.T) {
	stale := draSlice("old", testDriver, map[string]interface{}{"nodeName": "node-a"}, draDevice("dev0", nil))
	current := draSlice("new", testDriver, map[string]interface{}{"nodeName": "node-b"}, draDevice("dev0", nil))
	pool := map[string]interface{}{"name": "shared", "generation": int64(1), "resourceSliceCount": int64(1)}
	require.NoError(t, unstructured.SetNestedMap(stale.Object, pool, "spec", "pool"))
	pool = map[string]interface{}{"name": "shared", "generation": int64(2), "resourceSliceCount": int64(1)}
	require.NoError(t, unstructured.SetNestedMap(current.Object, pool, "spec", "pool"))

	a, _ := draAdapter(t, threeNodes(), stale, current)
	assert.Equal(t, []string{"node-b"}, queryDRA(t, a, domain.DRASelector{Driver: testDriver}))
}

func TestQueryNodesByDRAFallsBackToV1beta1(t *testing.T) {
	legacy := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "resource.k8s.io/v1beta1",
		"kind":       "ResourceSlice",
		"metadata":   map[string]interface{}{"name": "legacy"},
		"spec": map[string]interface{}{
			"driver":   testDriver,
			"nodeName": "node-c",
			"pool":     map[string]interface{}{"name": "p", "generation": int64(1), "resourceSliceCount": int64(1)},
			"devices": []interface{}{map[string]interface{}{
				"name":  "dev0",
				"basic": map[string]interface{}{"attributes": map[string]interface{}{"model": strAttr("a100")}},
			}},
		},
	}}
	a, dyn := draAdapter(t, threeNodes(), legacy)
	notServed := func(action clienttesting.Action) (bool, runtime.Object, error) {
		if v := action.GetResource().Version; v == "v1" || v == "v1beta2" {
			return true, nil, apierrors.NewNotFound(schema.GroupResource{Group: "resource.k8s.io", Resource: "resourceslices"}, "")
		}
		return false, nil, nil
	}
	dyn.PrependReactor("list", "resourceslices", notServed)

	assert.Equal(t, []string{"node-c"}, queryDRA(t, a, domain.DRASelector{
		Driver: testDriver, Attributes: []domain.LabelSelector{{Key: "model", Value: "a100"}},
	}))
}

func TestQueryNodesByDRANoServedVersionReturnsError(t *testing.T) {
	a, dyn := draAdapter(t, threeNodes())
	dyn.PrependReactor("list", "resourceslices", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewNotFound(schema.GroupResource{Group: "resource.k8s.io", Resource: "resourceslices"}, "")
	})
	_, err := a.QueryNodesByDRA(context.Background(), &domain.QueryNodesByDRAOptions{
		DRASelectors: []domain.DRASelector{{Driver: testDriver}},
	})
	require.Error(t, err)
}

func TestQueryNodesByDRAInputValidation(t *testing.T) {
	a, _ := draAdapter(t, nil)

	nodes, err := a.QueryNodesByDRA(context.Background(), &domain.QueryNodesByDRAOptions{})
	require.NoError(t, err)
	assert.Nil(t, nodes)

	_, err = a.QueryNodesByDRA(context.Background(), nil)
	require.Error(t, err)

	_, err = (&Adapter{}).QueryNodesByDRA(context.Background(), &domain.QueryNodesByDRAOptions{
		DRASelectors: []domain.DRASelector{{Driver: testDriver}},
	})
	require.Error(t, err)
}

func TestDriverFromDeviceClass(t *testing.T) {
	cases := []struct {
		name    string
		exprs   []string
		want    string
		wantErr bool
	}{
		{name: "double quotes", exprs: []string{`device.driver == "gpu.example.com"`}, want: "gpu.example.com"},
		{name: "single quotes reversed", exprs: []string{`'gpu.example.com' == device.driver`}, want: "gpu.example.com"},
		{name: "with != term", exprs: []string{`device.driver == 'x.io' && device.attributes['x.io'].mig != true`}, want: "x.io"},
		{name: "across selectors", exprs: []string{`device.attributes["x.io"].a == "b"`, `device.driver == "x.io"`}, want: "x.io"},
		{name: "parenthesised", exprs: []string{`(device.driver == "x.io") && (device.attributes["x.io"].a == "b")`}, want: "x.io"},
		{name: "&& inside string literal", exprs: []string{`device.driver == "x.io" && device.attributes["x.io"].tag == "a && b"`}, want: "x.io"},
		{name: "unrelated disjunction is ignored", exprs: []string{`device.driver == "x.io" && (device.attributes["x.io"].a == "b" || device.attributes["x.io"].a == "c")`}, want: "x.io"},
		{name: "parenthesised conjunction", exprs: []string{`(device.driver == "x.io" && device.attributes["x.io"].a == "b")`}, want: "x.io"},
		{name: "nested parenthesised conjunctions", exprs: []string{`((device.driver == "x.io") && (device.attributes["x.io"].a == "b")) && device.attributes["x.io"].c == "d"`}, want: "x.io"},
		{name: "commented-out driver term", exprs: []string{"true // && device.driver == \"gpu.example.com\""}, wantErr: true},
		{name: "trailing comment", exprs: []string{"device.driver == \"x.io\" // the x driver\n&& device.attributes[\"x.io\"].a == \"b\""}, want: "x.io"},
		{name: "slashes inside string literal", exprs: []string{`device.driver == "x.io" && device.attributes["x.io"].url == "http://a && b"`}, want: "x.io"},
		{name: "disjunction", exprs: []string{`device.driver == "a.io" || device.driver == "b.io"`}, wantErr: true},
		{name: "top-level || binds looser than &&", exprs: []string{`device.attributes["x.io"].a == "b" || device.attributes["x.io"].c == "d" && device.driver == "x.io"`}, wantErr: true},
		{name: "ternary", exprs: []string{`device.attributes["x.io"].a == "b" ? true : device.driver == "x.io"`}, wantErr: true},
		{name: "compared with false", exprs: []string{`(device.driver == "x.io") == false`}, wantErr: true},
		{name: "inequality", exprs: []string{`device.driver != "x.io"`}, wantErr: true},
		{name: "function call", exprs: []string{`device.driver.startsWith("x")`}, wantErr: true},
		{name: "negation", exprs: []string{`!(device.driver == "a.io")`}, wantErr: true},
		{name: "no driver term", exprs: []string{`device.attributes["x.io"].a == "b"`}, wantErr: true},
		{name: "conflicting drivers", exprs: []string{`device.driver == "a.io"`, `device.driver == "b.io"`}, wantErr: true},
		{name: "no selectors", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := driverFromDeviceClass(deviceClass("c", tc.exprs...))
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestNodeSelectorMatches(t *testing.T) {
	node := newTestNode("node-a", map[string]string{"zone": "a", "cores": "64"})
	req := func(key string, op apiv1.NodeSelectorOperator, values ...string) apiv1.NodeSelectorRequirement {
		return apiv1.NodeSelectorRequirement{Key: key, Operator: op, Values: values}
	}
	cases := []struct {
		name  string
		terms []apiv1.NodeSelectorTerm
		want  bool
	}{
		{"in", []apiv1.NodeSelectorTerm{{MatchExpressions: []apiv1.NodeSelectorRequirement{req("zone", apiv1.NodeSelectorOpIn, "a")}}}, true},
		{"not in", []apiv1.NodeSelectorTerm{{MatchExpressions: []apiv1.NodeSelectorRequirement{req("zone", apiv1.NodeSelectorOpNotIn, "a")}}}, false},
		{"exists", []apiv1.NodeSelectorTerm{{MatchExpressions: []apiv1.NodeSelectorRequirement{req("zone", apiv1.NodeSelectorOpExists)}}}, true},
		{"does not exist", []apiv1.NodeSelectorTerm{{MatchExpressions: []apiv1.NodeSelectorRequirement{req("gpu", apiv1.NodeSelectorOpDoesNotExist)}}}, true},
		{"gt", []apiv1.NodeSelectorTerm{{MatchExpressions: []apiv1.NodeSelectorRequirement{req("cores", apiv1.NodeSelectorOpGt, "32")}}}, true},
		{"lt", []apiv1.NodeSelectorTerm{{MatchExpressions: []apiv1.NodeSelectorRequirement{req("cores", apiv1.NodeSelectorOpLt, "32")}}}, false},
		{"match fields", []apiv1.NodeSelectorTerm{{MatchFields: []apiv1.NodeSelectorRequirement{req("metadata.name", apiv1.NodeSelectorOpIn, "node-a")}}}, true},
		{"match fields not in", []apiv1.NodeSelectorTerm{{MatchFields: []apiv1.NodeSelectorRequirement{req("metadata.name", apiv1.NodeSelectorOpNotIn, "node-a")}}}, false},
		{"terms are ORed", []apiv1.NodeSelectorTerm{
			{MatchExpressions: []apiv1.NodeSelectorRequirement{req("zone", apiv1.NodeSelectorOpIn, "b")}},
			{MatchExpressions: []apiv1.NodeSelectorRequirement{req("zone", apiv1.NodeSelectorOpIn, "a")}},
		}, true},
		{"requirements are ANDed", []apiv1.NodeSelectorTerm{{MatchExpressions: []apiv1.NodeSelectorRequirement{
			req("zone", apiv1.NodeSelectorOpIn, "a"), req("gpu", apiv1.NodeSelectorOpExists),
		}}}, false},
		{"empty term", []apiv1.NodeSelectorTerm{{}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, nodeSelectorMatches(&apiv1.NodeSelector{NodeSelectorTerms: tc.terms}, node))
		})
	}
}

func TestQueryNodesByDRARejectsIncompletePoolGeneration(t *testing.T) {
	poolSlice := func(name, node, driver string, gen, count int64) *unstructured.Unstructured {
		s := draSlice(name, driver, map[string]interface{}{"nodeName": node}, draDevice("dev0", nil))
		pool := map[string]interface{}{"name": "shared", "generation": gen, "resourceSliceCount": count}
		require.NoError(t, unstructured.SetNestedMap(s.Object, pool, "spec", "pool"))
		return s
	}
	// Generation 1 (complete, two slices) is being replaced by generation
	// 2, of which only one of two slices has been published so far.
	a, _ := draAdapter(t, threeNodes(),
		poolSlice("g1-a", "node-a", testDriver, 1, 2),
		poolSlice("g1-b", "node-b", testDriver, 1, 2),
		poolSlice("g2-a", "node-a", testDriver, 2, 2),
		draSlice("other", "nic.example.com", map[string]interface{}{"nodeName": "node-c"}, draDevice("dev0", nil)))

	_, err := a.QueryNodesByDRA(context.Background(), &domain.QueryNodesByDRAOptions{
		DRASelectors: []domain.DRASelector{{Driver: testDriver}},
	})
	require.ErrorIs(t, err, ErrIncompleteResourcePool)

	_, err = a.QueryNodesByDRA(context.Background(), &domain.QueryNodesByDRAOptions{
		DRASelectors: []domain.DRASelector{{Attributes: []domain.LabelSelector{{Key: "family"}}}},
	})
	require.ErrorIs(t, err, ErrIncompleteResourcePool, "a selector without driver could match the pool")

	// A pool of an unrelated driver does not block discovery.
	assert.Equal(t, []string{"node-c"}, queryDRA(t, a, domain.DRASelector{Driver: "nic.example.com"}))
}

func TestQueryNodesByDRACompleteMultiSlicePool(t *testing.T) {
	var slices []runtime.Object
	for _, node := range []string{"node-a", "node-b"} {
		s := draSlice("s-"+node, testDriver, map[string]interface{}{"nodeName": node}, draDevice("dev0", nil))
		pool := map[string]interface{}{"name": "shared", "generation": int64(5), "resourceSliceCount": int64(2)}
		require.NoError(t, unstructured.SetNestedMap(s.Object, pool, "spec", "pool"))
		slices = append(slices, s)
	}
	a, _ := draAdapter(t, threeNodes(), slices...)
	assert.ElementsMatch(t, []string{"node-a", "node-b"}, queryDRA(t, a, domain.DRASelector{Driver: testDriver}))
}

func TestQueryNodesByDRARejectsEmptySelector(t *testing.T) {
	a, _ := draAdapter(t, threeNodes(),
		draSlice("a", testDriver, map[string]interface{}{"nodeName": "node-a"}, draDevice("dev0", map[string]interface{}{"family": strAttr("h100")})),
		draSlice("b", "nic.example.com", map[string]interface{}{"nodeName": "node-b"}, draDevice("dev0", nil)))

	valid := domain.DRASelector{Driver: testDriver}
	for name, selectors := range map[string][]domain.DRASelector{
		"empty":                 {{}},
		"blank attribute key":   {{Attributes: []domain.LabelSelector{{Value: "h100"}}}},
		"empty next to a valid": {valid, {}},
	} {
		t.Run(name, func(t *testing.T) {
			nodes, err := a.QueryNodesByDRA(context.Background(), &domain.QueryNodesByDRAOptions{DRASelectors: selectors})
			require.ErrorIs(t, err, domain.ErrEmptyDRASelector)
			assert.Empty(t, nodes)
		})
	}

	assert.Equal(t, []string{"node-a"}, queryDRA(t, a, valid))
	assert.Equal(t, []string{"node-a"}, queryDRA(t, a, domain.DRASelector{Attributes: []domain.LabelSelector{{Key: "family", Value: "h100"}}}))
}
