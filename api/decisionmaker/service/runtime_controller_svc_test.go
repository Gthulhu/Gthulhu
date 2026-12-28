package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Gthulhu/api/pkg/executionpolicy"
	"github.com/Gthulhu/api/pkg/executionpolicy/controller"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testRuntimeControllerConfig returns a new config each call, so two results
// are equal in content but share no pointers.
func testRuntimeControllerConfig() RuntimeControllerConfig {
	return RuntimeControllerConfig{
		Classes: boundedClasses(10, 12, 14),
		Rules:   defaultControllerRules(),
		Measure: controller.MeasureConfig{BackgroundBudget: 4 * time.Millisecond, FeederWaitRatioBudget: 0.4},
	}
}

// appliedControllerSetup returns a service with an applied config and
// plans compiled under it.
func appliedControllerSetup(t *testing.T) *Service {
	t.Helper()
	svc, _ := applySetup(t, false)
	require.NoError(t, svc.ApplyRuntimeController(testRuntimeControllerConfig()))
	svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now())
	require.NotEmpty(t, svc.ExecutionPlans())
	return svc
}

func TestApplyRuntimeControllerSkipsSameConfig(t *testing.T) {
	svc := appliedControllerSetup(t)

	require.NoError(t, svc.ApplyRuntimeController(testRuntimeControllerConfig()))
	assert.NotEmpty(t, svc.ExecutionPlans(), "same config must keep compiled plans")
}

// A boost needs counters from two cycles, so it only happens if re-sending the
// config between them keeps the controller's history.
func TestApplyRuntimeControllerSameConfigKeepsHistory(t *testing.T) {
	svc, _, stats := controllerSetup(t, boundedClasses(10, 12, 14), defaultControllerRules(), false)
	apply := func() {
		require.NoError(t, svc.ApplyRuntimeController(testRuntimeControllerConfig()))
	}
	setStats := func(decode, background controller.SchedDelta) {
		stats[10], stats[11], stats[20] = decode, decode, background
	}
	ms := int64(time.Millisecond)
	t0 := time.Now().Truncate(time.Second)

	apply()
	setStats(controller.SchedDelta{WaitTimeNs: ms, CPUTimeNs: 5 * ms, RunCount: 5},
		controller.SchedDelta{WaitTimeNs: ms, CPUTimeNs: 10 * ms, RunCount: 5})
	require.Len(t, svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), t0), 2)

	apply()
	setStats(controller.SchedDelta{WaitTimeNs: 7 * ms, CPUTimeNs: 25 * ms, RunCount: 8},
		controller.SchedDelta{WaitTimeNs: 3 * ms, CPUTimeNs: 20 * ms, RunCount: 7})
	intents := svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), t0.Add(time.Second))
	require.Len(t, intents, 2)
	assert.Equal(t, 11, intents[0].Priority)
	assert.Equal(t, controller.RuleRuntimeSLOPressure, intents[0].ExecutionPlanMatch.ControllerRule)
}

func TestApplyRuntimeControllerAppliesChange(t *testing.T) {
	svc := appliedControllerSetup(t)

	changed := testRuntimeControllerConfig()
	changed.Classes = boundedClasses(10, 12, 16)
	require.NoError(t, svc.ApplyRuntimeController(changed))
	assert.Equal(t, changed, svc.RuntimeController())
	assert.Empty(t, svc.ExecutionPlans(), "a changed config drops plans so they recompile")

	svc.resolveExecutionPlanIntents(context.Background(), tasksOf(t, svc), time.Now())
	plans := svc.ExecutionPlans()
	require.NotEmpty(t, plans)
	require.NotNil(t, plans[0].Roles[0].Bounds)
	assert.Equal(t, 16, plans[0].Roles[0].Bounds.MaxPriority, "recompiled with the new bounds")
}

func TestApplyRuntimeControllerRejectsInvalid(t *testing.T) {
	svc := appliedControllerSetup(t)

	require.Error(t, svc.ApplyRuntimeController(RuntimeControllerConfig{Classes: executionpolicy.ClassTable{}}))
	assert.Equal(t, testRuntimeControllerConfig(), svc.RuntimeController())
	assert.NotEmpty(t, svc.ExecutionPlans())
}

func TestRuntimeControllerReportsDefaultClasses(t *testing.T) {
	want := RuntimeControllerConfig{Classes: executionpolicy.DefaultClasses()}
	svc := &Service{}
	assert.Equal(t, want, svc.RuntimeController(), "before any apply")

	require.NoError(t, svc.ApplyRuntimeController(RuntimeControllerConfig{}))
	assert.Equal(t, want, svc.RuntimeController(), "applied without classes")
}

func TestRuntimeControllerIsDetached(t *testing.T) {
	svc := &Service{}
	cfg := testRuntimeControllerConfig()
	require.NoError(t, svc.ApplyRuntimeController(cfg))

	*cfg.Classes[executionpolicy.ClassLatencyCritical].MaxPriority = 20
	got := svc.RuntimeController()
	assert.Equal(t, testRuntimeControllerConfig(), got, "changing the caller's config must not reach the stored one")

	*got.Classes[executionpolicy.ClassLatencyCritical].MaxPriority = 20
	assert.Equal(t, testRuntimeControllerConfig(), svc.RuntimeController(), "changing a returned config must not reach the stored one")
}

// The race detector is the main assertion here.
func TestApplyRuntimeControllerConcurrent(t *testing.T) {
	svc := &Service{}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			cfg := testRuntimeControllerConfig()
			if i%2 == 0 {
				cfg.Rules.Cooldown = 3 * time.Second
			}
			assert.NoError(t, svc.ApplyRuntimeController(cfg))
			svc.RuntimeController()
		})
	}
	wg.Wait()
	assert.Equal(t, testRuntimeControllerConfig().Classes, svc.RuntimeController().Classes)
}
