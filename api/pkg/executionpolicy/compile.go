package executionpolicy

import (
	"errors"
	"fmt"
	"sort"
	"time"

	dmdomain "github.com/Gthulhu/api/decisionmaker/domain"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
)

var (
	// ErrWorkloadNotSelected is returned when the policy's workloadSelector
	// does not select the workload.
	ErrWorkloadNotSelected = errors.New("workload is not selected by the policy")
	// ErrStalePlan is returned by CheckFresh when the allocation a plan was
	// built from has changed.
	ErrStalePlan = errors.New("execution plan is stale")
	// ErrBoostExpired is returned by CheckFresh once a boost TTL has passed.
	ErrBoostExpired = errors.New("execution plan boost has expired")
)

// Workload is one Pod instance the policy is compiled for, as observed on its
// node.
type Workload struct {
	PodUID    types.UID
	Namespace string
	NodeName  string
	Labels    map[string]string
	// AllocatedCPUs is the Pod's effective cpuset (DRA / cgroup / kubelet).
	// Nil means unknown.
	AllocatedCPUs []int
	// CPUToNUMA maps CPU ID to NUMA node on the Pod's node. Nil means
	// unknown.
	CPUToNUMA map[int]int
}

// CompileInput is everything a plan is compiled from.
type CompileInput struct {
	Policy   *DRAExecutionPolicy
	Workload Workload
	// Bindings are the observed claim allocations (the Manager's
	// ClaimBindingReader, or the Decision Maker's node-local copy);
	// bindings of other Pods are ignored.
	Bindings []dmdomain.ClaimBinding
	// BindingsSynced is the claim observer's synced flag.
	BindingsSynced bool
	// Classes is the admin-owned class table; nil means DefaultClasses().
	Classes ClassTable
	Now     time.Time
}

// Compile turns a policy into an execution plan for one workload.
//
// It returns an error only for invalid input (invalid policy, invalid class
// table, workload not selected, malformed cpuset). Problems with observed
// state — an unsynced observer, a missing or misplaced allocation, an unknown
// cpuset — produce a plan in PlanFallback state whose Reasons explain why it
// must not be applied.
func Compile(in CompileInput) (*ExecutionPlan, error) {
	classes := in.Classes
	if classes == nil {
		classes = DefaultClasses()
	}
	if err := ValidateClassTable(classes); err != nil {
		return nil, fmt.Errorf("invalid class table: %w", err)
	}
	policy := in.Policy
	if err := Validate(policy, classes); err != nil {
		return nil, fmt.Errorf("invalid policy: %w", err)
	}
	spec := policy.Spec
	w := in.Workload
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}

	// DRAExecutionPolicy is namespaced: both namespaces must be known and
	// equal, so missing input can never widen a policy's reach.
	if policy.Namespace == "" {
		return nil, errors.New("invalid policy: metadata.namespace is required")
	}
	if w.Namespace == "" {
		return nil, errors.New("invalid workload: namespace is required")
	}
	// Pod UID and node are the plan's identity: without them bindings,
	// freshness and supersession cannot be tied to one Pod instance.
	// This does not depend on failClosedOnStaleClaim.
	if w.PodUID == "" {
		return nil, errors.New("invalid workload: pod UID is required")
	}
	if w.NodeName == "" {
		return nil, errors.New("invalid workload: node name is required")
	}
	if policy.Namespace != w.Namespace {
		return nil, fmt.Errorf("%w: policy namespace %q, workload namespace %q", ErrWorkloadNotSelected, policy.Namespace, w.Namespace)
	}
	selector, err := metav1.LabelSelectorAsSelector(&spec.WorkloadSelector)
	if err != nil {
		return nil, fmt.Errorf("invalid policy: %w", err)
	}
	if !selector.Matches(labels.Set(w.Labels)) {
		return nil, ErrWorkloadNotSelected
	}

	envelope, err := normalizeCPUs(w.AllocatedCPUs)
	if err != nil {
		return nil, err
	}

	plan := &ExecutionPlan{
		PolicyNamespace:  policy.Namespace,
		PolicyName:       policy.Name,
		PolicyGeneration: policy.Generation,
		PodUID:           w.PodUID,
		NodeName:         w.NodeName,
		CompiledAt:       now,
		Fallback:         spec.fallback(),
		RequirePreview:   spec.requirePreview(),
		ReferencedClaims: append([]string(nil), spec.ResourceClaims...),
		Claims:           []ClaimProvenance{},
		Domain:           ExecutionDomain{CPUs: envelope},
	}

	// Allocation: only bindings of this Pod, for the referenced claims.
	var reasons, staleness []string
	if !in.BindingsSynced {
		// Unsynced or stale bindings fail closed regardless of
		// failClosedOnStaleClaim: CPU preferences would otherwise be
		// derived from allocations that may no longer exist.
		reasons = append(reasons, "claim observer has not synced")
	}
	byClaim := make(map[string][]dmdomain.ClaimBinding)
	for _, b := range in.Bindings {
		if types.UID(b.PodUID) == w.PodUID && b.ClaimNamespace == w.Namespace {
			byClaim[b.PodClaimName] = append(byClaim[b.PodClaimName], b)
		}
	}
	numa := make(map[int]bool)
	roots := make(map[string]bool)
	for _, name := range spec.ResourceClaims {
		bindings := byClaim[name]
		if len(bindings) == 0 {
			staleness = append(staleness, fmt.Sprintf("claim %q has no observed allocation for this Pod", name))
			continue
		}
		for _, b := range bindings {
			if b.NodeName != w.NodeName {
				// The allocation and the workload disagree on the node:
				// the binding cannot describe this workload instance.
				reasons = append(reasons, fmt.Sprintf("claim %q is bound on node %q, workload runs on %q", name, b.NodeName, w.NodeName))
			}
			// Independent of failClosedOnStaleClaim: an allocation whose
			// node selector excludes (or cannot be checked against) the
			// node is not usable there.
			switch b.NodeEligibility {
			case dmdomain.NodeEligible:
			case dmdomain.NodeIneligible:
				reasons = append(reasons, fmt.Sprintf("claim %q allocation's node selector excludes node %q", name, w.NodeName))
			default:
				reasons = append(reasons, fmt.Sprintf("claim %q allocation's node eligibility for node %q is unknown", name, w.NodeName))
			}
			plan.Claims = append(plan.Claims, ClaimProvenance{
				PodClaimName: name, ClaimUID: types.UID(b.ClaimUID), ClaimGeneration: b.ClaimGeneration,
				Request: b.Request, Driver: b.Driver, Pool: b.Pool, Device: b.Device,
				NodeName: b.NodeName, NodeEligibility: b.NodeEligibility,
				NUMANodes: normalizeNUMA(b.NUMANodes), PCIeRoot: b.PCIeRoot,
			})
			for _, n := range b.NUMANodes {
				numa[n] = true
			}
			if b.PCIeRoot != "" {
				roots[b.PCIeRoot] = true
			}
		}
	}
	if spec.failClosedOnStaleClaim() {
		reasons = append(reasons, staleness...)
	} else {
		plan.Warnings = append(plan.Warnings, staleness...)
	}
	plan.Domain.NUMANodes = sortedInts(numa)
	plan.Domain.PCIeRoots = sortedStrings(roots)

	// CPU envelope (invariant I1).
	switch {
	case envelope != nil && len(envelope) == 0:
		reasons = append(reasons, "allocated cpuset is empty")
	case envelope == nil:
		if spec.respectAllocatedCPUSet() {
			reasons = append(reasons, "allocated cpuset is unknown and respectAllocatedCPUSet is set")
		} else {
			plan.Warnings = append(plan.Warnings, "allocated cpuset is unknown; the plan names no CPUs")
		}
	}

	if len(reasons) > 0 {
		plan.State = PlanFallback
		plan.Reasons = reasons
		return plan, nil
	}

	// Locality inside the envelope.
	if spec.Topology.PreferSameNUMA && envelope != nil {
		switch {
		case len(numa) == 0:
			plan.Warnings = append(plan.Warnings, "preferSameNUMA: NUMA node of the allocated devices is unknown")
		case w.CPUToNUMA == nil:
			plan.Warnings = append(plan.Warnings, "preferSameNUMA: CPU-to-NUMA topology of the node is unknown")
		default:
			var local []int
			for _, cpu := range envelope {
				if n, ok := w.CPUToNUMA[cpu]; ok && numa[n] {
					local = append(local, cpu)
				}
			}
			if len(local) == 0 {
				plan.Warnings = append(plan.Warnings, "preferSameNUMA: no allocated CPU is on the devices' NUMA node(s)")
			}
			plan.Domain.DeviceLocalCPUs = local
		}
	}
	if spec.Topology.PreferSamePCIeRoot {
		if len(roots) == 0 {
			plan.Warnings = append(plan.Warnings, "preferSamePCIeRoot: PCIe root of the allocated devices is unknown")
		} else {
			plan.Warnings = append(plan.Warnings, "preferSamePCIeRoot: PCIe roots are recorded for provenance; v1alpha1 does not compile them into CPU preferences")
		}
	}

	boostTTL := spec.maxBoostDuration()
	for _, role := range spec.TaskRoles {
		params := classes[role.ExecutionClass]
		rp := RolePlan{
			Name:           role.Name,
			RegisteredRole: role.Selector.RegisteredRole,
			ExecutionClass: role.ExecutionClass,
			Priority:       params.Priority,
			TimeSliceNs:    params.TimeSlice.Nanoseconds(),
			Bounds:         params.bounds(),
			PreferredCPUs:  envelope,
		}
		if params.DeviceLocal && len(plan.Domain.DeviceLocalCPUs) > 0 {
			rp.PreferredCPUs = plan.Domain.DeviceLocalCPUs
		}
		rp.PreferredCPUs = append([]int(nil), rp.PreferredCPUs...)
		if params.Boosting() {
			expires := now.Add(boostTTL)
			rp.BoostExpiresAt = &expires
			rp.BoostDurationNs = boostTTL.Nanoseconds()
		}
		plan.Roles = append(plan.Roles, rp)
	}

	if err := plan.checkEnvelope(); err != nil {
		return nil, err
	}
	plan.State = PlanReady
	return plan, nil
}

// checkEnvelope enforces invariant I1 on the finished plan: every CPU a plan
// names is a member of the allocated cpuset.
func (p *ExecutionPlan) checkEnvelope() error {
	allowed := make(map[int]bool, len(p.Domain.CPUs))
	for _, c := range p.Domain.CPUs {
		allowed[c] = true
	}
	check := func(what string, cpus []int) error {
		for _, c := range cpus {
			if !allowed[c] {
				return fmt.Errorf("internal error: %s names CPU %d outside the allocated cpuset", what, c)
			}
		}
		return nil
	}
	if err := check("device-local CPUs", p.Domain.DeviceLocalCPUs); err != nil {
		return err
	}
	for _, r := range p.Roles {
		if err := check("role "+r.Name, r.PreferredCPUs); err != nil {
			return err
		}
	}
	return nil
}

// CheckFresh reports whether a Ready plan may still be applied, given the
// current observed bindings. It must be called immediately before every
// apply. A plan is stale when the observer is not synced, or when the
// complete binding tuples (claim UID, generation, driver / pool / device,
// node, NUMA nodes, PCIe root) of all claims the policy references differ
// from those the plan was built from — including a referenced claim that had
// no allocation at compile time and has one now (invariants I4, I9). A claim
// generation alone is not enough: allocation lives in status and can change
// without bumping metadata.generation. A boost whose TTL has passed yields
// ErrBoostExpired.
func (p *ExecutionPlan) CheckFresh(bindings []dmdomain.ClaimBinding, synced bool, now time.Time) error {
	if p.State != PlanReady {
		return nil
	}
	if !synced {
		return fmt.Errorf("%w: claim observer has not synced", ErrStalePlan)
	}
	referenced := make(map[string]bool, len(p.ReferencedClaims))
	for _, name := range p.ReferencedClaims {
		referenced[name] = true
	}
	want := make(map[string]int)
	for _, c := range p.Claims {
		want[provenanceKey(c)]++
	}
	got := make(map[string]int)
	for _, b := range bindings {
		if types.UID(b.PodUID) != p.PodUID || b.ClaimNamespace != p.PolicyNamespace || !referenced[b.PodClaimName] {
			continue
		}
		if b.NodeName != p.NodeName {
			return fmt.Errorf("%w: claim %q is now bound on node %q, plan is for %q", ErrStalePlan, b.PodClaimName, b.NodeName, p.NodeName)
		}
		if b.NodeEligibility != dmdomain.NodeEligible {
			return fmt.Errorf("%w: claim %q allocation node eligibility is %q", ErrStalePlan, b.PodClaimName, b.NodeEligibility)
		}
		got[provenanceKey(ClaimProvenance{
			PodClaimName: b.PodClaimName, ClaimUID: types.UID(b.ClaimUID), ClaimGeneration: b.ClaimGeneration,
			Request: b.Request, Driver: b.Driver, Pool: b.Pool, Device: b.Device,
			NodeName: b.NodeName, NodeEligibility: b.NodeEligibility,
			NUMANodes: normalizeNUMA(b.NUMANodes), PCIeRoot: b.PCIeRoot,
		})]++
	}
	if len(got) != len(want) {
		return fmt.Errorf("%w: allocation of referenced claims changed", ErrStalePlan)
	}
	for k, n := range want {
		if got[k] != n {
			return fmt.Errorf("%w: allocation of referenced claims changed", ErrStalePlan)
		}
	}
	for _, r := range p.Roles {
		if r.BoostExpiresAt != nil && !now.Before(*r.BoostExpiresAt) {
			return fmt.Errorf("%w: role %q", ErrBoostExpired, r.Name)
		}
	}
	return nil
}

func provenanceKey(c ClaimProvenance) string {
	return fmt.Sprintf("%s\x00%s\x00%d\x00%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00%v\x00%s",
		c.PodClaimName, c.ClaimUID, c.ClaimGeneration, c.Request, c.Driver, c.Pool, c.Device,
		c.NodeName, c.NodeEligibility, c.NUMANodes, c.PCIeRoot)
}

// normalizeNUMA returns a sorted, de-duplicated copy.
func normalizeNUMA(nodes []int) []int {
	set := make(map[int]bool, len(nodes))
	for _, n := range nodes {
		set[n] = true
	}
	return sortedInts(set)
}

// Supersedes reports whether p may replace old for the same policy and Pod.
// Policy generations never go backwards (invariant I5).
func (p *ExecutionPlan) Supersedes(old *ExecutionPlan) bool {
	if old == nil {
		return true
	}
	if p.PolicyNamespace != old.PolicyNamespace || p.PolicyName != old.PolicyName || p.PodUID != old.PodUID {
		return false
	}
	if p.PolicyGeneration != old.PolicyGeneration {
		return p.PolicyGeneration > old.PolicyGeneration
	}
	return !p.CompiledAt.Before(old.CompiledAt)
}

func normalizeCPUs(cpus []int) ([]int, error) {
	if cpus == nil {
		return nil, nil
	}
	if len(cpus) == 0 {
		return []int{}, nil
	}
	set := make(map[int]bool, len(cpus))
	for _, c := range cpus {
		if c < 0 {
			return nil, fmt.Errorf("invalid allocated CPU %d", c)
		}
		set[c] = true
	}
	return sortedInts(set), nil
}

func sortedInts(set map[int]bool) []int {
	if len(set) == 0 {
		return nil
	}
	out := make([]int, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Ints(out)
	return out
}

func sortedStrings(set map[string]bool) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}
