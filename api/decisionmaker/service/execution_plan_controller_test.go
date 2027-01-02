package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Gthulhu/api/decisionmaker/domain"
	"github.com/Gthulhu/api/pkg/executionpolicy"
	"github.com/Gthulhu/api/pkg/executionpolicy/controller"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func intPtr(v int) *int                     { return &v }
func durPtr(v time.Duration) *time.Duration { return &v }
func boolPtr(v bool) *bool                  { return &v }

func controllerSetup(t *testing.T, classes executionpolicy.ClassTable, rules controller.Rules, requirePreview bool) (*Service, executionpolicy.PreviewRequest, map[int]controller.SchedDelta) {
	t.Helper()
	svc, req := previewSetup(t)
	svc.metricCollector = NewMetricCollector("node-a")
	svc.metricCollector.UpdateMetrics(&domain.MetricSet{NrSchedCongested: 0})

	// Add a background role matched to the sidecar thread (TID 20) so
	// Measure() observes both the boosting role and background starvation.
	req.Policy.Spec.TaskRoles = append(req.Policy.Spec.TaskRoles, executionpolicy.TaskRole{
		Name:           "maintenance",
		Selector:       executionpolicy.TaskRoleSelector{RegisteredRole: "checkpoint"},
		ExecutionClass: executionpolicy.ClassBackground,
	})
	req.Policy.Spec.Safety.RequirePreview = boolPtr(requirePreview)
	req.Workloads = req.Workloads[:1]

	registerExplicit(t, svc, CommRule{Comm: "decode", Role: "decode"}, CommRule{Comm: "sidecar", Role: "checkpoint"})

	stats := map[int]controller.SchedDelta{}
	var statsMu sync.Mutex
	svc.taskSchedStatReader = func(_, tid int, _ uint64) (controller.SchedDelta, bool) {
		statsMu.Lock()
		defer statsMu.Unlock()
		s, ok := stats[tid]
		return s, ok
	}

	require.NoError(t, svc.ConfigureRuntimeController(RuntimeControllerConfig{
		Classes: classes,
		Rules:   rules,
		Measure: controller.MeasureConfig{
			BackgroundBudget:      4 * time.Millisecond,
			FeederWaitRatioBudget: 0.4,
		},
	}))
	require.NoError(t, svc.SetExecutionPolicies(context.Background(), executionpolicy.NodePolicySet{
		NodeName: "node-a",
		Policies: []executionpolicy.PolicyWorkloads{{Policy: req.Policy, Workloads: req.Workloads}},
	}))
	return svc, req, stats
}

func boundedClasses(minP, baseP, maxP int) executionpolicy.ClassTable {
	classes := executionpolicy.DefaultClasses()
	c := classes[executionpolicy.ClassLatencyCritical]
	c.Priority = baseP
	c.MinPriority = intPtr(minP)
	c.MaxPriority = intPtr(maxP)
	c.MinTimeSlice = durPtr(time.Millisecond)
	c.MaxTimeSlice = durPtr(4 * time.Millisecond)
	classes[executionpolicy.ClassLatencyCritical] = c
	return classes
}

func defaultControllerRules() controller.Rules {
	return controller.Rules{
		WaitBudget:       time.Millisecond,
		BackgroundBudget: 4 * time.Millisecond,
		MaxAge:           5 * time.Second,
		Cooldown:         2 * time.Second,
	}
}

func TestRuntimeControllerAppliesBoundedOverrideWithoutMutatingPlan(t *testing.T) {
	svc, req, stats := controllerSetup(t, boundedClasses(10, 12, 14), defaultControllerRules(), true)
	t0 := time.Now().Truncate(time.Second)

	// Unpreviewed plan neither emits intents nor advances controller state.
	assert.Empty(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), t0))
	emptyDecisions := svc.ControllerDecisions()
	assert.NotNil(t, emptyDecisions)
	assert.Empty(t, emptyDecisions)
	rawEmpty, err := json.Marshal(emptyDecisions)
	require.NoError(t, err)
	assert.Equal(t, "[]", string(rawEmpty))

	preview, err := svc.PreviewExecutionPlans(context.Background(), req)
	require.NoError(t, err)
	require.Len(t, preview.Plans, 1)
	previewFP := preview.Plans[0].Fingerprint()
	require.NotNil(t, preview.Plans[0].Roles[0].Bounds)

	// Cycle 0: establishes cumulative counter baselines -> fails closed to static (I9).
	stats[10] = controller.SchedDelta{WaitTimeNs: int64(1 * time.Millisecond), CPUTimeNs: int64(5 * time.Millisecond), RunCount: 5}
	stats[11] = controller.SchedDelta{WaitTimeNs: int64(1 * time.Millisecond), CPUTimeNs: int64(5 * time.Millisecond), RunCount: 5}
	stats[20] = controller.SchedDelta{WaitTimeNs: int64(1 * time.Millisecond), CPUTimeNs: int64(10 * time.Millisecond), RunCount: 5}
	intents := svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), t0)
	require.Len(t, intents, 2)
	assert.Equal(t, 12, intents[0].Priority)
	assert.Equal(t, uint64(2*time.Millisecond), intents[0].ExecutionTime)
	assert.Equal(t, controller.RuleStatic, intents[0].ExecutionPlanMatch.ControllerRule)

	// Cycle 1: decode wait per run = (6ms+6ms)/(3+3) = 2ms > 1ms budget, background = 1ms <= 4ms -> strengthen 12 -> 11 / 3ms.
	stats[10] = controller.SchedDelta{WaitTimeNs: int64(7 * time.Millisecond), CPUTimeNs: int64(25 * time.Millisecond), RunCount: 8}
	stats[11] = controller.SchedDelta{WaitTimeNs: int64(7 * time.Millisecond), CPUTimeNs: int64(25 * time.Millisecond), RunCount: 8}
	stats[20] = controller.SchedDelta{WaitTimeNs: int64(3 * time.Millisecond), CPUTimeNs: int64(20 * time.Millisecond), RunCount: 7}
	intents = svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), t0.Add(time.Second))
	require.Len(t, intents, 2)
	for _, in := range intents {
		assert.Equal(t, 11, in.Priority)
		assert.Equal(t, uint64(3*time.Millisecond), in.ExecutionTime)
		assert.Equal(t, controller.RuleRuntimeSLOPressure, in.ExecutionPlanMatch.ControllerRule)
		assert.False(t, in.ExecutionPlanMatch.ControllerClamped)
	}

	// Cached ExecutionPlan stays immutable (fingerprint and static role params unchanged).
	plan := svc.ExecutionPlans()[0]
	assert.Equal(t, previewFP, plan.Fingerprint())
	assert.Equal(t, 12, plan.Roles[0].Priority)
	assert.Equal(t, int64(2*time.Millisecond), plan.Roles[0].TimeSliceNs)

	// Cycle 2: background wait per run = 12ms/2 = 6ms > 4ms budget -> safety back-off bypasses cooldown (11 -> 12).
	stats[10] = controller.SchedDelta{WaitTimeNs: int64(13 * time.Millisecond), CPUTimeNs: int64(45 * time.Millisecond), RunCount: 11}
	stats[11] = controller.SchedDelta{WaitTimeNs: int64(13 * time.Millisecond), CPUTimeNs: int64(45 * time.Millisecond), RunCount: 11}
	stats[20] = controller.SchedDelta{WaitTimeNs: int64(15 * time.Millisecond), CPUTimeNs: int64(30 * time.Millisecond), RunCount: 9}
	intents = svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), t0.Add(2*time.Second))
	require.Len(t, intents, 2)
	assert.Equal(t, 12, intents[0].Priority)
	assert.Equal(t, uint64(2*time.Millisecond), intents[0].ExecutionTime)
	assert.Equal(t, controller.RuleBackgroundStarved, intents[0].ExecutionPlanMatch.ControllerRule)

	// Recorded Decision Maker provenance satisfies the offline invariant verifier.
	decisions := svc.ControllerDecisions()
	require.Len(t, decisions, 3)
	require.NoError(t, controller.VerifyInvariants(&plan, "decode", decisions))
}

func TestRuntimeControllerDeboostToZeroRecordsRemovalReason(t *testing.T) {
	classes := boundedClasses(10, 12, 12)
	lc := classes[executionpolicy.ClassLatencyCritical]
	lc.AllowDeboost = true
	classes[executionpolicy.ClassLatencyCritical] = lc

	svc, _, stats := controllerSetup(t, classes, defaultControllerRules(), false)
	t0 := time.Now().Truncate(time.Second)

	stats[10] = controller.SchedDelta{WaitTimeNs: int64(1 * time.Millisecond), CPUTimeNs: int64(5 * time.Millisecond), RunCount: 2}
	stats[11] = controller.SchedDelta{WaitTimeNs: int64(1 * time.Millisecond), CPUTimeNs: int64(5 * time.Millisecond), RunCount: 2}
	stats[20] = controller.SchedDelta{WaitTimeNs: int64(1 * time.Millisecond), CPUTimeNs: int64(5 * time.Millisecond), RunCount: 2}
	require.Len(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), t0), 2)

	// Background starvation steps priority past MaxPriority (12) to 0 (off) when AllowDeboost is set.
	stats[10] = controller.SchedDelta{WaitTimeNs: int64(2 * time.Millisecond), CPUTimeNs: int64(10 * time.Millisecond), RunCount: 4}
	stats[11] = controller.SchedDelta{WaitTimeNs: int64(2 * time.Millisecond), CPUTimeNs: int64(10 * time.Millisecond), RunCount: 4}
	stats[20] = controller.SchedDelta{WaitTimeNs: int64(13 * time.Millisecond), CPUTimeNs: int64(10 * time.Millisecond), RunCount: 4}
	assert.Empty(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), t0.Add(time.Second)))

	removals := svc.RecentStrategyRemovals(t0.Add(time.Second))
	require.Len(t, removals, 2)
	for _, r := range removals {
		assert.Equal(t, domain.RemovalControllerDeboost, r.Reason)
		assert.Contains(t, r.Detail, controller.RuleBackgroundStarved)
	}
}

func TestRuntimeControllerRespectsCongestionAndBoostTTL(t *testing.T) {
	svc, _, stats := controllerSetup(t, boundedClasses(10, 12, 14), defaultControllerRules(), false)
	t0 := time.Now().Truncate(time.Second)

	stats[10] = controller.SchedDelta{WaitTimeNs: int64(1 * time.Millisecond), CPUTimeNs: int64(10 * time.Millisecond), RunCount: 2}
	stats[11] = controller.SchedDelta{WaitTimeNs: int64(1 * time.Millisecond), CPUTimeNs: int64(10 * time.Millisecond), RunCount: 2}
	stats[20] = controller.SchedDelta{WaitTimeNs: int64(1 * time.Millisecond), CPUTimeNs: int64(10 * time.Millisecond), RunCount: 2}
	require.Len(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), t0), 2)

	// Strengthen from 12 -> 11 under SLO pressure.
	stats[10] = controller.SchedDelta{WaitTimeNs: int64(5 * time.Millisecond), CPUTimeNs: int64(30 * time.Millisecond), RunCount: 4}
	stats[11] = controller.SchedDelta{WaitTimeNs: int64(5 * time.Millisecond), CPUTimeNs: int64(30 * time.Millisecond), RunCount: 4}
	stats[20] = controller.SchedDelta{WaitTimeNs: int64(2 * time.Millisecond), CPUTimeNs: int64(20 * time.Millisecond), RunCount: 4}
	intents := svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), t0.Add(time.Second))
	require.Len(t, intents, 2)
	assert.Equal(t, 11, intents[0].Priority)

	// Scheduler congestion delta forces SafeToPreempt == false -> capped back to static 12.
	svc.metricCollector.UpdateMetrics(&domain.MetricSet{NrSchedCongested: 1})
	stats[10] = controller.SchedDelta{WaitTimeNs: int64(9 * time.Millisecond), CPUTimeNs: int64(50 * time.Millisecond), RunCount: 6}
	stats[11] = controller.SchedDelta{WaitTimeNs: int64(9 * time.Millisecond), CPUTimeNs: int64(50 * time.Millisecond), RunCount: 6}
	stats[20] = controller.SchedDelta{WaitTimeNs: int64(3 * time.Millisecond), CPUTimeNs: int64(30 * time.Millisecond), RunCount: 6}
	intents = svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), t0.Add(2*time.Second))
	require.Len(t, intents, 2)
	assert.Equal(t, 12, intents[0].Priority)
	assert.Equal(t, controller.RuleUnsafeToPreempt, intents[0].ExecutionPlanMatch.ControllerRule)

	// Past boost TTL: controller yields inactive and removal is attributed to boost_expired (I2/I8).
	expired := t0.Add(executionpolicy.DefaultMaxBoostDuration + time.Second)
	assert.Empty(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), expired))
	removals := svc.RecentStrategyRemovals(expired)
	require.Len(t, removals, 2)
	assert.Equal(t, domain.RemovalBoostExpired, removals[0].Reason)
	decisions := svc.ControllerDecisions()
	assert.Equal(t, controller.RuleInactive, decisions[len(decisions)-1].Rule)
}

func TestRuntimeControllerTIDReuseDoesNotMixCounters(t *testing.T) {
	svc, _, stats := controllerSetup(t, boundedClasses(10, 12, 14), defaultControllerRules(), false)
	t0 := time.Now().Truncate(time.Second)

	tasks := tasksOf(t, svc)
	tasks[0].StartTime = 100
	tasks[1].StartTime = 101
	tasks[2].StartTime = 102

	stats[10] = controller.SchedDelta{WaitTimeNs: int64(1 * time.Millisecond), CPUTimeNs: int64(10 * time.Millisecond), RunCount: 2}
	stats[11] = controller.SchedDelta{WaitTimeNs: int64(1 * time.Millisecond), CPUTimeNs: int64(10 * time.Millisecond), RunCount: 2}
	stats[20] = controller.SchedDelta{WaitTimeNs: int64(1 * time.Millisecond), CPUTimeNs: int64(10 * time.Millisecond), RunCount: 2}
	svc.taskSource = &fakeTaskSource{tasks: tasks}
	require.Len(t, svc.resolveExecutionPlanIntents(context.Background(), tasks, t0), 2)

	// Both decode TIDs are reused by new threads (new StartTime): old baselines must be ignored (I3/I9).
	reused := append([]domain.TaskInfo(nil), tasks...)
	reused[0].StartTime = 900
	reused[1].StartTime = 901
	stats[10] = controller.SchedDelta{WaitTimeNs: int64(50 * time.Millisecond), CPUTimeNs: int64(10 * time.Millisecond), RunCount: 4}
	stats[11] = controller.SchedDelta{WaitTimeNs: int64(50 * time.Millisecond), CPUTimeNs: int64(10 * time.Millisecond), RunCount: 4}
	stats[20] = controller.SchedDelta{WaitTimeNs: int64(2 * time.Millisecond), CPUTimeNs: int64(20 * time.Millisecond), RunCount: 4}

	svc.taskSource = &fakeTaskSource{tasks: reused} // the new thread is registered too
	intents := svc.resolveExecutionPlanIntents(context.Background(), reused, t0.Add(time.Second))
	require.Len(t, intents, 2)
	assert.Equal(t, 12, intents[0].Priority, "reused TIDs start fresh baselines and fail closed to static")
	assert.Equal(t, controller.RuleStatic, intents[0].ExecutionPlanMatch.ControllerRule)
}

func TestConfigureRuntimeControllerValidationAndRecompile(t *testing.T) {
	svc, req := applySetup(t, true)
	_, err := svc.PreviewExecutionPlans(context.Background(), req)
	require.NoError(t, err)
	t0 := time.Now().Truncate(time.Second)
	require.Len(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), t0), 2)
	origExpires := *svc.ExecutionPlans()[0].Roles[0].BoostExpiresAt

	// Invalid class table (modulation bounds on Priority 0 class) is rejected without altering state.
	bad := executionpolicy.DefaultClasses()
	bg := bad[executionpolicy.ClassBackground]
	bg.MaxTimeSlice = durPtr(10 * time.Millisecond)
	bad[executionpolicy.ClassBackground] = bg
	require.Error(t, svc.ConfigureRuntimeController(RuntimeControllerConfig{Classes: bad}))
	// Bounds crossing the 9/10 preemption boundary are also rejected.
	require.Error(t, svc.ConfigureRuntimeController(RuntimeControllerConfig{Classes: boundedClasses(9, 10, 12)}))
	require.Len(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), t0.Add(time.Second)), 2)

	// Switching to a bounded class table changes Fingerprint() so requirePreview re-gates the plan,
	// while keeping the existing boostBudget deadline intact.
	require.NoError(t, svc.ConfigureRuntimeController(RuntimeControllerConfig{
		Classes: boundedClasses(10, 12, 14),
		Rules:   defaultControllerRules(),
	}))
	assert.Empty(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), t0.Add(2*time.Second)))
	assert.Equal(t, origExpires, *svc.ExecutionPlans()[0].Roles[0].BoostExpiresAt)
}

func TestReadProcTaskSchedStat(t *testing.T) {
	root := t.TempDir()
	// /proc/<tgid>/task/<tid>/stat fields 3..22 after "(comm) "; field 22 is startTime (4200).
	stat4200 := "11 (decode) S 1 1 1 0 -1 4194304 0 0 0 0 0 0 0 0 20 0 1 0 4200\n"
	writeFile(t, filepath.Join(root, "10/task/11/schedstat"), "5000000 2000000 4\n")
	writeFile(t, filepath.Join(root, "10/task/11/stat"), stat4200)
	writeFile(t, filepath.Join(root, "10/task/12/schedstat"), "malformed\n")
	writeFile(t, filepath.Join(root, "10/task/13/schedstat"), "-1 2000000 4\n")
	writeFile(t, filepath.Join(root, "10/task/14/schedstat"), "5000000 2000000 4\n")

	reader := readProcTaskSchedStat(root)
	got, ok := reader(10, 11, 0)
	require.True(t, ok)
	assert.Equal(t, controller.SchedDelta{CPUTimeNs: 5000000, WaitTimeNs: 2000000, RunCount: 4}, got)

	got, ok = reader(10, 11, 4200)
	require.True(t, ok)
	assert.Equal(t, controller.SchedDelta{CPUTimeNs: 5000000, WaitTimeNs: 2000000, RunCount: 4}, got)

	_, ok = reader(10, 11, 9999)
	assert.False(t, ok, "mismatched startTime must fail closed (I3)")
	_, ok = reader(10, 14, 4200)
	assert.False(t, ok, "missing stat file with non-zero startTime must fail closed")

	_, ok = reader(10, 12, 0)
	assert.False(t, ok)
	_, ok = reader(10, 13, 0)
	assert.False(t, ok)
	_, ok = reader(10, 99, 0)
	assert.False(t, ok)
}

func TestRuntimeControllerConcurrentRace(t *testing.T) {
	svc, _, _ := controllerSetup(t, boundedClasses(10, 12, 14), defaultControllerRules(), false)
	svc.taskSchedStatReader = func(_, _ int, _ uint64) (controller.SchedDelta, bool) {
		return controller.SchedDelta{WaitTimeNs: 1e6, CPUTimeNs: 5e6, RunCount: 2}, true
	}
	tasks := tasksOf(t, svc)
	t0 := time.Now().Truncate(time.Second)

	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(offset int) {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				svc.metricCollector.UpdateMetrics(&domain.MetricSet{NrSchedCongested: uint64(i)})
				svc.resolveExecutionPlanIntents(context.Background(), tasks, t0.Add(time.Duration(offset*10+i)*time.Second))
				_ = svc.ControllerDecisions()
				_ = svc.ExecutionPlans()
			}
		}(g)
	}
	wg.Wait()
}
