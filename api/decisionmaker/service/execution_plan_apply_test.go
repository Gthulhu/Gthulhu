package service

import (
	"context"
	"maps"
	"testing"
	"time"

	"github.com/Gthulhu/api/decisionmaker/domain"
	"github.com/Gthulhu/api/pkg/executionpolicy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
)

func applySetup(t *testing.T, requirePreview bool) (*Service, executionpolicy.PreviewRequest) {
	t.Helper()
	svc, req := previewSetup(t)
	registerExplicit(t, svc, CommRule{Comm: "decode", Role: "decode"})
	req.Policy.Spec.Safety.RequirePreview = &requirePreview
	req.Workloads = req.Workloads[:1]
	require.NoError(t, svc.SetExecutionPolicies(context.Background(), executionpolicy.NodePolicySet{
		NodeName: "node-a",
		Policies: []executionpolicy.PolicyWorkloads{{Policy: req.Policy, Workloads: req.Workloads}},
	}))
	return svc, req
}

func tasksOf(t *testing.T, svc *Service) []domain.TaskInfo {
	t.Helper()
	tasks, err := svc.taskSource.Snapshot(context.Background())
	require.NoError(t, err)
	return tasks
}

func TestExecutionPlanIntentsWaitForPreview(t *testing.T) {
	svc, req := applySetup(t, true)
	now := time.Now()

	assert.Empty(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), now), "requirePreview: nothing before preview")

	_, err := svc.PreviewExecutionPlans(context.Background(), req)
	require.NoError(t, err)
	intents := svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), now)
	require.Len(t, intents, 2, "both decode threads, not the sidecar")
	for _, in := range intents {
		assert.Equal(t, 10, in.Priority)
		assert.Equal(t, uint64(2*time.Millisecond), in.ExecutionTime)
		require.NotNil(t, in.ExecutionPlanMatch)
		assert.Equal(t, "decode", in.ExecutionPlanMatch.Role)
		assert.Equal(t, []string{"claim-uid@1:gpu.example.com/p/gpu0"}, in.ExecutionPlanMatch.Claims)
		assert.Equal(t, previewPod, in.ExecutionPlanMatch.PodUID)
	}
	assert.Equal(t, []int{10, 11}, []int{intents[0].PID, intents[1].PID})
}

func TestExecutionPlanIntentsWithoutPreviewRequirement(t *testing.T) {
	svc, _ := applySetup(t, false)
	assert.Len(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now()), 2)
	require.Len(t, svc.ExecutionPlans(), 1)
}

func TestExecutionPlanBoostExpiresWithoutRenewal(t *testing.T) {
	svc, _ := applySetup(t, false)
	start := time.Now()
	require.Len(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), start), 2)
	compiledAt := svc.ExecutionPlans()[0].CompiledAt

	later := start.Add(executionpolicy.DefaultMaxBoostDuration + time.Second)
	assert.Empty(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), later), "expired boost is removed")
	assert.Equal(t, compiledAt, svc.ExecutionPlans()[0].CompiledAt, "expiry must not trigger a recompile that renews the boost")
}

func TestExecutionPlanRecompilesOnReallocationAndNeedsNewPreview(t *testing.T) {
	svc, req := applySetup(t, true)
	_, err := svc.PreviewExecutionPlans(context.Background(), req)
	require.NoError(t, err)
	require.Len(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now()), 2)

	state := svc.ClaimBindings()
	state.Snapshot.Bindings[0].Device = "gpu1"
	require.NoError(t, svc.ReplaceClaimBindings(context.Background(), state.Snapshot))
	assert.Empty(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now()),
		"a reallocated claim yields a new plan, which must be previewed again")
	assert.Equal(t, "gpu1", svc.ExecutionPlans()[0].Claims[0].Device)
}

// A preview approves the role hints it saw. The plan itself isn't recompiled
// when a hint changes, so this must not depend on a recompile.
func TestExecutionPlanChangedRoleHintsNeedNewPreview(t *testing.T) {
	hint := domain.RoleHintAnnotationPrefix
	for name, tt := range map[string]struct {
		change  func(annotations map[string]string)
		applied bool
	}{
		"another container gets the role": {func(a map[string]string) { a[hint+"sidecar"] = "decode" }, false},
		"new hint":                        {func(a map[string]string) { a[hint+"init"] = "decode" }, false},
		"hint removed":                    {func(a map[string]string) { delete(a, hint+"sidecar") }, false},
		"spaces only":                     {func(a map[string]string) { a[hint+"worker"] = " decode ," }, true},
		"other annotation":                {func(a map[string]string) { a[domain.HintAnnotationDomain+"/note"] = "x" }, true},
	} {
		t.Run(name, func(t *testing.T) {
			svc, req := applySetup(t, true)
			apply := func() []*domain.SchedulingIntents {
				return svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now())
			}
			preview, err := svc.PreviewExecutionPlans(context.Background(), req)
			require.NoError(t, err)
			assert.Equal(t, map[string][]string{"worker": {"decode"}, "sidecar": {"checkpoint"}}, preview.Plans[0].RoleHints)
			require.Len(t, apply(), 2)

			req.Workloads[0].Annotations = maps.Clone(req.Workloads[0].Annotations)
			tt.change(req.Workloads[0].Annotations)
			require.NoError(t, svc.SetExecutionPolicies(context.Background(), executionpolicy.NodePolicySet{
				NodeName: "node-a", Policies: []executionpolicy.PolicyWorkloads{{Policy: req.Policy, Workloads: req.Workloads}},
			}))
			if tt.applied {
				assert.Len(t, apply(), 2)
				return
			}
			assert.Empty(t, apply())
			removals := svc.RecentStrategyRemovals(time.Now())
			require.Len(t, removals, 2)
			for _, r := range removals {
				assert.Equal(t, domain.RemovalAwaitingPreview, r.Reason)
				assert.Equal(t, "the Pod's role hints changed since the plan was previewed", r.Detail)
			}
			assert.Empty(t, apply(), "still waiting in the next cycle")

			_, err = svc.PreviewExecutionPlans(context.Background(), req)
			require.NoError(t, err)
			assert.NotEmpty(t, apply(), "applied after a new preview")
		})
	}
}

// Workers restart: a new thread ID must not need a new preview.
func TestExecutionPlanRestartedThreadsKeepApproval(t *testing.T) {
	svc, req := applySetup(t, true)
	_, err := svc.PreviewExecutionPlans(context.Background(), req)
	require.NoError(t, err)
	tasks := svc.taskSource.(*fakeTaskSource).tasks
	tasks[1].TID, tasks[1].StartTime = 12, 500
	intents := svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now())
	require.Len(t, intents, 2)
	assert.Equal(t, 12, intents[1].PID)
}

func TestExecutionPlanStaleBindingsFallBack(t *testing.T) {
	svc, _ := applySetup(t, false)
	require.Len(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now()), 2)
	svc.claimBindings.now = func() time.Time { return time.Now().Add(2 * DefaultClaimBindingMaxAge) }
	assert.Empty(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now()), "fail closed on stale bindings")
	assert.Equal(t, executionpolicy.PlanFallback, svc.ExecutionPlans()[0].State)
}

func TestExecutionPlanNeverRollsBackGeneration(t *testing.T) {
	svc, req := applySetup(t, false)
	svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now())
	older := req.Policy
	older.Generation = 1
	require.NoError(t, svc.SetExecutionPolicies(context.Background(), executionpolicy.NodePolicySet{
		NodeName: "node-a", Policies: []executionpolicy.PolicyWorkloads{{Policy: older, Workloads: req.Workloads}},
	}))
	svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now())
	assert.Equal(t, int64(2), svc.ExecutionPlans()[0].PolicyGeneration)
}

func TestExecutionPoliciesReplaceAndReject(t *testing.T) {
	svc, req := applySetup(t, false)
	svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now())
	require.Len(t, svc.ExecutionPlans(), 1)

	require.Error(t, svc.SetExecutionPolicies(context.Background(), executionpolicy.NodePolicySet{NodeName: "node-b"}))
	invalid := req.Policy
	invalid.Spec.TaskRoles = nil
	require.Error(t, svc.SetExecutionPolicies(context.Background(), executionpolicy.NodePolicySet{
		NodeName: "node-a", Policies: []executionpolicy.PolicyWorkloads{{Policy: invalid}},
	}))
	require.Len(t, svc.ExecutionPlans(), 1, "rejected sets change nothing")

	require.NoError(t, svc.SetExecutionPolicies(context.Background(), executionpolicy.NodePolicySet{NodeName: "node-a"}))
	assert.Empty(t, svc.ExecutionPlans())
	assert.Empty(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now()))
}

func TestExecutionPlanRefusesPreferenceOutsideCurrentCPUSet(t *testing.T) {
	plan := &executionpolicy.ExecutionPlan{
		State: executionpolicy.PlanReady, PodUID: types.UID(previewPod),
		Assignments: []executionpolicy.TaskAssignment{
			{TID: 10, Priority: 10, TimeSliceNs: 1, CgroupPath: "/ctr", CpusetCgroupPath: "/ctr", PreferredCPUs: []int{4}},
			{TID: 11, Priority: 10, TimeSliceNs: 1, CgroupPath: "/ctr", CpusetCgroupPath: "/ctr", PreferredCPUs: []int{2}},
		},
	}
	var store executionPlanStore
	intents := store.planIntents(context.Background(), plan, nil, map[string][]int{"/ctr": {2, 3}}, time.Now())
	require.Len(t, intents, 1)
	assert.Equal(t, 11, intents[0].PID)
}

func removalReasons(svc *Service) map[int]string {
	reasons := map[int]string{}
	for _, r := range svc.RecentStrategyRemovals(time.Now()) {
		reasons[r.PID] = r.Reason
	}
	return reasons
}

func TestStrategyRemovalReasons(t *testing.T) {
	t.Run("claim released", func(t *testing.T) {
		svc, _ := applySetup(t, false)
		require.Len(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now()), 2)
		require.NoError(t, svc.ReplaceClaimBindings(context.Background(), domain.ClaimBindingSnapshot{NodeName: "node-a", Synced: true}))
		assert.Empty(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now()))
		assert.Equal(t, map[int]string{10: domain.RemovalClaimReleased, 11: domain.RemovalClaimReleased}, removalReasons(svc))
		removals := svc.RecentStrategyRemovals(time.Now())
		assert.Contains(t, removals[0].Detail, "gpu (gpu.example.com/p/gpu0)")
		require.NotNil(t, removals[0].Match)
	})
	t.Run("pod deleted", func(t *testing.T) {
		svc, req := applySetup(t, false)
		svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now())
		require.NoError(t, svc.SetExecutionPolicies(context.Background(), executionpolicy.NodePolicySet{
			NodeName: "node-a", Policies: []executionpolicy.PolicyWorkloads{{Policy: req.Policy, Workloads: nil}},
		}))
		svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now())
		assert.Equal(t, map[int]string{10: domain.RemovalPodDeleted, 11: domain.RemovalPodDeleted}, removalReasons(svc))
	})
	t.Run("policy deleted", func(t *testing.T) {
		svc, _ := applySetup(t, false)
		svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now())
		require.NoError(t, svc.SetExecutionPolicies(context.Background(), executionpolicy.NodePolicySet{NodeName: "node-a"}))
		intents, err := svc.executionPlanIntents(context.Background())
		require.NoError(t, err)
		assert.Empty(t, intents)
		assert.Equal(t, map[int]string{10: domain.RemovalPolicyDeleted, 11: domain.RemovalPolicyDeleted}, removalReasons(svc))
	})
	t.Run("boost expired", func(t *testing.T) {
		svc, _ := applySetup(t, false)
		start := time.Now()
		svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), start)
		svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), start.Add(executionpolicy.DefaultMaxBoostDuration+time.Second))
		assert.Equal(t, map[int]string{10: domain.RemovalBoostExpired, 11: domain.RemovalBoostExpired}, removalReasons(svc))
	})
	t.Run("task unassigned", func(t *testing.T) {
		svc, _ := applySetup(t, false)
		svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now())
		tasks := tasksOf(t, svc)
		var without []domain.TaskInfo
		for _, task := range tasks {
			if task.TID != 11 {
				without = append(without, task)
			}
		}
		require.Len(t, svc.resolveExecutionPlanIntents(context.Background(), without, time.Now()), 1)
		assert.Equal(t, map[int]string{11: domain.RemovalTaskUnassigned}, removalReasons(svc))
	})
	t.Run("bindings unusable", func(t *testing.T) {
		svc, _ := applySetup(t, false)
		svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now())
		svc.claimBindings.now = func() time.Time { return time.Now().Add(2 * DefaultClaimBindingMaxAge) }
		svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now())
		assert.Equal(t, map[int]string{10: domain.RemovalBindingsUnusable, 11: domain.RemovalBindingsUnusable}, removalReasons(svc))
	})
	t.Run("removals expire", func(t *testing.T) {
		svc, _ := applySetup(t, false)
		svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now())
		require.NoError(t, svc.SetExecutionPolicies(context.Background(), executionpolicy.NodePolicySet{NodeName: "node-a"}))
		_, err := svc.executionPlanIntents(context.Background())
		require.NoError(t, err)
		assert.NotEmpty(t, svc.RecentStrategyRemovals(time.Now()))
		assert.Empty(t, svc.RecentStrategyRemovals(time.Now().Add(strategyRemovalTTL+time.Second)))
	})
}

func TestDecisionMakerRestartReconstructsOnlyValidState(t *testing.T) {
	// Before the restart: the plan was previewed and applied.
	before, req := applySetup(t, true)
	preview, err := before.PreviewExecutionPlans(context.Background(), req)
	require.NoError(t, err)
	fingerprint := preview.Plans[0].Fingerprint()
	require.Len(t, before.resolveExecutionPlanIntents(context.Background(), tasksOf(t, before), time.Now()), 2)

	// A fresh Decision Maker: no bindings, no policies, no preview history.
	after := &Service{taskSource: before.taskSource}
	registerExplicit(t, after, CommRule{Comm: "decode", Role: "decode"})
	intents, err := after.executionPlanIntents(context.Background())
	require.NoError(t, err)
	assert.Empty(t, intents, "nothing is applied before the Manager pushes state")

	// Policies arrive before bindings: still nothing (fail closed, I9).
	set := executionpolicy.NodePolicySet{NodeName: "node-a", ApprovedPlans: []string{fingerprint},
		Policies: []executionpolicy.PolicyWorkloads{{Policy: req.Policy, Workloads: req.Workloads}}}
	require.NoError(t, after.SetExecutionPolicies(context.Background(), set))
	assert.Empty(t, after.resolveExecutionPlanIntents(context.Background(), tasksOf(t, after), time.Now()))

	// Bindings arrive: the previewed plan is reconstructed and applied.
	require.NoError(t, after.ReplaceClaimBindings(context.Background(), before.ClaimBindings().Snapshot))
	assert.Len(t, after.resolveExecutionPlanIntents(context.Background(), tasksOf(t, after), time.Now()), 2)
}

func TestRestartDoesNotApproveDifferentPlans(t *testing.T) {
	_, req := applySetup(t, true)
	after, _ := applySetup(t, true)
	set := executionpolicy.NodePolicySet{NodeName: "node-a", ApprovedPlans: []string{"some-other-plan"},
		Policies: []executionpolicy.PolicyWorkloads{{Policy: req.Policy, Workloads: req.Workloads}}}
	require.NoError(t, after.SetExecutionPolicies(context.Background(), set))
	assert.Empty(t, after.resolveExecutionPlanIntents(context.Background(), tasksOf(t, after), time.Now()))
}

func TestOlderGenerationAfterEvictionIsRejected(t *testing.T) {
	svc, req := applySetup(t, false) // generation 2
	require.Len(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now()), 2)

	// No matching Pods for a while: the plan is evicted.
	require.NoError(t, svc.SetExecutionPolicies(context.Background(), executionpolicy.NodePolicySet{NodeName: "node-a"}))
	svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now())

	older := req.Policy
	older.Generation = 1
	require.NoError(t, svc.SetExecutionPolicies(context.Background(), executionpolicy.NodePolicySet{
		NodeName: "node-a", Policies: []executionpolicy.PolicyWorkloads{{Policy: older, Workloads: req.Workloads}},
	}))
	assert.Empty(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now()),
		"generation 1 must never be applied after generation 2")
}

func TestOlderGenerationDoesNotKeepInvalidNewerPlan(t *testing.T) {
	svc, req := applySetup(t, false)
	require.Len(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now()), 2)

	older := req.Policy
	older.Generation = 1
	require.NoError(t, svc.SetExecutionPolicies(context.Background(), executionpolicy.NodePolicySet{
		NodeName: "node-a", Policies: []executionpolicy.PolicyWorkloads{{Policy: older, Workloads: req.Workloads}},
	}))
	// The newer plan's allocation changes meanwhile.
	state := svc.ClaimBindings()
	state.Snapshot.Bindings[0].Device = "gpu7"
	require.NoError(t, svc.ReplaceClaimBindings(context.Background(), state.Snapshot))
	assert.Empty(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now()),
		"a stale newer plan is not emitted while an older generation is being offered")
}

func TestBoostBudgetSurvivesFallbackRecovery(t *testing.T) {
	svc, _ := applySetup(t, false)
	start := time.Now()
	require.Len(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), start), 2)

	// Bindings go stale after the boost expired, then recover with the
	// same allocation: the recompiled plan must not grant a new boost.
	later := start.Add(executionpolicy.DefaultMaxBoostDuration + 10*time.Second)
	svc.claimBindings.now = func() time.Time { return time.Now().Add(2 * DefaultClaimBindingMaxAge) }
	assert.Empty(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), later))
	svc.claimBindings.now = nil
	require.NoError(t, svc.ReplaceClaimBindings(context.Background(), svc.ClaimBindings().Snapshot))
	assert.Empty(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), later.Add(time.Second)),
		"same policy generation and allocation: the original boost budget is spent")
	plan := svc.ExecutionPlans()[0]
	require.Equal(t, executionpolicy.PlanReady, plan.State)
	assert.Equal(t, start.Add(executionpolicy.DefaultMaxBoostDuration).Unix(), plan.Roles[0].BoostExpiresAt.Unix())
}

func TestNewAllocationStartsNewBoostBudget(t *testing.T) {
	svc, _ := applySetup(t, false)
	start := time.Now()
	svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), start)
	later := start.Add(executionpolicy.DefaultMaxBoostDuration + time.Second)
	state := svc.ClaimBindings()
	state.Snapshot.Bindings[0].Device = "gpu1"
	require.NoError(t, svc.ReplaceClaimBindings(context.Background(), state.Snapshot))
	assert.Len(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), later), 2, "a new allocation is a new plan")
}

func TestWithdrawalRecordedWhenAnotherPlanTakesOver(t *testing.T) {
	svc, req := applySetup(t, false)
	// First policy starts with the stronger preemptive class (priority 5).
	first := req.Policy
	first.Spec.TaskRoles = []executionpolicy.TaskRole{{Name: "decode", Selector: executionpolicy.TaskRoleSelector{RegisteredRole: "decode"},
		ExecutionClass: executionpolicy.ClassCommunicationProgress}}
	require.NoError(t, svc.SetExecutionPolicies(context.Background(), executionpolicy.NodePolicySet{NodeName: "node-a",
		Policies: []executionpolicy.PolicyWorkloads{{Policy: first, Workloads: req.Workloads}}}))
	require.Len(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now()), 2)

	// A second policy selects the same Pod with a less boosting class (priority 10,
	// vtime rather than preemptive 5): it wins the cross-plan conflict for both threads.
	other := req.Policy
	other.Name = "other"
	other.Spec.TaskRoles = []executionpolicy.TaskRole{{Name: "decode", Selector: executionpolicy.TaskRoleSelector{RegisteredRole: "decode"},
		ExecutionClass: executionpolicy.ClassLatencyCritical}}
	require.NoError(t, svc.SetExecutionPolicies(context.Background(), executionpolicy.NodePolicySet{NodeName: "node-a",
		Policies: []executionpolicy.PolicyWorkloads{{Policy: first, Workloads: req.Workloads}, {Policy: other, Workloads: req.Workloads}}}))
	intents := svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now())
	require.Len(t, intents, 2)
	assert.Equal(t, "other", intents[0].ExecutionPlanMatch.PolicyName)

	removals := svc.RecentStrategyRemovals(time.Now())
	require.Len(t, removals, 2, "the first plan's withdrawal is recorded although the TIDs are still boosted")
	assert.Equal(t, "decode", removals[0].Match.PolicyName)
}

func TestRemovalRetainedFromRecordingTime(t *testing.T) {
	svc, _ := applySetup(t, false)
	start := time.Now()
	svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), start)
	// The next cycle runs long after the boost expired (polling gap).
	late := start.Add(executionpolicy.DefaultMaxBoostDuration + 10*time.Minute)
	svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), late)
	removals := svc.RecentStrategyRemovals(late)
	require.Len(t, removals, 2, "a late-recorded withdrawal is still reported")
	assert.Equal(t, domain.RemovalBoostExpired, removals[0].Reason)
	assert.True(t, removals[0].ReleasedAt.Before(removals[0].RecordedAt))
}

// A strategies request that is cancelled while adapters run must not withdraw
// the strategies that are still published.
func TestCancelledRequestKeepsStrategies(t *testing.T) {
	svc, _ := applySetup(t, false)
	require.Len(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now()), 2)

	ctx, cancel := context.WithCancel(context.Background())
	tasks := tasksOf(t, svc)
	cancel()
	assert.Empty(t, svc.resolveExecutionPlanIntents(ctx, tasks, time.Now()))
	assert.Empty(t, svc.RecentStrategyRemovals(time.Now()))

	ctx, cancel = context.WithCancel(context.Background())
	svc.taskSource = &cancellingTaskSource{tasks: tasks, cancel: cancel}
	_, err := svc.executionPlanIntents(ctx)
	assert.ErrorIs(t, err, context.Canceled, "an incomplete result is not an empty one")
	assert.Empty(t, svc.RecentStrategyRemovals(time.Now()))
}

// A preview that fails was never shown, so it must not approve the plan.
func TestFailedPreviewDoesNotApprove(t *testing.T) {
	svc, req := applySetup(t, true)
	tasks := tasksOf(t, svc)
	ctx, cancel := context.WithCancel(context.Background())
	source := svc.taskSource
	svc.taskSource = &cancellingTaskSource{tasks: tasks, cancel: cancel}
	_, err := svc.PreviewExecutionPlans(ctx, req)
	require.ErrorIs(t, err, context.Canceled)
	svc.taskSource = source
	assert.Empty(t, svc.resolveExecutionPlanIntents(context.Background(), tasks, time.Now()))
}

// cancellingTaskSource cancels the request after the snapshot.
type cancellingTaskSource struct {
	tasks  []domain.TaskInfo
	cancel context.CancelFunc
}

func (s *cancellingTaskSource) Snapshot(context.Context) ([]domain.TaskInfo, error) {
	if s.cancel != nil {
		s.cancel()
	}
	return s.tasks, nil
}
