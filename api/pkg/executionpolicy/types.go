// Package executionpolicy implements the static DRAExecutionPolicy of
// Claim2Core Phase 4 (see docs/claim2core.md and issue #145).
//
// A DRAExecutionPolicy states portable workload intent — which task roles
// exist and which bounded execution class each one gets — and is compiled,
// per workload instance, into an ExecutionPlan. Compilation takes the
// workload's actual DRA allocation (ResourceClaim bindings, never
// ResourceSlice inventory) and its allocated cpuset as inputs; the cpuset is
// a hard boundary that no plan may cross.
//
// This package is pure: it does not talk to Kubernetes or to BPF maps.
// Callers feed it observed state and apply (or preview) the plan it returns.
package executionpolicy

import (
	"time"

	dmdomain "github.com/Gthulhu/api/decisionmaker/domain"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	Group      = "scheduling.gthulhu.io"
	Version    = "v1alpha1"
	APIVersion = Group + "/" + Version
	Kind       = "DRAExecutionPolicy"
)

// ExecutionClass is a bounded, admin-defined execution behaviour. Policies
// reference classes by name; they never carry raw priorities or time slices.
type ExecutionClass string

const (
	ClassLatencyCritical       ExecutionClass = "latency-critical"
	ClassThroughputOriented    ExecutionClass = "throughput-oriented"
	ClassCommunicationProgress ExecutionClass = "communication-progress"
	ClassBackground            ExecutionClass = "background"
)

// FallbackDefaultScheduler leaves the workload's tasks to the scheduler's
// default behaviour (no Claim2Core entries). It is the only fallback in
// v1alpha1.
const FallbackDefaultScheduler = "default-scheduler"

const (
	// DefaultMaxBoostDuration applies when safety.maxBoostDuration is unset.
	DefaultMaxBoostDuration = 30 * time.Second
	// MaxBoostDurationLimit is the hard upper bound on any boost TTL.
	MaxBoostDurationLimit = 5 * time.Minute
)

// DRAExecutionPolicy is the scheduling.gthulhu.io/v1alpha1 DRAExecutionPolicy
// resource.
type DRAExecutionPolicy struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              DRAExecutionPolicySpec `json:"spec"`
}

type DRAExecutionPolicySpec struct {
	// WorkloadSelector selects the Pods the policy applies to. It must not be
	// empty: an empty selector would match every Pod in the namespace.
	WorkloadSelector metav1.LabelSelector `json:"workloadSelector"`
	// ResourceClaims lists the Pod-local claim reference names
	// (pod.spec.resourceClaims[].name) whose allocation defines the
	// workload's execution envelope.
	ResourceClaims []string       `json:"resourceClaims"`
	Topology       TopologyPolicy `json:"topology,omitempty"`
	TaskRoles      []TaskRole     `json:"taskRoles"`
	Safety         SafetyPolicy   `json:"safety,omitempty"`
}

type TopologyPolicy struct {
	// RespectAllocatedCPUSet requires the workload's allocated cpuset to be
	// known before a plan is produced. Defaults to true. Independently of
	// this flag, a plan never names a CPU outside a known cpuset.
	RespectAllocatedCPUSet *bool `json:"respectAllocatedCPUSet,omitempty"`
	// PreferSameNUMA narrows device-local roles to allocated CPUs on the
	// NUMA node(s) of the allocated devices.
	PreferSameNUMA bool `json:"preferSameNUMA,omitempty"`
	// PreferSamePCIeRoot records the allocated devices' PCIe roots. In
	// v1alpha1 it is carried for provenance only.
	PreferSamePCIeRoot bool `json:"preferSamePCIeRoot,omitempty"`
}

type TaskRole struct {
	Name           string           `json:"name"`
	Selector       TaskRoleSelector `json:"selector"`
	ExecutionClass ExecutionClass   `json:"executionClass"`
}

// TaskRoleSelector identifies the tasks of a role. RegisteredRole is the role
// name a workload adapter assigns (decisionmaker RoleMatch.Role).
type TaskRoleSelector struct {
	RegisteredRole string `json:"registeredRole"`
}

type SafetyPolicy struct {
	// RequirePreview demands that the plan is exposed through preview before
	// it is applied. Defaults to true.
	RequirePreview *bool `json:"requirePreview,omitempty"`
	// MaxBoostDuration is the TTL of any boosting class. Defaults to
	// DefaultMaxBoostDuration and may not exceed MaxBoostDurationLimit.
	MaxBoostDuration *metav1.Duration `json:"maxBoostDuration,omitempty"`
	// FailClosedOnStaleClaim falls back when a referenced claim has no
	// current allocation or the claim observer has not synced. Defaults to
	// true.
	FailClosedOnStaleClaim *bool `json:"failClosedOnStaleClaim,omitempty"`
	// Fallback is what happens when no plan can be applied. Defaults to
	// "default-scheduler".
	Fallback string `json:"fallback,omitempty"`
}

func boolOr(v *bool, def bool) bool {
	if v == nil {
		return def
	}
	return *v
}

func (s DRAExecutionPolicySpec) respectAllocatedCPUSet() bool {
	return boolOr(s.Topology.RespectAllocatedCPUSet, true)
}

func (s DRAExecutionPolicySpec) requirePreview() bool {
	return boolOr(s.Safety.RequirePreview, true)
}

func (s DRAExecutionPolicySpec) failClosedOnStaleClaim() bool {
	return boolOr(s.Safety.FailClosedOnStaleClaim, true)
}

func (s DRAExecutionPolicySpec) maxBoostDuration() time.Duration {
	if s.Safety.MaxBoostDuration == nil {
		return DefaultMaxBoostDuration
	}
	return s.Safety.MaxBoostDuration.Duration
}

func (s DRAExecutionPolicySpec) fallback() string {
	if s.Safety.Fallback == "" {
		return FallbackDefaultScheduler
	}
	return s.Safety.Fallback
}

// ClassParams are the concrete runtime parameters behind an execution class.
// Priority follows qumun strategy semantics: 1..9 are preemptive, 10..20 apply
// decreasing virtual-time reduction (lower positive value is stronger), and 0
// is non-boosting. TimeSlice maps to a strategy's executionTime.
type ClassParams struct {
	Priority  int
	TimeSlice time.Duration
	// Omitted endpoints inherit the static value, including on old class tables.
	// MinPriority is the strongest (numerically lowest) positive level and
	// MaxPriority is the weakest (numerically highest) positive level; both
	// must lie in the same band (1..9 or 10..20) as Priority.
	MinPriority, MaxPriority *int
	// AllowDeboost lets sustained background-starvation backoff step past
	// MaxPriority to priority 0 (withdrawing the boost).
	AllowDeboost               bool
	MinTimeSlice, MaxTimeSlice *time.Duration
	// DeviceLocal prefers CPUs local to the allocated devices.
	DeviceLocal bool
}

// ControllerBounds is the per-class runtime modulation range approved at
// preview time, with omitted endpoints resolved to the static class defaults.
// MinPriority (strongest) and MaxPriority (weakest positive) must stay within
// one qumun priority band (1..9 preemptive or 10..20 vtime); AllowDeboost
// permits backoff past MaxPriority to priority 0 (off).
// MinTimeSlice and MaxTimeSlice serialize as integer nanoseconds.
type ControllerBounds struct {
	MinPriority  int           `json:"minPriority"`
	MaxPriority  int           `json:"maxPriority"`
	AllowDeboost bool          `json:"allowDeboost,omitempty"`
	MinTimeSlice time.Duration `json:"minTimeSliceNs"`
	MaxTimeSlice time.Duration `json:"maxTimeSliceNs"`
}

func (p ClassParams) bounds() *ControllerBounds {
	b := ControllerBounds{p.Priority, p.Priority, p.AllowDeboost, p.TimeSlice, p.TimeSlice}
	if p.MinPriority != nil {
		b.MinPriority = *p.MinPriority
	}
	if p.MaxPriority != nil {
		b.MaxPriority = *p.MaxPriority
	}
	if p.MinTimeSlice != nil {
		b.MinTimeSlice = *p.MinTimeSlice
	}
	if p.MaxTimeSlice != nil {
		b.MaxTimeSlice = *p.MaxTimeSlice
	}
	if b == (ControllerBounds{p.Priority, p.Priority, false, p.TimeSlice, p.TimeSlice}) {
		return nil
	}
	return &b
}

func (b ControllerBounds) validRange() bool {
	return b.MinPriority >= MinClassPriority &&
		b.MinPriority <= b.MaxPriority &&
		b.MaxPriority <= MaxClassPriority &&
		SamePriorityBand(b.MinPriority, b.MaxPriority) &&
		0 < b.MinTimeSlice &&
		b.MinTimeSlice <= b.MaxTimeSlice &&
		b.MaxTimeSlice <= MaxClassTimeSlice
}

// Contains reports whether (priority, slice) lies inside b, respects the
// global class ceilings, and stays within one qumun priority band (plus
// priority 0 when AllowDeboost is enabled).
func (b ControllerBounds) Contains(priority int, slice time.Duration) bool {
	if !b.validRange() {
		return false
	}
	prioOK := (priority >= b.MinPriority && priority <= b.MaxPriority) ||
		(priority == 0 && b.AllowDeboost)
	return prioOK && slice >= b.MinTimeSlice && slice <= b.MaxTimeSlice
}

// ValidFor reports whether b is a valid modulation range for a class with
// static baseline (priority, slice). Non-boosting classes cannot be modulated
// because they have no boost TTL and the priority map has no slice-only state.
func (b ControllerBounds) ValidFor(priority int, slice time.Duration) bool {
	return priority > 0 &&
		b.validRange() &&
		priority >= b.MinPriority && priority <= b.MaxPriority &&
		slice >= b.MinTimeSlice && slice <= b.MaxTimeSlice
}

// Boosting reports whether the class raises priority and is therefore
// subject to the boost TTL.
func (p ClassParams) Boosting() bool { return p.Priority > 0 }

// ClassTable is the admin-owned mapping from execution class to runtime
// parameters. Policies may only reference classes present in the table.
type ClassTable map[ExecutionClass]ClassParams

const (
	// MaxClassTimeSlice bounds any class's time slice.
	MaxClassTimeSlice = 100 * time.Millisecond
)

// DefaultClasses returns the built-in class table.
func DefaultClasses() ClassTable {
	return ClassTable{
		ClassLatencyCritical:       {Priority: 10, TimeSlice: 2 * time.Millisecond, DeviceLocal: true},
		ClassCommunicationProgress: {Priority: 5, TimeSlice: 1 * time.Millisecond, DeviceLocal: true},
		ClassThroughputOriented:    {Priority: 0, TimeSlice: 20 * time.Millisecond},
		ClassBackground:            {Priority: 0, TimeSlice: 5 * time.Millisecond},
	}
}

// PlanState says whether a plan may be applied.
type PlanState string

const (
	// PlanReady can be applied (after preview, when required).
	PlanReady PlanState = "Ready"
	// PlanFallback must not be applied; the policy's fallback is used and
	// Reasons explain why.
	PlanFallback PlanState = "Fallback"
)

// ExecutionPlan is the compiled, per-workload result of a DRAExecutionPolicy.
// It carries everything needed to preview, explain and verify it.
type ExecutionPlan struct {
	PolicyNamespace  string    `json:"policyNamespace"`
	PolicyName       string    `json:"policyName"`
	PolicyGeneration int64     `json:"policyGeneration"`
	PodUID           types.UID `json:"podUID"`
	NodeName         string    `json:"nodeName"`
	CompiledAt       time.Time `json:"compiledAt"`

	State          PlanState `json:"state"`
	Fallback       string    `json:"fallback"`
	Reasons        []string  `json:"reasons,omitempty"`
	Warnings       []string  `json:"warnings,omitempty"`
	RequirePreview bool      `json:"requirePreview"`

	// ReferencedClaims is the policy's complete spec.resourceClaims list,
	// including claims that had no allocation at compile time.
	ReferencedClaims []string `json:"referencedClaims"`
	// Claims is the provenance: every allocation the plan was built from.
	Claims []ClaimProvenance `json:"claims"`
	Domain ExecutionDomain   `json:"domain"`
	// Roles is empty unless State is PlanReady.
	Roles []RolePlan `json:"roles,omitempty"`
	// RoleHints are the Pod's role hints: the sorted roles of each container.
	// They decide which threads get Roles, so they are part of what a preview
	// approves.
	RoleHints map[string][]string `json:"roleHints,omitempty"`

	// Assignments are the concrete tasks bound to Roles (AssignTasks);
	// AssignmentConflicts records tasks several roles or plans claimed.
	Assignments         []TaskAssignment     `json:"assignments,omitempty"`
	AssignmentConflicts []AssignmentConflict `json:"assignmentConflicts,omitempty"`
	// PreviewOnlyMatches are role matches that don't affect scheduling,
	// because the adapter inferred them instead of reading explicit hints.
	PreviewOnlyMatches []dmdomain.RoleMatch `json:"previewOnlyMatches,omitempty"`
	// RoleIssues are tasks or containers that adapters recognized but could
	// not give a role: a missing hint or several possible roles.
	RoleIssues []dmdomain.RoleIssue `json:"roleIssues,omitempty"`
	// AssignmentWarnings belong to the latest AssignTasks call; Warnings
	// are fixed at compile time.
	AssignmentWarnings []string `json:"assignmentWarnings,omitempty"`
}

type ClaimProvenance struct {
	PodClaimName    string    `json:"podClaimName"`
	ClaimUID        types.UID `json:"claimUID"`
	ClaimGeneration int64     `json:"claimGeneration"`
	Request         string    `json:"request"`
	Driver          string    `json:"driver"`
	Pool            string    `json:"pool"`
	Device          string    `json:"device"`
	NodeName        string    `json:"nodeName"`
	// NodeEligibility is whether NodeName satisfies the allocation's node
	// selector.
	NodeEligibility string `json:"nodeEligibility"`
	NUMANodes       []int  `json:"numaNodes,omitempty"`
	PCIeRoot        string `json:"pcieRoot,omitempty"`
}

// ExecutionDomain is the envelope a plan acts in.
type ExecutionDomain struct {
	// CPUs is the allocated cpuset. Nil means unknown (only possible when
	// respectAllocatedCPUSet is false); the plan then names no CPUs at all.
	CPUs []int `json:"cpus"`
	// NUMANodes are the NUMA nodes of the allocated devices.
	NUMANodes []int `json:"numaNodes,omitempty"`
	// PCIeRoots are the PCIe roots of the allocated devices.
	PCIeRoots []string `json:"pcieRoots,omitempty"`
	// DeviceLocalCPUs is the subset of CPUs on the devices' NUMA nodes.
	DeviceLocalCPUs []int `json:"deviceLocalCPUs,omitempty"`
}

type RolePlan struct {
	Name           string            `json:"name"`
	RegisteredRole string            `json:"registeredRole"`
	ExecutionClass ExecutionClass    `json:"executionClass"`
	Priority       int               `json:"priority"`
	TimeSliceNs    int64             `json:"timeSliceNs"`
	Bounds         *ControllerBounds `json:"controllerBounds,omitempty"`
	// PreferredCPUs is always a subset of Domain.CPUs.
	PreferredCPUs []int `json:"preferredCPUs,omitempty"`
	// BoostExpiresAt is set for boosting classes; the boost must be removed
	// at that time even if nothing else changes.
	BoostExpiresAt *time.Time `json:"boostExpiresAt,omitempty"`
	// BoostDurationNs is the boost budget the policy grants this role.
	BoostDurationNs int64 `json:"boostDurationNs,omitempty"`
}
