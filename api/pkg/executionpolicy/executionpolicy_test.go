package executionpolicy

import (
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	dmdomain "github.com/Gthulhu/api/decisionmaker/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"
)

var testNow = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func ptr[T any](v T) *T { return &v }

// llmDecodePolicy is the example from issue #145.
func llmDecodePolicy() *DRAExecutionPolicy {
	return &DRAExecutionPolicy{
		TypeMeta:   metav1.TypeMeta{APIVersion: APIVersion, Kind: Kind},
		ObjectMeta: metav1.ObjectMeta{Name: "llm-decode", Namespace: "llm", Generation: 3},
		Spec: DRAExecutionPolicySpec{
			WorkloadSelector: metav1.LabelSelector{MatchLabels: map[string]string{"llm-d.ai/role": "decode"}},
			ResourceClaims:   []string{"gpu", "rdma"},
			Topology: TopologyPolicy{
				RespectAllocatedCPUSet: ptr(true),
				PreferSameNUMA:         true,
			},
			TaskRoles: []TaskRole{
				{Name: "decode", Selector: TaskRoleSelector{RegisteredRole: "decode"}, ExecutionClass: ClassLatencyCritical},
				{Name: "communication", Selector: TaskRoleSelector{RegisteredRole: "nccl-progress"}, ExecutionClass: ClassCommunicationProgress},
				{Name: "maintenance", Selector: TaskRoleSelector{RegisteredRole: "checkpoint"}, ExecutionClass: ClassBackground},
			},
			Safety: SafetyPolicy{
				RequirePreview:         ptr(true),
				MaxBoostDuration:       &metav1.Duration{Duration: 30 * time.Second},
				FailClosedOnStaleClaim: ptr(true),
				Fallback:               FallbackDefaultScheduler,
			},
		},
	}
}

func binding(podClaim, device string, numa int) dmdomain.ClaimBinding {
	return dmdomain.ClaimBinding{
		ClaimUID: "uid-" + podClaim, ClaimGeneration: 1, ClaimNamespace: "llm", ClaimName: "claim-" + podClaim,
		PodUID: "pod-1", PodClaimName: podClaim, NodeName: "node-a", NodeEligibility: dmdomain.NodeEligible, Request: podClaim,
		Driver: podClaim + ".example.com", Pool: "pool", Device: device,
		NUMANodes: []int{numa}, PCIeRoot: "pci0000:00",
	}
}

// node with 8 CPUs: 0-3 on NUMA 0, 4-7 on NUMA 1.
func workload(cpus []int) Workload {
	topo := map[int]int{}
	for c := 0; c < 8; c++ {
		topo[c] = c / 4
	}
	return Workload{
		PodUID: "pod-1", Namespace: "llm", NodeName: "node-a",
		Labels:        map[string]string{"llm-d.ai/role": "decode"},
		AllocatedCPUs: cpus, CPUToNUMA: topo,
	}
}

func readyInput() CompileInput {
	return CompileInput{
		Policy:         llmDecodePolicy(),
		Workload:       workload([]int{3, 2, 4, 5, 2}),
		Bindings:       []dmdomain.ClaimBinding{binding("gpu", "gpu0", 1), binding("rdma", "mlx0", 1)},
		BindingsSynced: true,
		Now:            testNow,
	}
}

func TestValidateAcceptsIssueExample(t *testing.T) {
	require.NoError(t, Validate(llmDecodePolicy(), DefaultClasses()))
	require.NoError(t, ValidateClassTable(DefaultClasses()))
}

func TestControllerBoundsArePartOfPreview(t *testing.T) {
	in := readyInput()
	in.Classes = DefaultClasses()
	original, err := Compile(in)
	require.NoError(t, err)
	require.Nil(t, original.Roles[0].Bounds)

	// Bounds equal to the static values stay nil so existing fingerprints do not change.
	fixed := in.Classes[ClassLatencyCritical]
	fixed.MinPriority = ptr(fixed.Priority)
	fixed.MaxPriority = ptr(fixed.Priority)
	fixed.MinTimeSlice = ptr(fixed.TimeSlice)
	fixed.MaxTimeSlice = ptr(fixed.TimeSlice)
	in.Classes[ClassLatencyCritical] = fixed
	fixedPlan, err := Compile(in)
	require.NoError(t, err)
	require.Nil(t, fixedPlan.Roles[0].Bounds)
	require.Equal(t, original.Fingerprint(), fixedPlan.Fingerprint())

	class := in.Classes[ClassLatencyCritical]
	class.MinPriority = ptr(0)
	class.MaxTimeSlice = ptr(4 * time.Millisecond)
	in.Classes[ClassLatencyCritical] = class
	bounded, err := Compile(in)
	require.NoError(t, err)
	require.Equal(t, &ControllerBounds{MinPriority: 0, MaxPriority: 10, MinTimeSlice: 2 * time.Millisecond, MaxTimeSlice: 4 * time.Millisecond}, bounded.Roles[0].Bounds)
	require.NotEqual(t, original.Fingerprint(), bounded.Fingerprint())

	require.True(t, bounded.Roles[0].Bounds.Contains(0, 2*time.Millisecond))
	require.False(t, bounded.Roles[0].Bounds.Contains(11, 2*time.Millisecond))

	raw, err := json.Marshal(bounded)
	require.NoError(t, err)
	var decoded ExecutionPlan
	require.NoError(t, json.Unmarshal(raw, &decoded))
	require.Equal(t, bounded.Fingerprint(), decoded.Fingerprint())
	require.Equal(t, bounded.Roles[0].Bounds, decoded.Roles[0].Bounds)

	*class.MinPriority = 11
	require.Zero(t, bounded.Roles[0].Bounds.MinPriority)
	require.Error(t, ValidateClassTable(in.Classes))

	// Non-boosting classes without modulation bounds remain valid, while any
	// modulation range (priority or time slice) on a Priority 0 class is rejected.
	require.NoError(t, ValidateClassTable(ClassTable{
		ClassBackground: {Priority: 0, TimeSlice: 5 * time.Millisecond},
	}))
	for _, bad := range []ClassParams{
		{Priority: 1, TimeSlice: time.Millisecond, MinPriority: ptr(-1)},
		{Priority: 1, TimeSlice: time.Millisecond, MinPriority: ptr(2)},
		{Priority: 1, TimeSlice: time.Millisecond, MaxPriority: ptr(0)},
		{Priority: 1, TimeSlice: time.Millisecond, MaxPriority: ptr(MaxClassPriority + 1)},
		{Priority: 1, TimeSlice: time.Millisecond, MaxTimeSlice: ptr(MaxClassTimeSlice + 1)},
		{Priority: 1, TimeSlice: time.Millisecond, MinTimeSlice: ptr(time.Duration(0))},
		{Priority: 1, TimeSlice: 2 * time.Millisecond, MinTimeSlice: ptr(3 * time.Millisecond)},
		{Priority: 0, TimeSlice: time.Millisecond, MaxPriority: ptr(1)},
		{Priority: 0, TimeSlice: 5 * time.Millisecond, MinTimeSlice: ptr(2 * time.Millisecond), MaxTimeSlice: ptr(10 * time.Millisecond)},
	} {
		require.Error(t, ValidateClassTable(ClassTable{ClassLatencyCritical: bad}))
	}
}

func TestValidateRejects(t *testing.T) {
	cases := map[string]struct {
		mutate func(p *DRAExecutionPolicy)
		field  string
	}{
		"empty selector": {func(p *DRAExecutionPolicy) { p.Spec.WorkloadSelector = metav1.LabelSelector{} }, "spec.workloadSelector"},
		"bad selector op": {func(p *DRAExecutionPolicy) {
			p.Spec.WorkloadSelector.MatchExpressions = []metav1.LabelSelectorRequirement{{Key: "a", Operator: "Near"}}
		}, "spec.workloadSelector"},
		"no claims":           {func(p *DRAExecutionPolicy) { p.Spec.ResourceClaims = nil }, "spec.resourceClaims"},
		"duplicate claim":     {func(p *DRAExecutionPolicy) { p.Spec.ResourceClaims = []string{"gpu", "gpu"} }, "spec.resourceClaims[1]"},
		"invalid claim name":  {func(p *DRAExecutionPolicy) { p.Spec.ResourceClaims = []string{"GPU_0"} }, "spec.resourceClaims[0]"},
		"no roles":            {func(p *DRAExecutionPolicy) { p.Spec.TaskRoles = nil }, "spec.taskRoles"},
		"duplicate role name": {func(p *DRAExecutionPolicy) { p.Spec.TaskRoles[1].Name = "decode" }, "spec.taskRoles[1].name"},
		"duplicate registered role": {func(p *DRAExecutionPolicy) {
			p.Spec.TaskRoles[1].Selector.RegisteredRole = "decode"
		}, "spec.taskRoles[1].selector.registeredRole"},
		"missing registered role": {func(p *DRAExecutionPolicy) { p.Spec.TaskRoles[0].Selector.RegisteredRole = "" }, "spec.taskRoles[0].selector.registeredRole"},
		"unknown class":           {func(p *DRAExecutionPolicy) { p.Spec.TaskRoles[0].ExecutionClass = "realtime" }, "spec.taskRoles[0].executionClass"},
		"boost too long": {func(p *DRAExecutionPolicy) {
			p.Spec.Safety.MaxBoostDuration = &metav1.Duration{Duration: time.Hour}
		}, "spec.safety.maxBoostDuration"},
		"zero boost": {func(p *DRAExecutionPolicy) {
			p.Spec.Safety.MaxBoostDuration = &metav1.Duration{}
		}, "spec.safety.maxBoostDuration"},
		"unknown fallback": {func(p *DRAExecutionPolicy) { p.Spec.Safety.Fallback = "kill" }, "spec.safety.fallback"},
		"wrong kind":       {func(p *DRAExecutionPolicy) { p.Kind = "SchedulingStrategy" }, "kind"},
		"no name":          {func(p *DRAExecutionPolicy) { p.Name = "" }, "metadata.name"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			p := llmDecodePolicy()
			tc.mutate(p)
			err := Validate(p, DefaultClasses())
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.field+":")
		})
	}
}

func TestValidateOnlyPermittedClasses(t *testing.T) {
	restricted := ClassTable{ClassBackground: DefaultClasses()[ClassBackground]}
	err := Validate(llmDecodePolicy(), restricted)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"latency-critical" is not a permitted execution class`)
}

func TestValidateClassTableBounds(t *testing.T) {
	require.Error(t, ValidateClassTable(nil))
	require.Error(t, ValidateClassTable(ClassTable{"x": {Priority: MaxClassPriority + 1, TimeSlice: time.Millisecond}}))
	require.Error(t, ValidateClassTable(ClassTable{"x": {Priority: 1, TimeSlice: 0}}))
	require.Error(t, ValidateClassTable(ClassTable{"x": {Priority: 1, TimeSlice: time.Second}}))
	require.Error(t, ValidateClassTable(ClassTable{"Not_A_Label": {Priority: 1, TimeSlice: time.Millisecond}}))
	require.NoError(t, ValidateClassTable(ClassTable{"gpu-feeder": {Priority: 3, TimeSlice: time.Millisecond}}))
}

func TestCompileReadyPlan(t *testing.T) {
	plan, err := Compile(readyInput())
	require.NoError(t, err)

	assert.Equal(t, PlanReady, plan.State)
	assert.Empty(t, plan.Reasons)
	assert.Equal(t, int64(3), plan.PolicyGeneration)
	assert.True(t, plan.RequirePreview)
	assert.Equal(t, FallbackDefaultScheduler, plan.Fallback)

	assert.Equal(t, []int{2, 3, 4, 5}, plan.Domain.CPUs, "cpuset is deduplicated and sorted")
	assert.Equal(t, []int{1}, plan.Domain.NUMANodes)
	assert.Equal(t, []int{4, 5}, plan.Domain.DeviceLocalCPUs, "only allocated CPUs on the devices' NUMA node")
	require.Len(t, plan.Claims, 2)
	assert.Equal(t, "uid-gpu", string(plan.Claims[0].ClaimUID))

	roles := map[string]RolePlan{}
	for _, r := range plan.Roles {
		roles[r.Name] = r
	}
	require.Len(t, roles, 3)

	decode := roles["decode"]
	assert.Equal(t, "decode", decode.RegisteredRole)
	assert.Equal(t, 10, decode.Priority)
	assert.Equal(t, (2 * time.Millisecond).Nanoseconds(), decode.TimeSliceNs)
	assert.Equal(t, []int{4, 5}, decode.PreferredCPUs)
	require.NotNil(t, decode.BoostExpiresAt)
	assert.Equal(t, testNow.Add(30*time.Second), *decode.BoostExpiresAt)

	assert.Equal(t, []int{4, 5}, roles["communication"].PreferredCPUs)

	bg := roles["maintenance"]
	assert.Equal(t, 0, bg.Priority)
	assert.Nil(t, bg.BoostExpiresAt, "non-boosting classes have no TTL")
	assert.Equal(t, []int{2, 3, 4, 5}, bg.PreferredCPUs)
}

// Invariant I1: whatever the inputs, no CPU outside the allocated cpuset.
func TestCompileNeverLeavesCPUSet(t *testing.T) {
	in := readyInput()
	in.Workload.AllocatedCPUs = []int{0, 1} // NUMA 0 only; devices are on NUMA 1
	plan, err := Compile(in)
	require.NoError(t, err)
	require.Equal(t, PlanReady, plan.State)
	assert.Empty(t, plan.Domain.DeviceLocalCPUs)
	assert.Contains(t, plan.Warnings, "preferSameNUMA: no allocated CPU is on the devices' NUMA node(s)")
	for _, r := range plan.Roles {
		for _, c := range r.PreferredCPUs {
			assert.Contains(t, []int{0, 1}, c, "role %s", r.Name)
		}
	}
}

func TestCompileUnknownCPUSet(t *testing.T) {
	in := readyInput()
	in.Workload.AllocatedCPUs = nil
	plan, err := Compile(in)
	require.NoError(t, err)
	assert.Equal(t, PlanFallback, plan.State)
	assert.Contains(t, plan.Reasons[0], "cpuset is unknown")
	assert.Empty(t, plan.Roles)

	in.Policy.Spec.Topology.RespectAllocatedCPUSet = ptr(false)
	plan, err = Compile(in)
	require.NoError(t, err)
	assert.Equal(t, PlanReady, plan.State)
	for _, r := range plan.Roles {
		assert.Empty(t, r.PreferredCPUs, "an unknown cpuset must not be replaced by guessed CPUs")
	}
}

func TestCompileEmptyCPUSetFallsBack(t *testing.T) {
	in := readyInput()
	in.Workload.AllocatedCPUs = []int{}
	plan, err := Compile(in)
	require.NoError(t, err)
	assert.Equal(t, PlanFallback, plan.State)
}

func TestCompileFailsClosedOnStaleClaims(t *testing.T) {
	t.Run("observer not synced", func(t *testing.T) {
		in := readyInput()
		in.BindingsSynced = false
		plan, err := Compile(in)
		require.NoError(t, err)
		assert.Equal(t, PlanFallback, plan.State)
		assert.Contains(t, plan.Reasons, "claim observer has not synced")
	})
	t.Run("missing claim", func(t *testing.T) {
		in := readyInput()
		in.Bindings = in.Bindings[:1]
		plan, err := Compile(in)
		require.NoError(t, err)
		assert.Equal(t, PlanFallback, plan.State)
		assert.Contains(t, plan.Reasons, `claim "rdma" has no observed allocation for this Pod`)
		assert.Empty(t, plan.Roles)
	})
	t.Run("bindings of another pod are ignored", func(t *testing.T) {
		in := readyInput()
		for i := range in.Bindings {
			in.Bindings[i].PodUID = "other-pod"
		}
		plan, err := Compile(in)
		require.NoError(t, err)
		assert.Equal(t, PlanFallback, plan.State)
	})
	t.Run("fail open only warns", func(t *testing.T) {
		in := readyInput()
		in.Bindings = in.Bindings[:1]
		in.Policy.Spec.Safety.FailClosedOnStaleClaim = ptr(false)
		plan, err := Compile(in)
		require.NoError(t, err)
		assert.Equal(t, PlanReady, plan.State)
		assert.Contains(t, plan.Warnings, `claim "rdma" has no observed allocation for this Pod`)
	})
	t.Run("allocation on another node always falls back", func(t *testing.T) {
		in := readyInput()
		in.Bindings[0].NodeName = "node-b"
		in.Policy.Spec.Safety.FailClosedOnStaleClaim = ptr(false)
		plan, err := Compile(in)
		require.NoError(t, err)
		assert.Equal(t, PlanFallback, plan.State)
	})
}

func TestCompileRejectsInvalidInput(t *testing.T) {
	in := readyInput()
	in.Workload.Labels = map[string]string{"llm-d.ai/role": "prefill"}
	_, err := Compile(in)
	assert.True(t, errors.Is(err, ErrWorkloadNotSelected))

	in = readyInput()
	in.Workload.Namespace = "other"
	_, err = Compile(in)
	assert.True(t, errors.Is(err, ErrWorkloadNotSelected))

	in = readyInput()
	in.Policy.Spec.TaskRoles[0].ExecutionClass = "realtime"
	_, err = Compile(in)
	require.Error(t, err)

	in = readyInput()
	in.Workload.AllocatedCPUs = []int{-1}
	_, err = Compile(in)
	require.Error(t, err)

	in = readyInput()
	in.Classes = ClassTable{ClassLatencyCritical: {Priority: 99, TimeSlice: time.Millisecond}}
	_, err = Compile(in)
	require.Error(t, err)
}

func TestCompileDefaults(t *testing.T) {
	in := readyInput()
	in.Policy.Spec.Topology.RespectAllocatedCPUSet = nil
	in.Policy.Spec.Safety = SafetyPolicy{}
	in.Workload.AllocatedCPUs = nil
	plan, err := Compile(in)
	require.NoError(t, err)
	assert.Equal(t, PlanFallback, plan.State, "respectAllocatedCPUSet defaults to true")
	assert.True(t, plan.RequirePreview, "requirePreview defaults to true")
	assert.Equal(t, FallbackDefaultScheduler, plan.Fallback)

	in = readyInput()
	in.Policy.Spec.Safety = SafetyPolicy{}
	in.Bindings = in.Bindings[:1]
	plan, err = Compile(in)
	require.NoError(t, err)
	assert.Equal(t, PlanFallback, plan.State, "failClosedOnStaleClaim defaults to true")

	in = readyInput()
	in.Policy.Spec.Safety = SafetyPolicy{}
	plan, err = Compile(in)
	require.NoError(t, err)
	require.NotNil(t, plan.Roles[0].BoostExpiresAt)
	assert.Equal(t, testNow.Add(DefaultMaxBoostDuration), *plan.Roles[0].BoostExpiresAt)
}

func TestCompilePCIeRootIsProvenanceOnly(t *testing.T) {
	in := readyInput()
	in.Policy.Spec.Topology.PreferSamePCIeRoot = true
	plan, err := Compile(in)
	require.NoError(t, err)
	assert.Equal(t, []string{"pci0000:00"}, plan.Domain.PCIeRoots)
	assert.NotEmpty(t, plan.Warnings)
}

func TestCheckFresh(t *testing.T) {
	in := readyInput()
	plan, err := Compile(in)
	require.NoError(t, err)

	require.NoError(t, plan.CheckFresh(in.Bindings, true, testNow))

	assert.ErrorIs(t, plan.CheckFresh(in.Bindings, false, testNow), ErrStalePlan)

	regenerated := append([]dmdomain.ClaimBinding(nil), in.Bindings...)
	regenerated[0].ClaimGeneration = 2
	assert.ErrorIs(t, plan.CheckFresh(regenerated, true, testNow), ErrStalePlan, "claim generation changed")

	reallocated := append([]dmdomain.ClaimBinding(nil), in.Bindings...)
	reallocated[1].Device = "mlx1"
	assert.ErrorIs(t, plan.CheckFresh(reallocated, true, testNow), ErrStalePlan, "device changed")

	assert.ErrorIs(t, plan.CheckFresh(in.Bindings[:1], true, testNow), ErrStalePlan, "claim released")

	extra := append(append([]dmdomain.ClaimBinding(nil), in.Bindings...), binding("gpu", "gpu1", 1))
	assert.ErrorIs(t, plan.CheckFresh(extra, true, testNow), ErrStalePlan, "claim gained a device")

	unrelated := append(append([]dmdomain.ClaimBinding(nil), in.Bindings...), binding("scratch", "nvme0", 0))
	require.NoError(t, plan.CheckFresh(unrelated, true, testNow), "unreferenced claims do not matter")

	assert.ErrorIs(t, plan.CheckFresh(in.Bindings, true, testNow.Add(30*time.Second)), ErrBoostExpired)
}

func TestSupersedes(t *testing.T) {
	in := readyInput()
	old, err := Compile(in)
	require.NoError(t, err)

	in.Now = testNow.Add(time.Minute)
	newer, err := Compile(in)
	require.NoError(t, err)
	assert.True(t, newer.Supersedes(old))
	assert.True(t, newer.Supersedes(nil))

	in = readyInput()
	in.Policy.Generation = 2
	in.Now = testNow.Add(time.Hour)
	rolledBack, err := Compile(in)
	require.NoError(t, err)
	assert.False(t, rolledBack.Supersedes(old), "an older policy generation never replaces a newer one")
	assert.True(t, old.Supersedes(rolledBack))

	other := *newer
	other.PodUID = "pod-2"
	assert.False(t, other.Supersedes(old))
}

// The shipped sample manifest must decode into the Go type and validate.
func TestSampleManifestValidates(t *testing.T) {
	raw, err := os.ReadFile("../../deployment/examples/draexecutionpolicy-sample.yaml")
	require.NoError(t, err)
	var policy DRAExecutionPolicy
	require.NoError(t, yaml.UnmarshalStrict(raw, &policy))
	require.NoError(t, Validate(&policy, DefaultClasses()))
	assert.Equal(t, 30*time.Second, policy.Spec.Safety.MaxBoostDuration.Duration)
	assert.Equal(t, ClassLatencyCritical, policy.Spec.TaskRoles[0].ExecutionClass)
}

func TestCompileRequiresNamespaces(t *testing.T) {
	in := readyInput()
	in.Workload.Namespace = ""
	_, err := Compile(in)
	require.Error(t, err, "a workload without namespace must not bypass the namespaced policy")

	in = readyInput()
	in.Policy.Namespace = ""
	_, err = Compile(in)
	require.Error(t, err)
}

func TestCompileIgnoresBindingsFromOtherNamespaces(t *testing.T) {
	in := readyInput()
	for i := range in.Bindings {
		in.Bindings[i].ClaimNamespace = "other"
	}
	plan, err := Compile(in)
	require.NoError(t, err)
	assert.Equal(t, PlanFallback, plan.State)
}

func TestCheckFreshDetectsNewlyAllocatedClaim(t *testing.T) {
	in := readyInput()
	in.Bindings = in.Bindings[:1] // rdma not allocated yet
	in.Policy.Spec.Safety.FailClosedOnStaleClaim = ptr(false)
	plan, err := Compile(in)
	require.NoError(t, err)
	require.Equal(t, PlanReady, plan.State)
	assert.Equal(t, []string{"gpu", "rdma"}, plan.ReferencedClaims)
	require.NoError(t, plan.CheckFresh(in.Bindings, true, testNow))

	now := []dmdomain.ClaimBinding{binding("gpu", "gpu0", 1), binding("rdma", "mlx0", 1)}
	assert.ErrorIs(t, plan.CheckFresh(now, true, testNow), ErrStalePlan)
}

func TestCheckFreshDetectsNodeAndTopologyChanges(t *testing.T) {
	in := readyInput()
	plan, err := Compile(in)
	require.NoError(t, err)

	clone := func() []dmdomain.ClaimBinding {
		out := make([]dmdomain.ClaimBinding, len(in.Bindings))
		for i, b := range in.Bindings {
			b.NUMANodes = append([]int(nil), b.NUMANodes...)
			out[i] = b
		}
		return out
	}

	moved := clone()
	moved[0].NodeName = "node-b"
	assert.ErrorIs(t, plan.CheckFresh(moved, true, testNow), ErrStalePlan, "node changed")

	numa := clone()
	numa[0].NUMANodes = []int{0}
	assert.ErrorIs(t, plan.CheckFresh(numa, true, testNow), ErrStalePlan, "NUMA changed")

	root := clone()
	root[1].PCIeRoot = "pci0000:80"
	assert.ErrorIs(t, plan.CheckFresh(root, true, testNow), ErrStalePlan, "PCIe root changed")

	reordered := clone()
	reordered[0].NUMANodes = []int{1, 1}
	require.NoError(t, plan.CheckFresh(reordered, true, testNow), "NUMA lists are compared normalized")

	otherNS := append(clone(), binding("rdma", "mlx9", 0))
	otherNS[2].ClaimNamespace = "other"
	require.NoError(t, plan.CheckFresh(otherNS, true, testNow), "bindings from other namespaces are ignored")
}

func TestCompileRequiresWorkloadIdentity(t *testing.T) {
	for name, mutate := range map[string]func(*Workload){
		"pod UID": func(w *Workload) { w.PodUID = "" },
		"node":    func(w *Workload) { w.NodeName = "" },
	} {
		t.Run(name, func(t *testing.T) {
			in := readyInput()
			// Even with the stale-claim opt-out, identity is required.
			in.Policy.Spec.Safety.FailClosedOnStaleClaim = ptr(false)
			mutate(&in.Workload)
			_, err := Compile(in)
			require.Error(t, err)
		})
	}
}

func TestCompileFallsBackOnIneligibleAllocationNode(t *testing.T) {
	for _, eligibility := range []string{dmdomain.NodeIneligible, dmdomain.NodeEligibilityUnknown, ""} {
		t.Run(eligibility, func(t *testing.T) {
			in := readyInput()
			in.Policy.Spec.Safety.FailClosedOnStaleClaim = ptr(false)
			in.Bindings[1].NodeEligibility = eligibility
			plan, err := Compile(in)
			require.NoError(t, err)
			assert.Equal(t, PlanFallback, plan.State)
			assert.Empty(t, plan.Roles)
		})
	}
}

func TestCheckFreshDetectsEligibilityChange(t *testing.T) {
	in := readyInput()
	plan, err := Compile(in)
	require.NoError(t, err)
	changed := append([]dmdomain.ClaimBinding(nil), in.Bindings...)
	changed[0].NodeEligibility = dmdomain.NodeIneligible
	assert.ErrorIs(t, plan.CheckFresh(changed, true, testNow), ErrStalePlan)
}

func TestFingerprintStableAcrossJSONAndCompileTime(t *testing.T) {
	first, err := Compile(readyInput())
	require.NoError(t, err)
	later := readyInput()
	later.Now = testNow.Add(time.Hour)
	second, err := Compile(later)
	require.NoError(t, err)
	assert.Equal(t, first.Fingerprint(), second.Fingerprint(), "compile time and boost expiry are not part of the fingerprint")

	data, err := json.Marshal(first)
	require.NoError(t, err)
	var decoded ExecutionPlan
	require.NoError(t, json.Unmarshal(data, &decoded))
	assert.Equal(t, first.Fingerprint(), decoded.Fingerprint(), "the Manager computes fingerprints from the JSON it receives")

	changed := readyInput()
	changed.Bindings[0].Device = "gpu9"
	third, err := Compile(changed)
	require.NoError(t, err)
	assert.NotEqual(t, first.Fingerprint(), third.Fingerprint())
}

func TestFingerprintIncludesBoostDuration(t *testing.T) {
	long, err := Compile(readyInput())
	require.NoError(t, err)
	in := readyInput()
	in.Policy.Spec.Safety.MaxBoostDuration = &metav1.Duration{Duration: time.Second}
	short, err := Compile(in)
	require.NoError(t, err)
	assert.NotEqual(t, long.Fingerprint(), short.Fingerprint(), "approving a 1s boost must not approve a 30s one")
}
