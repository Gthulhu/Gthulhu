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
	return dmdomain.RoleMatch{Identity: dmdomain.TaskIdentity{TGID: 100, TID: tid, Starttime: start}, Role: role, Adapter: "fixture",
		Confidence: dmdomain.ConfidenceExplicit, Reason: "test", Evidence: []dmdomain.Evidence{
			{Source: dmdomain.EvidencePodAnnotation, Key: "role", Value: role},
			{Source: dmdomain.EvidenceThreadRegistration, Key: "tid", Value: "1"},
		}}
}

func report(matches ...dmdomain.RoleMatch) dmdomain.MatchReport {
	return dmdomain.MatchReport{Matches: matches}
}

func TestAssignTasksUsesOnlyExplicitMatches(t *testing.T) {
	inferred := match(101, 1, "checkpoint")
	inferred.Confidence = dmdomain.ConfidenceInferred
	unproven := match(102, 1, "decode") // claims to be explicit, without evidence
	unproven.Evidence = nil
	otherPod := match(900, 1, "decode")
	otherPod.Confidence = dmdomain.ConfidenceInferred

	plan := readyPlan(t)
	in := AssignInput{
		Tasks:  []dmdomain.TaskInfo{task(101, 1, "x", "/c"), task(102, 1, "y", "/c")},
		Report: report(match(101, 1, "decode"), inferred, unproven, otherPod),
	}
	in.Report.Issues = []dmdomain.RoleIssue{{Kind: dmdomain.RoleIssueMissingHint, Container: "worker"}}
	in.Report.Warnings = []string{"adapter failed"}
	for range 2 { // results are replaced, not accumulated
		AssignTasks(plan, in)
		require.Len(t, plan.Assignments, 1)
		assert.Equal(t, "decode", plan.Assignments[0].Role)
		assert.Equal(t, dmdomain.ConfidenceExplicit, plan.Assignments[0].Confidence)
		assert.Len(t, plan.Assignments[0].Evidence, 2)
		assert.Empty(t, plan.AssignmentConflicts, "an inferred match doesn't compete with an explicit one")
		assert.Equal(t, []dmdomain.RoleMatch{inferred, unproven}, plan.PreviewOnlyMatches)
		assert.Equal(t, in.Report.Issues, plan.RoleIssues)
		assert.Equal(t, []string{"adapter failed", "1 role match(es) ignored: task not in this Pod or identity changed"}, plan.AssignmentWarnings)
	}

	plan.State = PlanFallback
	AssignTasks(plan, in)
	assert.Empty(t, plan.PreviewOnlyMatches)
	assert.Empty(t, plan.RoleIssues)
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
		Report: report(
			match(101, 1, "decode"),
			match(102, 1, "nccl-progress"),
			match(103, 1, "checkpoint"),
			match(104, 1, "decode"), match(104, 1, "checkpoint"), // conflict
			match(900, 1, "decode"),       // another Pod's task
			match(101, 2, "decode"),       // stale identity
			match(105, 1, "unknown-role"), // role not in the policy
		),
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
		Report:   report(match(101, 1, "decode")),
		TaskCPUs: map[string][]int{"/ctr-b": {2, 3}},
	})
	require.Len(t, plan.Assignments, 1)
	assert.Equal(t, []int{2, 3}, plan.Assignments[0].PreferredCPUs, "the task can only run in its own cpuset")
	assert.NotEmpty(t, plan.AssignmentWarnings)

	// Re-assigning each cycle replaces the warnings instead of growing them.
	for range 3 {
		AssignTasks(plan, AssignInput{
			Tasks:    []dmdomain.TaskInfo{task(101, 1, "decode", "/ctr-b")},
			Report:   report(match(101, 1, "decode")),
			TaskCPUs: map[string][]int{"/ctr-b": {2, 3}},
		})
	}
	assert.Len(t, plan.AssignmentWarnings, 1)
}

func TestAssignTasksUnknownTaskCPUs(t *testing.T) {
	plan := readyPlan(t)
	AssignTasks(plan, AssignInput{
		Tasks:  []dmdomain.TaskInfo{task(103, 1, "ckpt", "/unknown")},
		Report: report(match(103, 1, "checkpoint")),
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
		Tasks:  []dmdomain.TaskInfo{task(101, 1, "decode", "/ctr-a")},
		Report: report(match(101, 1, "decode")),
	})
	assert.Empty(t, plan.Assignments)
}

func TestResolveCrossPlanConflicts(t *testing.T) {
	a := readyPlan(t)
	a.PolicyName = "b-policy"
	AssignTasks(a, AssignInput{Tasks: []dmdomain.TaskInfo{task(101, 1, "x", "/c"), task(102, 1, "y", "/c")},
		Report: report(match(101, 1, "decode"), match(102, 1, "decode"))})
	b := readyPlan(t)
	b.PolicyName = "a-policy"
	AssignTasks(b, AssignInput{Tasks: []dmdomain.TaskInfo{task(101, 1, "x", "/c")},
		Report: report(match(101, 1, "checkpoint"))})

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
		Report:   report(match(101, 1, "decode")),
		TaskCPUs: map[string][]int{"/ctr-a": {2, 3}}, // one readable container
	})
	require.Len(t, plan.Assignments, 1)
	assert.Empty(t, plan.Assignments[0].PreferredCPUs, "an unknown envelope names no CPUs")
}

func TestCrossPlanConflictsAreNodeScoped(t *testing.T) {
	a := readyPlan(t)
	a.NodeName = "node-a"
	AssignTasks(a, AssignInput{Tasks: []dmdomain.TaskInfo{task(101, 1, "x", "/c")}, Report: report(match(101, 1, "decode"))})
	b := readyPlan(t)
	b.NodeName = "node-b"
	b.PolicyName = "other"
	AssignTasks(b, AssignInput{Tasks: []dmdomain.TaskInfo{task(101, 1, "x", "/c")}, Report: report(match(101, 1, "checkpoint"))})

	ResolveCrossPlanConflicts([]*ExecutionPlan{a, b})
	assert.Len(t, a.Assignments, 1, "same TID on another node is a different task")
	assert.Len(t, b.Assignments, 1)
	assert.Empty(t, a.AssignmentConflicts)
}

func TestAssignTasksConflictPrefersWeakerPriority(t *testing.T) {
	// Default classes: decode=10 (vtime), communication=5 (preemptive), maintenance=0 (off).
	// In qumun, 10 is weaker than 5 and 0 is weaker than both.
	plan := readyPlan(t)
	AssignTasks(plan, AssignInput{
		Tasks: []dmdomain.TaskInfo{
			task(101, 1, "both-boost", "/ctr-a"),
			task(102, 1, "all-three", "/ctr-a"),
		},
		Report: report(
			match(101, 1, "nccl-progress"), match(101, 1, "decode"),
			match(102, 1, "nccl-progress"), match(102, 1, "decode"), match(102, 1, "checkpoint"),
		),
	})

	byTID := map[int]TaskAssignment{}
	for _, a := range plan.Assignments {
		byTID[a.TID] = a
	}
	require.Len(t, byTID, 2)
	assert.Equal(t, "decode", byTID[101].Role, "vtime level 10 must beat preemptive level 5")
	assert.Equal(t, 10, byTID[101].Priority)
	assert.Equal(t, "maintenance", byTID[102].Role, "unboosted 0 must beat both 10 and 5")
	assert.Equal(t, 0, byTID[102].Priority)

	require.Len(t, plan.AssignmentConflicts, 2)
	assert.Equal(t, []string{"decode", "communication"}, plan.AssignmentConflicts[0].Candidates)
	assert.Equal(t, "decode", plan.AssignmentConflicts[0].Winner)
	assert.Equal(t, []string{"maintenance", "decode", "communication"}, plan.AssignmentConflicts[1].Candidates)
	assert.Equal(t, "maintenance", plan.AssignmentConflicts[1].Winner)
}

func TestResolveCrossPlanConflictsPrefersWeakerPriority(t *testing.T) {
	t.Run("10 beats 5 across plans", func(t *testing.T) {
		p10 := readyPlan(t)
		p10.PolicyName = "z-vtime"
		AssignTasks(p10, AssignInput{
			Tasks:  []dmdomain.TaskInfo{task(101, 1, "x", "/c")},
			Report: report(match(101, 1, "decode")), // priority 10
		})
		p5 := readyPlan(t)
		p5.PolicyName = "a-preempt"
		AssignTasks(p5, AssignInput{
			Tasks:  []dmdomain.TaskInfo{task(101, 1, "x", "/c")},
			Report: report(match(101, 1, "nccl-progress")), // priority 5
		})

		ResolveCrossPlanConflicts([]*ExecutionPlan{p5, p10})
		require.Len(t, p10.Assignments, 1)
		assert.Equal(t, 10, p10.Assignments[0].Priority)
		assert.Empty(t, p5.Assignments, "stronger preemptive priority 5 must lose to weaker 10")
		require.Len(t, p10.AssignmentConflicts, 1)
		assert.Equal(t, "llm/z-vtime:decode", p10.AssignmentConflicts[0].Winner)
	})

	t.Run("0 beats both 10 and 5 across plans", func(t *testing.T) {
		p0 := readyPlan(t)
		p0.PolicyName = "z-bg"
		AssignTasks(p0, AssignInput{
			Tasks:  []dmdomain.TaskInfo{task(101, 1, "x", "/c")},
			Report: report(match(101, 1, "checkpoint")), // priority 0
		})
		p10 := readyPlan(t)
		p10.PolicyName = "m-vtime"
		AssignTasks(p10, AssignInput{
			Tasks:  []dmdomain.TaskInfo{task(101, 1, "x", "/c")},
			Report: report(match(101, 1, "decode")), // priority 10
		})
		p5 := readyPlan(t)
		p5.PolicyName = "a-preempt"
		AssignTasks(p5, AssignInput{
			Tasks:  []dmdomain.TaskInfo{task(101, 1, "x", "/c")},
			Report: report(match(101, 1, "nccl-progress")), // priority 5
		})

		ResolveCrossPlanConflicts([]*ExecutionPlan{p5, p10, p0})
		require.Len(t, p0.Assignments, 1)
		assert.Equal(t, 0, p0.Assignments[0].Priority)
		assert.Empty(t, p10.Assignments)
		assert.Empty(t, p5.Assignments)
		require.Len(t, p0.AssignmentConflicts, 1)
		assert.Equal(t, []string{"llm/z-bg:maintenance", "llm/m-vtime:decode", "llm/a-preempt:communication"}, p0.AssignmentConflicts[0].Candidates)
		assert.Equal(t, "llm/z-bg:maintenance", p0.AssignmentConflicts[0].Winner)
	})
}
