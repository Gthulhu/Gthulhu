package executionpolicy

import (
	"testing"

	dmdomain "github.com/Gthulhu/api/decisionmaker/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func readyPlan(t *testing.T) *ExecutionPlan {
	t.Helper()
	plan, err := Compile(readyInput())
	require.NoError(t, err)
	require.Equal(t, PlanReady, plan.State)
	return plan
}

func task(tid int, start uint64, comm, cgroup string) dmdomain.TaskInfo {
	return dmdomain.TaskInfo{TGID: 100, TID: tid, StartTime: start, Comm: comm, CgroupPath: cgroup, CpusetCgroupPath: cgroup, PodUID: "pod-1"}
}

func match(tid int, start uint64, role string) dmdomain.RoleMatch {
	return dmdomain.RoleMatch{Identity: dmdomain.TaskIdentity{TGID: 100, TID: tid, Starttime: start}, Role: role, Adapter: "fixture", Reason: "comm == x"}
}

func TestAssignTasks(t *testing.T) {
	plan := readyPlan(t) // CPUs 2-5, device-local 4-5; roles decode(10), communication(5), maintenance(0)
	tasks := []dmdomain.TaskInfo{
		task(101, 1, "decode", "/ctr-a"),
		task(102, 1, "nccl", "/ctr-a"),
		task(103, 1, "ckpt", "/ctr-b"),
		task(104, 1, "both", "/ctr-a"),
		{TGID: 900, TID: 900, StartTime: 1, Comm: "decode", PodUID: "other-pod"},
	}
	AssignTasks(plan, AssignInput{
		Tasks: tasks,
		Matches: []dmdomain.RoleMatch{
			match(101, 1, "decode"),
			match(102, 1, "nccl-progress"),
			match(103, 1, "checkpoint"),
			match(104, 1, "decode"), match(104, 1, "checkpoint"), // conflict
			match(900, 1, "decode"),       // another Pod's task
			match(101, 2, "decode"),       // stale identity
			match(105, 1, "unknown-role"), // role not in the policy
		},
		TaskCPUs: map[string][]int{"/ctr-a": {2, 3, 4, 5}, "/ctr-b": {2, 3}},
	})

	byTID := map[int]TaskAssignment{}
	for _, a := range plan.Assignments {
		byTID[a.TID] = a
	}
	require.Len(t, byTID, 4)
	assert.NotContains(t, byTID, 900, "never assign tasks outside the plan's Pod")

	decode := byTID[101]
	assert.Equal(t, "decode", decode.Role)
	assert.Equal(t, 10, decode.Priority)
	assert.Equal(t, []int{4, 5}, decode.PreferredCPUs)
	assert.NotNil(t, decode.BoostExpiresAt)
	assert.Equal(t, "fixture", decode.Adapter)

	ckpt := byTID[103]
	assert.Equal(t, "maintenance", ckpt.Role)
	assert.Equal(t, []int{2, 3}, ckpt.PreferredCPUs, "narrowed to the task's own container cpuset")

	assert.Equal(t, "maintenance", byTID[104].Role, "least-boosting role wins a conflict")
	require.Len(t, plan.AssignmentConflicts, 1)
	assert.Equal(t, AssignmentConflict{TID: 104, StartTime: 1, Candidates: []string{"maintenance", "decode"},
		Winner: "maintenance", Rule: ConflictRule}, plan.AssignmentConflicts[0])
	assert.Contains(t, plan.AssignmentWarnings, "2 role match(es) ignored: task not in this Pod or identity changed")
}

func TestAssignTasksNonOverlappingCPUs(t *testing.T) {
	plan := readyPlan(t)
	AssignTasks(plan, AssignInput{
		Tasks:    []dmdomain.TaskInfo{task(101, 1, "decode", "/ctr-b")},
		Matches:  []dmdomain.RoleMatch{match(101, 1, "decode")},
		TaskCPUs: map[string][]int{"/ctr-b": {2, 3}},
	})
	require.Len(t, plan.Assignments, 1)
	assert.Equal(t, []int{2, 3}, plan.Assignments[0].PreferredCPUs, "the task can only run in its own cpuset")
	assert.NotEmpty(t, plan.AssignmentWarnings)

	// Re-assigning each cycle replaces the warnings instead of growing them.
	for range 3 {
		AssignTasks(plan, AssignInput{
			Tasks:    []dmdomain.TaskInfo{task(101, 1, "decode", "/ctr-b")},
			Matches:  []dmdomain.RoleMatch{match(101, 1, "decode")},
			TaskCPUs: map[string][]int{"/ctr-b": {2, 3}},
		})
	}
	assert.Len(t, plan.AssignmentWarnings, 1)
}

func TestAssignTasksUnknownTaskCPUs(t *testing.T) {
	plan := readyPlan(t)
	AssignTasks(plan, AssignInput{
		Tasks:   []dmdomain.TaskInfo{task(103, 1, "ckpt", "/unknown")},
		Matches: []dmdomain.RoleMatch{match(103, 1, "checkpoint")},
	})
	require.Len(t, plan.Assignments, 1)
	assert.Equal(t, []int{2, 3, 4, 5}, plan.Assignments[0].PreferredCPUs, "role preference, already inside the envelope")
}

func TestAssignTasksSkipsFallbackPlans(t *testing.T) {
	in := readyInput()
	in.BindingsSynced = false
	plan, err := Compile(in)
	require.NoError(t, err)
	AssignTasks(plan, AssignInput{
		Tasks:   []dmdomain.TaskInfo{task(101, 1, "decode", "/ctr-a")},
		Matches: []dmdomain.RoleMatch{match(101, 1, "decode")},
	})
	assert.Empty(t, plan.Assignments)
}

func TestResolveCrossPlanConflicts(t *testing.T) {
	a := readyPlan(t)
	a.PolicyName = "b-policy"
	AssignTasks(a, AssignInput{Tasks: []dmdomain.TaskInfo{task(101, 1, "x", "/c"), task(102, 1, "y", "/c")},
		Matches: []dmdomain.RoleMatch{match(101, 1, "decode"), match(102, 1, "decode")}})
	b := readyPlan(t)
	b.PolicyName = "a-policy"
	AssignTasks(b, AssignInput{Tasks: []dmdomain.TaskInfo{task(101, 1, "x", "/c")},
		Matches: []dmdomain.RoleMatch{match(101, 1, "checkpoint")}})

	ResolveCrossPlanConflicts([]*ExecutionPlan{a, b})

	require.Len(t, a.Assignments, 1)
	assert.Equal(t, 102, a.Assignments[0].TID, "the boosting assignment of the contested task is dropped")
	require.Len(t, b.Assignments, 1)
	assert.Equal(t, "maintenance", b.Assignments[0].Role)
	require.Len(t, a.AssignmentConflicts, 1)
	require.Len(t, b.AssignmentConflicts, 1)
	assert.Equal(t, "llm/a-policy:maintenance", a.AssignmentConflicts[0].Winner)
}

func TestAssignTasksKeepsUnknownEnvelopeEmpty(t *testing.T) {
	in := readyInput()
	in.Workload.AllocatedCPUs = nil
	in.Policy.Spec.Topology.RespectAllocatedCPUSet = ptr(false)
	plan, err := Compile(in)
	require.NoError(t, err)
	require.Equal(t, PlanReady, plan.State)
	AssignTasks(plan, AssignInput{
		Tasks:    []dmdomain.TaskInfo{task(101, 1, "decode", "/ctr-a")},
		Matches:  []dmdomain.RoleMatch{match(101, 1, "decode")},
		TaskCPUs: map[string][]int{"/ctr-a": {2, 3}}, // one readable container
	})
	require.Len(t, plan.Assignments, 1)
	assert.Empty(t, plan.Assignments[0].PreferredCPUs, "an unknown envelope names no CPUs")
}

func TestCrossPlanConflictsAreNodeScoped(t *testing.T) {
	a := readyPlan(t)
	a.NodeName = "node-a"
	AssignTasks(a, AssignInput{Tasks: []dmdomain.TaskInfo{task(101, 1, "x", "/c")}, Matches: []dmdomain.RoleMatch{match(101, 1, "decode")}})
	b := readyPlan(t)
	b.NodeName = "node-b"
	b.PolicyName = "other"
	AssignTasks(b, AssignInput{Tasks: []dmdomain.TaskInfo{task(101, 1, "x", "/c")}, Matches: []dmdomain.RoleMatch{match(101, 1, "checkpoint")}})

	ResolveCrossPlanConflicts([]*ExecutionPlan{a, b})
	assert.Len(t, a.Assignments, 1, "same TID on another node is a different task")
	assert.Len(t, b.Assignments, 1)
	assert.Empty(t, a.AssignmentConflicts)
}
