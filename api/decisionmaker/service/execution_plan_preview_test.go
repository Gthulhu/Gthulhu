package service

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Gthulhu/api/decisionmaker/domain"
	"github.com/Gthulhu/api/pkg/executionpolicy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const previewPod = "11111111-2222-3333-4444-555555555555"

func previewPolicy() executionpolicy.DRAExecutionPolicy {
	return executionpolicy.DRAExecutionPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "decode", Namespace: "llm", Generation: 2},
		Spec: executionpolicy.DRAExecutionPolicySpec{
			WorkloadSelector: metav1.LabelSelector{MatchLabels: map[string]string{"role": "decode"}},
			ResourceClaims:   []string{"gpu"},
			Topology:         executionpolicy.TopologyPolicy{PreferSameNUMA: true},
			TaskRoles: []executionpolicy.TaskRole{{
				Name: "decode", Selector: executionpolicy.TaskRoleSelector{RegisteredRole: "decode"},
				ExecutionClass: executionpolicy.ClassLatencyCritical,
			}},
		},
	}
}

func previewSetup(t *testing.T) (*Service, executionpolicy.PreviewRequest) {
	t.Helper()
	t.Setenv("NODE_NAME", "node-a")
	cg := t.TempDir()
	sys := t.TempDir()
	t.Setenv("GTHULHU_HOST_CGROUP_ROOT", cg)
	t.Setenv("GTHULHU_HOST_SYSFS_ROOT", sys)
	writeFile(t, filepath.Join(cg, "kubepods/pod/ctr-a/cpuset.cpus.effective"), "2-3\n")
	writeFile(t, filepath.Join(cg, "kubepods/pod/ctr-b/cpuset.cpus.effective"), "4\n")
	writeFile(t, filepath.Join(sys, "devices/system/node/node0/cpulist"), "0-3\n")
	writeFile(t, filepath.Join(sys, "devices/system/node/node1/cpulist"), "4-7\n")

	svc := &Service{taskSource: &fakeTaskSource{tasks: []domain.TaskInfo{
		{TGID: 10, TID: 10, Comm: "decode", PodUID: previewPod, CgroupPath: "/kubepods/pod/ctr-a", CpusetCgroupPath: "/kubepods/pod/ctr-a"},
		{TGID: 10, TID: 11, Comm: "decode", PodUID: previewPod, CgroupPath: "/kubepods/pod/ctr-a", CpusetCgroupPath: "/kubepods/pod/ctr-a"},
		{TGID: 20, TID: 20, Comm: "sidecar", PodUID: previewPod, CgroupPath: "/kubepods/pod/ctr-b", CpusetCgroupPath: "/kubepods/pod/ctr-b"},
		{TGID: 1, TID: 1, Comm: "init", CgroupPath: "/init.scope"},
	}}}
	require.NoError(t, svc.ReplaceClaimBindings(context.Background(), domain.ClaimBindingSnapshot{
		NodeName: "node-a", Synced: true,
		Bindings: []domain.ClaimBinding{{
			ClaimUID: "claim-uid", ClaimGeneration: 1, ClaimNamespace: "llm", ClaimName: "gpu-claim",
			PodUID: previewPod, PodClaimName: "gpu", NodeName: "node-a", NodeEligibility: domain.NodeEligible,
			Request: "gpu", Driver: "gpu.example.com", Pool: "p", Device: "gpu0", NUMANodes: []int{1},
		}},
	}))
	req := executionpolicy.PreviewRequest{
		Policy: previewPolicy(),
		Workloads: []executionpolicy.PreviewWorkload{
			{PodUID: previewPod, Namespace: "llm", Name: "decode-0", Labels: map[string]string{"role": "decode"},
				Annotations: map[string]string{
					domain.RoleHintAnnotationPrefix + "worker":  "decode",
					domain.RoleHintAnnotationPrefix + "sidecar": "checkpoint",
				},
				Containers: []executionpolicy.WorkloadContainer{{Name: "worker", ID: "containerd://a"}, {Name: "sidecar", ID: "containerd://b"}}},
			{PodUID: "99999999-0000-0000-0000-000000000000", Namespace: "llm", Name: "decode-elsewhere", Labels: map[string]string{"role": "decode"}},
		},
	}
	return svc, req
}

func TestPreviewExecutionPlans(t *testing.T) {
	svc, req := previewSetup(t)
	result, err := svc.PreviewExecutionPlans(context.Background(), req)
	require.NoError(t, err)

	assert.Equal(t, "node-a", result.Node)
	assert.True(t, result.BindingsUsable)
	require.Len(t, result.Plans, 1)
	plan := result.Plans[0]
	assert.Equal(t, executionpolicy.PlanReady, plan.State, "reasons: %v", plan.Reasons)
	assert.Equal(t, []int{2, 3, 4}, plan.Domain.CPUs, "union of the Pod's container cpusets")
	assert.Equal(t, []int{4}, plan.Domain.DeviceLocalCPUs, "allocated CPUs on the GPU's NUMA node")
	assert.Equal(t, int64(2), plan.PolicyGeneration)
	require.Len(t, plan.Claims, 1)
	assert.Equal(t, "gpu0", plan.Claims[0].Device)

	require.Len(t, result.Skipped, 1)
	assert.Equal(t, "decode-elsewhere", result.Skipped[0].Name)
}

func TestPreviewExecutionPlansFailsClosedWithoutUsableBindings(t *testing.T) {
	svc, req := previewSetup(t)
	svc.claimBindings.now = func() time.Time { return time.Now().Add(2 * DefaultClaimBindingMaxAge) }

	result, err := svc.PreviewExecutionPlans(context.Background(), req)
	require.NoError(t, err)
	assert.False(t, result.BindingsUsable)
	assert.NotEmpty(t, result.Warnings)
	require.Len(t, result.Plans, 1)
	assert.Equal(t, executionpolicy.PlanFallback, result.Plans[0].State)
}

func TestPreviewExecutionPlansUnknownCPUSetFallsBack(t *testing.T) {
	svc, req := previewSetup(t)
	t.Setenv("GTHULHU_HOST_CGROUP_ROOT", t.TempDir()) // cpusets unreadable

	result, err := svc.PreviewExecutionPlans(context.Background(), req)
	require.NoError(t, err)
	require.Len(t, result.Plans, 1)
	plan := result.Plans[0]
	assert.Equal(t, executionpolicy.PlanFallback, plan.State, "respectAllocatedCPUSet defaults to true")
	assert.Nil(t, plan.Domain.CPUs, "an unreadable cpuset is unknown, never all CPUs")
}

func TestPreviewExecutionPlansRejectsInvalidPolicy(t *testing.T) {
	svc, req := previewSetup(t)
	req.Policy.Spec.TaskRoles = nil
	_, err := svc.PreviewExecutionPlans(context.Background(), req)
	require.Error(t, err)
}

func TestPreviewExecutionPlansSkipsUnselectedWorkload(t *testing.T) {
	svc, req := previewSetup(t)
	req.Workloads[0].Labels = map[string]string{"role": "prefill"}
	result, err := svc.PreviewExecutionPlans(context.Background(), req)
	require.NoError(t, err)
	assert.Empty(t, result.Plans)
	assert.Len(t, result.Skipped, 2)
}

func TestPreviewExecutionPlansAssignsTasks(t *testing.T) {
	svc, req := previewSetup(t)
	registerExplicit(t, svc, CommRule{Comm: "decode", Role: "decode"})

	result, err := svc.PreviewExecutionPlans(context.Background(), req)
	require.NoError(t, err)
	require.Len(t, result.Plans, 1)
	plan := result.Plans[0]
	require.Len(t, plan.Assignments, 2, "both decode threads, not the sidecar")
	for _, a := range plan.Assignments {
		assert.Equal(t, "decode", a.Role)
		assert.Equal(t, []int{2, 3}, a.PreferredCPUs, "device-local CPU 4 is in another container, so the task's own cpuset is used")
		assert.Equal(t, "fixture", a.Adapter)
		assert.Equal(t, domain.ConfidenceExplicit, a.Confidence)
		assert.Len(t, a.Evidence, 2)
	}
	assert.NotContains(t, result.Warnings, "no workload adapters registered; plans have no task assignments")
}

func TestPreviewUsesCgroupV1CpusetHierarchy(t *testing.T) {
	svc, req := previewSetup(t)
	cg := t.TempDir()
	t.Setenv("GTHULHU_HOST_CGROUP_ROOT", cg)
	writeFile(t, filepath.Join(cg, "cpuset/kubepods/pod/cs-a/cpuset.effective_cpus"), "5\n")
	svc.taskSource = &fakeTaskSource{tasks: []domain.TaskInfo{
		{TGID: 10, TID: 10, Comm: "decode", PodUID: previewPod, CgroupPath: "/kubepods/pod/mem-a", CpusetCgroupPath: "/kubepods/pod/cs-a"},
	}}
	result, err := svc.PreviewExecutionPlans(context.Background(), req)
	require.NoError(t, err)
	require.Len(t, result.Plans, 1)
	assert.Equal(t, []int{5}, result.Plans[0].Domain.CPUs, "the cpuset hierarchy's path is used, not another controller's")
}

func TestPreviewUnknownCpusetPathIsUnknown(t *testing.T) {
	svc, req := previewSetup(t)
	svc.taskSource = &fakeTaskSource{tasks: []domain.TaskInfo{
		{TGID: 10, TID: 10, Comm: "decode", PodUID: previewPod, CgroupPath: "/kubepods/pod/ctr-a", CpusetCgroupPath: "/kubepods/pod/ctr-a"},
		{TGID: 30, TID: 30, Comm: "x", PodUID: previewPod, CgroupPath: "/kubepods/pod/ctr-c"}, // no cpuset path
	}}
	result, err := svc.PreviewExecutionPlans(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, executionpolicy.PlanFallback, result.Plans[0].State)
	assert.Nil(t, result.Plans[0].Domain.CPUs)
}

// Inferred matches, issues and adapter failures are visible in the preview, but
// only explicit matches reach the scheduler.
func TestInferredMatchesArePreviewOnly(t *testing.T) {
	svc, req := previewSetup(t)
	req.Workloads = req.Workloads[:1]
	req.Workloads[0].Annotations = map[string]string{domain.RoleHintAnnotationPrefix + "worker": "decode"}
	req.Workloads[0].Containers = []executionpolicy.WorkloadContainer{{Name: "worker", ID: "containerd://a"}}
	requirePreview := false
	req.Policy.Spec.Safety.RequirePreview = &requirePreview
	require.NoError(t, svc.WorkloadAdapters().Register(NewFixtureWorkloadAdapter("inferring", []CommRule{{Comm: "decode", Role: "decode"}})))
	require.NoError(t, svc.WorkloadAdapters().Register(&stubAdapter{name: "broken", err: errors.New("boom")}))

	check := func(plan executionpolicy.ExecutionPlan) {
		t.Helper()
		assert.Empty(t, plan.Assignments)
		require.Len(t, plan.PreviewOnlyMatches, 2)
		for _, m := range plan.PreviewOnlyMatches {
			assert.Equal(t, domain.ConfidenceInferred, m.Confidence)
			assert.Equal(t, domain.EvidenceComm, m.Evidence[0].Source)
		}
		require.Len(t, plan.RoleIssues, 1, "the hint has no registered thread")
		assert.Equal(t, domain.RoleIssueMissingHint, plan.RoleIssues[0].Kind)
		assert.Equal(t, "worker", plan.RoleIssues[0].Container)
		assert.Equal(t, []string{`workload adapter "broken" failed, its matches are ignored: boom`}, plan.AssignmentWarnings)
	}
	result, err := svc.PreviewExecutionPlans(context.Background(), req)
	require.NoError(t, err)
	require.Len(t, result.Plans, 1)
	check(result.Plans[0])

	require.NoError(t, svc.SetExecutionPolicies(context.Background(), executionpolicy.NodePolicySet{NodeName: "node-a",
		Policies: []executionpolicy.PolicyWorkloads{{Policy: req.Policy, Workloads: req.Workloads}}}))
	for range 2 { // repeated cycles don't accumulate state
		intents, err := svc.executionPlanIntents(context.Background())
		require.NoError(t, err)
		assert.Empty(t, intents, "an inferred match never becomes a strategy")
		require.Len(t, svc.ExecutionPlans(), 1)
		check(svc.ExecutionPlans()[0])
	}
}
