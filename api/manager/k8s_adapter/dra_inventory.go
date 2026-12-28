package k8sadapter

// DRA inventory discovery.
//
// Everything in this file reads ResourceSlice objects, which describe DRA
// *inventory*: which devices a driver publishes and on which nodes they are
// reachable. It answers "which nodes expose a matching device", never "which
// device is allocated to which workload". Actual allocation lives in
// ResourceClaim.status.allocation and is observed separately by the
// claimObserver (claim_bindings.go).

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/Gthulhu/api/manager/domain"
	apiv1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/selection"
)

// draAPIVersions lists the resource.k8s.io versions tried for inventory
// discovery, newest first. resource.k8s.io/v1 is GA since Kubernetes v1.34
// and is the only version that serves ResourceSlice on >= 1.34 clusters
// (v1alpha3 stopped serving it in 1.34). v1beta2 (1.33+) shares the v1 device
// shape; v1beta1 (1.32+) still wraps attributes in a "basic" object. A version
// is only skipped when the API server reports it as not found.
var draAPIVersions = []string{"v1", "v1beta2", "v1beta1"}

func resourceSliceGVRFor(version string) schema.GroupVersionResource {
	return schema.GroupVersionResource{Group: "resource.k8s.io", Version: version, Resource: "resourceslices"}
}

func deviceClassGVRFor(version string) schema.GroupVersionResource {
	return schema.GroupVersionResource{Group: "resource.k8s.io", Version: version, Resource: "deviceclasses"}
}

// QueryNodesByDRA is DRA-aware node *discovery* (inventory level, best
// effort): it returns the nodes that expose at least one device matching any
// of the given DRASelectors, according to the ResourceSlices published by DRA
// drivers. It does not consult ResourceClaim allocations, so a returned node
// is not guaranteed to have a free device or to run the target workload.
func (a *Adapter) QueryNodesByDRA(ctx context.Context, opt *domain.QueryNodesByDRAOptions) ([]*domain.Node, error) {
	if opt == nil {
		return nil, domain.ErrNilQueryInput
	}
	if a == nil || a.dynamicClient == nil || a.client == nil {
		return nil, domain.ErrNoClient
	}
	if len(opt.DRASelectors) == 0 {
		return nil, nil
	}
	if err := domain.ValidateDRASelectors(opt.DRASelectors); err != nil {
		return nil, err
	}

	slices, version, err := a.listResourceSlices(ctx)
	if err != nil {
		return nil, err
	}

	matchers := make([]draMatcher, 0, len(opt.DRASelectors))
	for _, selector := range opt.DRASelectors {
		m, err := a.newDRAMatcher(ctx, version, selector)
		if err != nil {
			return nil, err
		}
		matchers = append(matchers, m)
	}

	current, incomplete := currentPoolSlices(slices)
	for _, pool := range incomplete {
		// Failing (instead of returning fewer nodes) lets callers keep
		// existing intents and retry once the driver finishes publishing.
		if anyMatcherCouldSelectDriver(matchers, pool.driver) {
			return nil, fmt.Errorf("%w: driver %q pool %q is being republished (newest generation is incomplete); retry later",
				ErrIncompleteResourcePool, pool.driver, pool.pool)
		}
	}

	scopes := matchingNodeScopes(current, matchers)
	if len(scopes) == 0 {
		return nil, nil
	}

	nodeList, err := a.client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list nodes: %w", err)
	}
	// Most inventory is scoped to one node by name: index those so the
	// per-node work only scans selector scopes.
	byName := make(map[string]bool)
	var selectorScopes []nodeScope
	for _, scope := range scopes {
		if scope.nodeName != "" {
			byName[scope.nodeName] = true
		} else {
			selectorScopes = append(selectorScopes, scope)
		}
	}
	results := make([]*domain.Node, 0)
	for i := range nodeList.Items {
		node := &nodeList.Items[i]
		matched := byName[node.Name]
		for j := 0; !matched && j < len(selectorScopes); j++ {
			matched = selectorScopes[j].matches(node)
		}
		if matched {
			results = append(results, nodeToDomain(node))
		}
	}
	return results, nil
}

// ErrIncompleteResourcePool is returned while a relevant DRA pool is only
// partly published.
var ErrIncompleteResourcePool = errors.New("incomplete DRA resource pool")

func anyMatcherCouldSelectDriver(matchers []draMatcher, driver string) bool {
	for _, m := range matchers {
		if m.drivers == nil {
			return true
		}
		for _, d := range m.drivers {
			if d == driver {
				return true
			}
		}
	}
	return false
}

// listResourceSlices lists ResourceSlices from the newest served
// resource.k8s.io version and returns that version.
func (a *Adapter) listResourceSlices(ctx context.Context) ([]unstructured.Unstructured, string, error) {
	var lastErr error
	for _, version := range draAPIVersions {
		list, err := a.dynamicClient.Resource(resourceSliceGVRFor(version)).List(ctx, metav1.ListOptions{})
		if err == nil {
			return list.Items, version, nil
		}
		if !apierrors.IsNotFound(err) {
			return nil, "", fmt.Errorf("list resource.k8s.io/%s resourceslices: %w", version, err)
		}
		lastErr = err
	}
	return nil, "", fmt.Errorf("list resourceslices: no supported resource.k8s.io version (%s) is served: %w",
		strings.Join(draAPIVersions, ", "), lastErr)
}

// currentPoolSlices keeps only the slices of the newest generation of each
// (driver, pool). Drivers bump spec.pool.generation when they republish a
// pool; older slices may linger until garbage collected and must not
// advertise devices that are gone.
//
// It also reports the pools whose newest generation is not yet complete
// (fewer slices than spec.pool.resourceSliceCount). Per the DRA pool
// consistency contract such a pool must not be used: the newest slices are
// only part of the pool, and the older ones are already outdated.
func currentPoolSlices(slices []unstructured.Unstructured) ([]*unstructured.Unstructured, []poolKey) {
	type poolState struct {
		generation int64
		published  int64
		expected   int64
	}
	pools := make(map[poolKey]*poolState)
	for i := range slices {
		s := &slices[i]
		if s.GetDeletionTimestamp() != nil {
			continue
		}
		key, gen := slicePool(s)
		count, _, _ := unstructured.NestedInt64(s.Object, "spec", "pool", "resourceSliceCount")
		st, ok := pools[key]
		if !ok || gen > st.generation {
			st = &poolState{generation: gen}
			pools[key] = st
		}
		if gen == st.generation {
			st.published++
			if count > st.expected {
				st.expected = count
			}
		}
	}
	var incomplete []poolKey
	for key, st := range pools {
		// resourceSliceCount is required (>= 1) in resource.k8s.io/v1; a
		// missing value cannot be checked and is treated as complete.
		if st.expected > 0 && st.published < st.expected {
			incomplete = append(incomplete, key)
		}
	}
	sort.Slice(incomplete, func(i, j int) bool {
		if incomplete[i].driver != incomplete[j].driver {
			return incomplete[i].driver < incomplete[j].driver
		}
		return incomplete[i].pool < incomplete[j].pool
	})
	result := make([]*unstructured.Unstructured, 0, len(slices))
	for i := range slices {
		s := &slices[i]
		if s.GetDeletionTimestamp() != nil {
			continue
		}
		key, gen := slicePool(s)
		if st := pools[key]; st != nil && gen == st.generation {
			result = append(result, s)
		}
	}
	return result, incomplete
}

func slicePool(s *unstructured.Unstructured) (poolKey, int64) {
	gen, _, _ := unstructured.NestedInt64(s.Object, "spec", "pool", "generation")
	return poolKey{
		driver: getUnstructuredStr(s.Object, "spec", "driver"),
		pool:   getUnstructuredStr(s.Object, "spec", "pool", "name"),
	}, gen
}

// draMatcher is a DRASelector resolved against the cluster: a DeviceClass
// reference has been translated into the DRA driver it selects.
type draMatcher struct {
	// drivers restricts matching devices to these driver names. Empty means
	// any driver.
	drivers    []string
	attributes []domain.LabelSelector
}

func (a *Adapter) newDRAMatcher(ctx context.Context, version string, selector domain.DRASelector) (draMatcher, error) {
	m := draMatcher{attributes: selector.Attributes}
	if selector.Driver != "" {
		m.drivers = []string{selector.Driver}
	}
	if selector.DeviceClass == "" {
		return m, nil
	}
	classDriver, err := a.deviceClassDriver(ctx, version, selector.DeviceClass)
	if err != nil {
		return draMatcher{}, err
	}
	if selector.Driver != "" && selector.Driver != classDriver {
		// Both were given but disagree: nothing can satisfy both.
		m.drivers = []string{}
		return m, nil
	}
	m.drivers = []string{classDriver}
	return m, nil
}

// driverEqualityRe matches a whole conjunct of the form
// `device.driver == "name"` (either quote style, either operand order).
var driverEqualityRe = regexp.MustCompile(
	`^(?:device\.driver\s*==\s*(?:"([^"\\]*)"|'([^'\\]*)')|(?:"([^"\\]*)"|'([^'\\]*)')\s*==\s*device\.driver)$`)

// driverReferenceRe finds any reference to the device's driver.
var driverReferenceRe = regexp.MustCompile(`\bdevice\.driver\b`)

// deviceClassDriver resolves a DeviceClass name to the DRA driver it selects.
//
// A DeviceClass is not a driver: it is a cluster-scoped object whose
// spec.selectors hold CEL expressions over devices. Gthulhu does not embed a
// CEL evaluator, so it extracts the `device.driver == "..."` term that
// virtually every DeviceClass uses and narrows discovery to that driver. Any
// other CEL terms are not evaluated, so the result is a superset of the
// devices the class really selects (inventory-level, best effort). A class
// whose driver cannot be determined is reported as an error rather than
// guessed; callers can set DRASelector.Driver explicitly instead.
func (a *Adapter) deviceClassDriver(ctx context.Context, version, className string) (string, error) {
	class, err := a.dynamicClient.Resource(deviceClassGVRFor(version)).Get(ctx, className, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("get resource.k8s.io/%s deviceclass %q: %w", version, className, err)
	}
	driver, err := driverFromDeviceClass(class)
	if err != nil {
		return "", fmt.Errorf("deviceclass %q: %w", className, err)
	}
	return driver, nil
}

func driverFromDeviceClass(class *unstructured.Unstructured) (string, error) {
	selectors, _, _ := unstructured.NestedSlice(class.Object, "spec", "selectors")
	found := make(map[string]struct{})
	for _, raw := range selectors {
		sel, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		drivers, err := celConjunctDrivers(getUnstructuredStr(sel, "cel", "expression"))
		if err != nil {
			return "", err
		}
		for _, d := range drivers {
			found[d] = struct{}{}
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("cannot determine the DRA driver from its CEL selectors; set the selector's driver field instead")
	case 1:
		for name := range found {
			return name, nil
		}
	}
	return "", fmt.Errorf("CEL selectors require more than one DRA driver; no device can match")
}

// celConjunctDrivers extracts the drivers that a CEL expression requires.
//
// Only a restricted syntax is understood: the expression is split into its
// top-level `&&` conjuncts. A conjunct that is exactly
// `device.driver == "name"` (optionally parenthesised) requires that driver.
// A conjunct that does not mention device.driver is ignored, which can only
// widen the match. Any other conjunct that mentions device.driver — a
// negation, a disjunction, a comparison with false, a function call — is
// rejected, because treating it as a positive requirement could select the
// wrong driver.
func celConjunctDrivers(expr string) ([]string, error) {
	return conjunctDrivers(stripCELComments(expr))
}

func conjunctDrivers(expr string) ([]string, error) {
	expr = stripOuterParens(strings.TrimSpace(expr))
	conjuncts := splitTopLevelAnd(expr)
	if len(conjuncts) > 1 {
		// (a && b) && c: each part may itself be a parenthesised
		// conjunction, so recurse after removing its enclosing parens.
		var drivers []string
		for _, c := range conjuncts {
			d, err := conjunctDrivers(c)
			if err != nil {
				return nil, err
			}
			drivers = append(drivers, d...)
		}
		return drivers, nil
	}
	var drivers []string
	for _, c := range conjuncts {
		c = strings.TrimSpace(c)
		if m := driverEqualityRe.FindStringSubmatch(c); m != nil {
			for _, name := range m[1:] {
				if name != "" {
					drivers = append(drivers, name)
					break
				}
			}
			continue
		}
		if driverReferenceRe.MatchString(c) {
			return nil, fmt.Errorf("unsupported CEL condition on device.driver %q; set the selector's driver field instead", c)
		}
	}
	return drivers, nil
}

// stripCELComments removes CEL line comments (`// ...` up to the end of
// the line) that are outside string literals, so commented-out text can
// never be read as a condition.
func stripCELComments(expr string) string {
	var b strings.Builder
	var quote byte
	for i := 0; i < len(expr); i++ {
		ch := expr[i]
		if quote != 0 {
			b.WriteByte(ch)
			switch ch {
			case '\\':
				if i+1 < len(expr) {
					i++
					b.WriteByte(expr[i])
				}
			case quote:
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
		} else if ch == '/' && i+1 < len(expr) && expr[i+1] == '/' {
			for i < len(expr) && expr[i] != '\n' {
				i++
			}
			if i < len(expr) {
				b.WriteByte('\n')
			}
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}

// splitTopLevelAnd splits a CEL expression on `&&` operators that are outside
// parentheses, brackets and string literals. `||` and the ternary operator
// bind more loosely than `&&`, so when either appears at the top level the
// expression is not a conjunction and is returned whole.
func splitTopLevelAnd(expr string) []string {
	var parts []string
	depth, start := 0, 0
	var quote byte
	for i := 0; i < len(expr); i++ {
		ch := expr[i]
		if quote != 0 {
			switch ch {
			case '\\':
				i++
			case quote:
				quote = 0
			}
			continue
		}
		switch ch {
		case '"', '\'':
			quote = ch
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case '?':
			if depth == 0 {
				return []string{expr}
			}
		case '|':
			if depth == 0 && i+1 < len(expr) && expr[i+1] == '|' {
				return []string{expr}
			}
		case '&':
			if depth == 0 && i+1 < len(expr) && expr[i+1] == '&' {
				parts = append(parts, expr[start:i])
				i++
				start = i + 1
			}
		}
	}
	return append(parts, expr[start:])
}

// stripOuterParens removes parentheses that enclose the whole expression.
func stripOuterParens(expr string) string {
	for len(expr) >= 2 && expr[0] == '(' && expr[len(expr)-1] == ')' {
		depth := 0
		enclosesAll := true
		var quote byte
		for i := 0; i < len(expr)-1; i++ {
			ch := expr[i]
			if quote != 0 {
				switch ch {
				case '\\':
					i++
				case quote:
					quote = 0
				}
				continue
			}
			switch ch {
			case '"', '\'':
				quote = ch
			case '(':
				depth++
			case ')':
				depth--
			}
			if depth == 0 {
				enclosesAll = false
				break
			}
		}
		if !enclosesAll {
			break
		}
		expr = strings.TrimSpace(expr[1 : len(expr)-1])
	}
	return expr
}

// matchingNodeScopes returns the node scope of every device (in the given
// slices) that satisfies at least one matcher.
func matchingNodeScopes(slices []*unstructured.Unstructured, matchers []draMatcher) []nodeScope {
	var scopes []nodeScope
	for _, s := range slices {
		driver := getUnstructuredStr(s.Object, "spec", "driver")
		perDevice, _, _ := unstructured.NestedBool(s.Object, "spec", "perDeviceNodeSelection")
		sliceScope := nodeScopeFrom(s.Object, "spec")

		devices, _, _ := unstructured.NestedSlice(s.Object, "spec", "devices")
		for _, raw := range devices {
			device, ok := raw.(map[string]interface{})
			if !ok {
				continue
			}
			if !anyMatcherMatches(matchers, driver, device) {
				continue
			}
			scope := sliceScope
			if perDevice {
				scope = nodeScopeFrom(device)
			}
			if scope.empty() {
				continue
			}
			scopes = append(scopes, scope)
			if scope.allNodes {
				return []nodeScope{scope}
			}
			if !perDevice {
				// Every device in this slice shares the slice's scope.
				break
			}
		}
	}
	return scopes
}

func anyMatcherMatches(matchers []draMatcher, driver string, device map[string]interface{}) bool {
	for _, m := range matchers {
		if m.matches(driver, device) {
			return true
		}
	}
	return false
}

func (m draMatcher) matches(driver string, device map[string]interface{}) bool {
	if m.drivers != nil {
		ok := false
		for _, d := range m.drivers {
			if d == driver {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if len(m.attributes) == 0 {
		return true
	}
	return deviceAttributesMatch(driver, deviceAttributes(device), m.attributes)
}

// deviceAttributes returns a device's attribute map. resource.k8s.io/v1 and
// v1beta2 keep attributes inline on the device; v1beta1 nests them under
// "basic".
func deviceAttributes(device map[string]interface{}) map[string]interface{} {
	if attrs, found, err := unstructured.NestedMap(device, "attributes"); err == nil && found {
		return attrs
	}
	if attrs, found, err := unstructured.NestedMap(device, "basic", "attributes"); err == nil && found {
		return attrs
	}
	return nil
}

// qualifyAttributeName expands a DRA attribute name to its fully qualified
// "<domain>/<name>" form. Per the DRA API, a name without a domain belongs to
// the driver's own domain.
func qualifyAttributeName(name, driver string) string {
	if strings.Contains(name, "/") {
		return name
	}
	return driver + "/" + name
}

// deviceAttributesMatch reports whether every wanted attribute is present
// (and, when a value is given, equal) on the device. Names are compared in
// their qualified form, so selecting "family" matches a device attribute
// published as "gpu.nvidia.com/family" by the gpu.nvidia.com driver, and
// vice versa.
func deviceAttributesMatch(driver string, attrs map[string]interface{}, wanted []domain.LabelSelector) bool {
	qualified := make(map[string]interface{}, len(attrs))
	for k, v := range attrs {
		qualified[qualifyAttributeName(k, driver)] = v
	}
	for _, sel := range wanted {
		raw, ok := qualified[qualifyAttributeName(sel.Key, driver)]
		if !ok {
			return false
		}
		if sel.Value == "" {
			continue
		}
		if attributeValueToString(raw) != sel.Value {
			return false
		}
	}
	return true
}

// attributeValueToString stringifies a DRA device attribute value. Attribute
// values are encoded as a map with exactly one of "string"/"int"/"bool"/
// "version" set, per the resource.k8s.io DeviceAttribute schema.
func attributeValueToString(raw interface{}) string {
	m, ok := raw.(map[string]interface{})
	if !ok {
		return fmt.Sprintf("%v", raw)
	}
	for _, key := range []string{"string", "int", "bool", "version"} {
		if v, ok := m[key]; ok {
			return fmt.Sprintf("%v", v)
		}
	}
	return ""
}

// nodeScope is where a device is reachable. In resource.k8s.io/v1 exactly one
// of nodeName, nodeSelector or allNodes is set, either on the slice or — when
// spec.perDeviceNodeSelection is true — on each device.
type nodeScope struct {
	nodeName     string
	allNodes     bool
	nodeSelector *apiv1.NodeSelector
}

func nodeScopeFrom(obj map[string]interface{}, fields ...string) nodeScope {
	var scope nodeScope
	scope.nodeName = getUnstructuredStr(obj, append(fields, "nodeName")...)
	scope.allNodes, _, _ = unstructured.NestedBool(obj, append(fields, "allNodes")...)
	if raw, found, err := unstructured.NestedMap(obj, append(fields, "nodeSelector")...); err == nil && found {
		var sel apiv1.NodeSelector
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &sel); err == nil {
			scope.nodeSelector = &sel
		}
	}
	return scope
}

func (s nodeScope) empty() bool {
	return s.nodeName == "" && !s.allNodes && s.nodeSelector == nil
}

func (s nodeScope) matches(node *apiv1.Node) bool {
	switch {
	case s.allNodes:
		return true
	case s.nodeName != "":
		return s.nodeName == node.Name
	case s.nodeSelector != nil:
		return nodeSelectorMatches(s.nodeSelector, node)
	}
	return false
}

// nodeSelectorMatches evaluates a core/v1 NodeSelector: terms are ORed, the
// requirements inside a term are ANDed, and an empty term matches nothing.
func nodeSelectorMatches(sel *apiv1.NodeSelector, node *apiv1.Node) bool {
	for _, term := range sel.NodeSelectorTerms {
		if nodeSelectorTermMatches(term, node) {
			return true
		}
	}
	return false
}

func nodeSelectorTermMatches(term apiv1.NodeSelectorTerm, node *apiv1.Node) bool {
	if len(term.MatchExpressions) == 0 && len(term.MatchFields) == 0 {
		return false
	}
	if !requirementsMatch(term.MatchExpressions, labels.Set(node.Labels)) {
		return false
	}
	return fieldRequirementsMatch(term.MatchFields, node)
}

// fieldRequirementsMatch evaluates matchFields. Like the kube-scheduler, only
// metadata.name with In / NotIn is supported; anything else matches nothing.
func fieldRequirementsMatch(reqs []apiv1.NodeSelectorRequirement, node *apiv1.Node) bool {
	for _, req := range reqs {
		if req.Key != "metadata.name" {
			return false
		}
		found := false
		for _, v := range req.Values {
			if v == node.Name {
				found = true
				break
			}
		}
		switch req.Operator {
		case apiv1.NodeSelectorOpIn:
			if !found {
				return false
			}
		case apiv1.NodeSelectorOpNotIn:
			if found {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func requirementsMatch(reqs []apiv1.NodeSelectorRequirement, set labels.Set) bool {
	for _, req := range reqs {
		op, ok := nodeSelectorOperators[req.Operator]
		if !ok {
			return false
		}
		r, err := labels.NewRequirement(req.Key, op, req.Values)
		if err != nil || !r.Matches(set) {
			return false
		}
	}
	return true
}

var nodeSelectorOperators = map[apiv1.NodeSelectorOperator]selection.Operator{
	apiv1.NodeSelectorOpIn:           selection.In,
	apiv1.NodeSelectorOpNotIn:        selection.NotIn,
	apiv1.NodeSelectorOpExists:       selection.Exists,
	apiv1.NodeSelectorOpDoesNotExist: selection.DoesNotExist,
	apiv1.NodeSelectorOpGt:           selection.GreaterThan,
	apiv1.NodeSelectorOpLt:           selection.LessThan,
}
