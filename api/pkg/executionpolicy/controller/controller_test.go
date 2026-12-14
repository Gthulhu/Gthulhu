package controller

import (
	"encoding/json"
	"math"
	"sync"
	"testing"
	"time"

	policy "github.com/Gthulhu/api/pkg/executionpolicy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testPlan() (*policy.ExecutionPlan, Rules) {
	start := time.Unix(1000, 0).UTC()
	end := start.Add(12 * time.Second)
	plan := &policy.ExecutionPlan{
		PolicyName:       "inference",
		PolicyNamespace:  "ns",
		PolicyGeneration: 2,
		PodUID:           "pod",
		CompiledAt:       start,
		State:            policy.PlanReady,
		Claims:           []policy.ClaimProvenance{{ClaimUID: "gpu", NUMANodes: []int{1}}},
		Domain:           policy.ExecutionDomain{CPUs: []int{2, 3}},
		Roles: []policy.RolePlan{
			{
				Name:            "decode",
				Priority:        5,
				TimeSliceNs:     int64(2 * time.Millisecond),
				PreferredCPUs:   []int{2},
				BoostExpiresAt:  &end,
				BoostDurationNs: int64(12 * time.Second),
				Bounds: &policy.ControllerBounds{
					MinPriority:  4,
					MaxPriority:  6,
					MinTimeSlice: time.Millisecond,
					MaxTimeSlice: 3 * time.Millisecond,
				},
			},
			{
				Name:          "checkpoint",
				Priority:      0,
				TimeSliceNs:   int64(5 * time.Millisecond),
				PreferredCPUs: []int{2, 3},
			},
		},
	}
	return plan, Rules{
		WaitBudget:       time.Millisecond,
		BackgroundBudget: 4 * time.Millisecond,
		MaxAge:           3 * time.Second,
		Cooldown:         2 * time.Second,
	}
}

func TestMeasureSignals(t *testing.T) {
	now := time.Unix(2000, 0).UTC()
	cfg := MeasureConfig{BackgroundBudget: 4 * time.Millisecond, FeederWaitRatioBudget: 0.4}
	roleActive := SchedDelta{WaitTimeNs: int64(6 * time.Millisecond), CPUTimeNs: int64(4 * time.Millisecond), RunCount: 3}
	bgHealthy := SchedDelta{WaitTimeNs: int64(4 * time.Millisecond), CPUTimeNs: int64(20 * time.Millisecond), RunCount: 2}

	s, ok := Measure(Observation{
		ObservedAt: now,
		Window:     time.Second,
		Role:       roleActive,
		Background: bgHealthy,
	}, cfg)
	require.True(t, ok)
	assert.Equal(t, int64(3), s.RoleRuns)
	assert.Equal(t, 2*time.Millisecond, s.WaitPerRun)
	assert.InDelta(t, 0.6, s.FeederWaitRatio, 1e-9)
	assert.Equal(t, int64(2), s.BackgroundRuns)
	assert.Equal(t, 2*time.Millisecond, s.BackgroundWaitPerRun)
	assert.True(t, s.DeviceFeederStarved)
	assert.True(t, s.SafeToPreempt)

	// Zero background dispatches fail closed (SafeToPreempt == false) and record BackgroundRuns == 0.
	noBg, ok := Measure(Observation{
		ObservedAt: now,
		Window:     time.Second,
		Role:       roleActive,
	}, cfg)
	require.True(t, ok)
	assert.Equal(t, int64(0), noBg.BackgroundRuns)
	assert.False(t, noBg.SafeToPreempt)

	// Measured 0ns wait across non-zero dispatches is distinct from no dispatches and safe to preempt.
	zeroWait, ok := Measure(Observation{
		ObservedAt: now,
		Window:     time.Second,
		Role:       SchedDelta{CPUTimeNs: int64(5 * time.Millisecond), RunCount: 4},
		Background: SchedDelta{CPUTimeNs: int64(5 * time.Millisecond), RunCount: 5},
	}, cfg)
	require.True(t, ok)
	assert.Equal(t, int64(4), zeroWait.RoleRuns)
	assert.Equal(t, int64(5), zeroWait.BackgroundRuns)
	assert.Equal(t, time.Duration(0), zeroWait.WaitPerRun)
	assert.Equal(t, time.Duration(0), zeroWait.BackgroundWaitPerRun)
	assert.True(t, zeroWait.SafeToPreempt)

	bgStarved, ok := Measure(Observation{
		ObservedAt: now,
		Window:     time.Second,
		Role:       roleActive,
		Background: SchedDelta{WaitTimeNs: int64(10 * time.Millisecond), RunCount: 2},
	}, cfg)
	require.True(t, ok)
	assert.False(t, bgStarved.SafeToPreempt)

	congested, ok := Measure(Observation{
		ObservedAt:         now,
		Window:             time.Second,
		Role:               roleActive,
		Background:         bgHealthy,
		SchedulerCongested: true,
	}, cfg)
	require.True(t, ok)
	assert.False(t, congested.SafeToPreempt)

	// Zero role dispatches and malformed observations/configs fail closed (ok == false).
	for _, tc := range []struct {
		obs Observation
		cfg MeasureConfig
	}{
		{Observation{ObservedAt: now, Window: time.Second, Background: bgHealthy}, cfg},
		{Observation{ObservedAt: now, Window: time.Second, Role: SchedDelta{WaitTimeNs: int64(5 * time.Millisecond), RunCount: 0}, Background: bgHealthy}, cfg},
		{Observation{Window: time.Second, Role: roleActive, Background: bgHealthy}, cfg},
		{Observation{ObservedAt: now, Window: 0, Role: roleActive, Background: bgHealthy}, cfg},
		{Observation{ObservedAt: now, Window: time.Second, Role: SchedDelta{WaitTimeNs: -1, RunCount: 1}, Background: bgHealthy}, cfg},
		{Observation{ObservedAt: now, Window: time.Second, Role: roleActive, Background: SchedDelta{RunCount: -1}}, cfg},
		{Observation{ObservedAt: now, Window: time.Second, Role: roleActive, Background: bgHealthy}, MeasureConfig{BackgroundBudget: 0, FeederWaitRatioBudget: 0.4}},
		{Observation{ObservedAt: now, Window: time.Second, Role: roleActive, Background: bgHealthy}, MeasureConfig{BackgroundBudget: time.Millisecond, FeederWaitRatioBudget: 0}},
		{Observation{ObservedAt: now, Window: time.Second, Role: roleActive, Background: bgHealthy}, MeasureConfig{BackgroundBudget: time.Millisecond, FeederWaitRatioBudget: 1.5}},
		{Observation{ObservedAt: now, Window: time.Second, Role: roleActive, Background: bgHealthy}, MeasureConfig{BackgroundBudget: time.Millisecond, FeederWaitRatioBudget: math.NaN()}},
	} {
		_, ok := Measure(tc.obs, tc.cfg)
		require.False(t, ok)
	}
}

func TestReplay(t *testing.T) {
	plan, rules := testPlan()
	before, err := json.Marshal(plan)
	require.NoError(t, err)

	var trace []Tick
	for i := 1; i <= 12; i++ {
		at := plan.CompiledAt.Add(time.Duration(i) * time.Second)
		trace = append(trace, Tick{
			At: at,
			Signals: &Signals{
				ObservedAt:    at,
				Window:        time.Second,
				WaitPerRun:    2 * time.Millisecond,
				SafeToPreempt: true,
			},
		})
	}
	trace[1].Signals = trace[0].Signals                          // duplicate sample
	trace[3].Signals.BackgroundWaitPerRun = 5 * time.Millisecond // step down 6 -> 5
	trace[4].Signals.BackgroundWaitPerRun = 5 * time.Millisecond // step down 5 -> 4
	trace[6].Signals.DeviceFeederStarved = true                  // cooldown elapsed, step up 4 -> 5
	trace[7].Signals = nil                                       // missing telemetry -> static (5)
	trace[8].Signals.SafeToPreempt = false                       // unsafe -> capped at static (5)
	trace[9].Signals.WaitPerRun = 500 * time.Microsecond         // at base, calm -> steady
	trace[10].Signals.WaitPerRun = 2 * time.Millisecond          // pressure -> 5 -> 6
	// tick 11 (t+12s == BoostExpiresAt) -> boost expired -> inactive

	decisions, err := rules.Replay(plan, "decode", trace)
	require.NoError(t, err)

	wantRules := []string{
		RuleRuntimeSLOPressure,
		RuleDuplicate,
		RuleRuntimeSLOPressure,
		RuleBackgroundStarved,
		RuleBackgroundStarved,
		RuleCooldown,
		RuleDeviceFeederStarved,
		RuleStatic,
		RuleUnsafeToPreempt,
		RuleSteady,
		RuleRuntimeSLOPressure,
		RuleInactive,
	}
	wantPriorities := []int{6, 6, 6, 5, 4, 4, 5, 5, 5, 5, 6, 0}
	for i, wantRule := range wantRules {
		got := decisions[i]
		require.Equal(t, wantRule, got.Rule, "tick %d", i)
		require.Equal(t, wantPriorities[i], got.After.Priority, "tick %d", i)
		require.Equal(t, plan.Fingerprint(), got.Fingerprint)
		require.Equal(t, plan.Claims, got.Claims)
		require.Equal(t, plan.Roles[0].BoostExpiresAt, got.ExpiresAt)
	}
	require.True(t, decisions[2].Clamped)

	// Mutating inputs after Step must not alter recorded provenance.
	mutPlan, mutRules := testPlan()
	sig := &Signals{ObservedAt: mutPlan.CompiledAt.Add(time.Second), Window: time.Second, WaitPerRun: 2 * time.Millisecond, SafeToPreempt: true}
	snap := mutRules.Step(mutPlan, "decode", Decision{}, Tick{At: sig.ObservedAt, Signals: sig})
	origExpires := *snap.ExpiresAt
	mutPlan.Claims[0].ClaimUID = "mutated"
	mutPlan.Claims[0].NUMANodes[0] = 99
	mutPlan.Roles[0].Bounds.MaxPriority = 20
	*mutPlan.Roles[0].BoostExpiresAt = mutPlan.CompiledAt.Add(time.Hour)
	sig.WaitPerRun = 99 * time.Millisecond
	require.Equal(t, "gpu", string(snap.Claims[0].ClaimUID))
	require.Equal(t, []int{1}, snap.Claims[0].NUMANodes)
	require.Equal(t, 6, snap.Bounds.MaxPriority)
	require.Equal(t, origExpires, *snap.ExpiresAt)
	require.Equal(t, 2*time.Millisecond, snap.Tick.Signals.WaitPerRun)

	data, err := json.Marshal(decisions)
	require.NoError(t, err)
	var recorded []Decision
	require.NoError(t, json.Unmarshal(data, &recorded))
	replayedTrace := make([]Tick, len(recorded))
	for i, d := range recorded {
		replayedTrace[i] = d.Tick
	}
	again, err := rules.Replay(plan, "decode", replayedTrace)
	require.NoError(t, err)
	require.Equal(t, decisions, again)

	_, err = rules.Replay(plan, "decode", []Tick{trace[2], trace[0]})
	require.Error(t, err)

	after, err := json.Marshal(plan)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

// Regression test: stepping a boosting role down to MinPriority == 0 must hold
// at 0 instead of resetting back to the static baseline on the next tick.
func TestMinPriorityZeroDoesNotOscillate(t *testing.T) {
	plan, rules := testPlan()
	plan.Roles[0].Priority = 2
	plan.Roles[0].Bounds = &policy.ControllerBounds{
		MinPriority:  0,
		MaxPriority:  4,
		MinTimeSlice: time.Millisecond,
		MaxTimeSlice: 4 * time.Millisecond,
	}

	at := func(sec int) time.Time { return plan.CompiledAt.Add(time.Duration(sec) * time.Second) }
	trace := []Tick{
		{At: at(1), Signals: &Signals{ObservedAt: at(1), Window: time.Second, BackgroundWaitPerRun: 6 * time.Millisecond, SafeToPreempt: false}},
		{At: at(2), Signals: &Signals{ObservedAt: at(2), Window: time.Second, BackgroundWaitPerRun: 6 * time.Millisecond, SafeToPreempt: false}},
		{At: at(3), Signals: &Signals{ObservedAt: at(3), Window: time.Second, BackgroundWaitPerRun: 6 * time.Millisecond, SafeToPreempt: false}},
		{At: at(4), Signals: &Signals{ObservedAt: at(4), Window: time.Second, WaitPerRun: 500 * time.Microsecond, SafeToPreempt: true}},
		{At: at(5), Signals: &Signals{ObservedAt: at(5), Window: time.Second, WaitPerRun: 500 * time.Microsecond, SafeToPreempt: true}},
		{At: at(6), Signals: &Signals{ObservedAt: at(6), Window: time.Second, WaitPerRun: 500 * time.Microsecond, SafeToPreempt: true}},
	}
	decisions, err := rules.Replay(plan, "decode", trace)
	require.NoError(t, err)

	// 2 -> 1 -> 0 -> stays clamped at 0 -> recovers to 2 -> cooldown at 2 -> steady at 2.
	require.Equal(t, []int{1, 0, 0, 2, 2, 2}, []int{
		decisions[0].After.Priority,
		decisions[1].After.Priority,
		decisions[2].After.Priority,
		decisions[3].After.Priority,
		decisions[4].After.Priority,
		decisions[5].After.Priority,
	})
	require.Equal(t, RuleBackgroundStarved, decisions[2].Rule)
	require.True(t, decisions[2].Clamped)
	require.Equal(t, RuleRecover, decisions[3].Rule)
	require.Equal(t, RuleCooldown, decisions[4].Rule)
	require.Equal(t, RuleSteady, decisions[5].Rule)

	// Cooldown also holds at Priority 0 immediately after stepping down to 0.
	shortTrace := []Tick{
		trace[0],
		trace[1],
		{At: at(3), Signals: &Signals{ObservedAt: at(3), Window: time.Second, WaitPerRun: 500 * time.Microsecond, SafeToPreempt: true}},
		trace[3],
	}
	held, err := rules.Replay(plan, "decode", shortTrace)
	require.NoError(t, err)
	require.Equal(t, []int{1, 0, 0, 2}, []int{
		held[0].After.Priority,
		held[1].After.Priority,
		held[2].After.Priority,
		held[3].After.Priority,
	})
	require.Equal(t, RuleCooldown, held[2].Rule)
	require.Equal(t, RuleRecover, held[3].Rule)
}

func TestOutOfOrderSignalFailsClosed(t *testing.T) {
	plan, rules := testPlan()
	t1 := plan.CompiledAt.Add(2 * time.Second)
	t2 := plan.CompiledAt.Add(3 * time.Second)
	regressed := plan.CompiledAt.Add(1 * time.Second)

	d1 := rules.Step(plan, "decode", Decision{}, Tick{
		At:      t1,
		Signals: &Signals{ObservedAt: t1, Window: time.Second, WaitPerRun: 2 * time.Millisecond, SafeToPreempt: true},
	})
	require.Equal(t, RuleRuntimeSLOPressure, d1.Rule)
	require.Equal(t, 6, d1.After.Priority)

	d2 := rules.Step(plan, "decode", d1, Tick{
		At:      t2,
		Signals: &Signals{ObservedAt: regressed, Window: time.Second, WaitPerRun: 2 * time.Millisecond, SafeToPreempt: true},
	})
	require.Equal(t, RuleStatic, d2.Rule)
	require.Equal(t, 5, d2.After.Priority)
	// Provenance preserves the actual regressed observation timestamp rather than rewriting it.
	require.Equal(t, regressed, d2.Tick.Signals.ObservedAt)
}

func TestCompareWhatIfScenarios(t *testing.T) {
	plan, baseRules := testPlan()
	plan.Roles[0].Bounds = &policy.ControllerBounds{
		MinPriority:  2,
		MaxPriority:  8,
		MinTimeSlice: time.Millisecond,
		MaxTimeSlice: 5 * time.Millisecond,
	}

	var trace []Tick
	for i := 1; i <= 5; i++ {
		at := plan.CompiledAt.Add(time.Duration(i) * time.Second)
		trace = append(trace, Tick{
			At: at,
			Signals: &Signals{
				ObservedAt:    at,
				Window:        time.Second,
				WaitPerRun:    2 * time.Millisecond,
				SafeToPreempt: true,
			},
		})
	}

	conservative := baseRules
	conservative.PriorityStep = 1
	conservative.TimeSliceStep = 500 * time.Microsecond

	aggressive := baseRules
	aggressive.PriorityStep = 2
	aggressive.TimeSliceStep = time.Millisecond
	aggressive.Cooldown = 0

	relaxedBudget := baseRules
	relaxedBudget.WaitBudget = 5 * time.Millisecond

	results, err := Compare(plan, "decode", trace, map[string]Rules{
		"conservative":   conservative,
		"aggressive":     aggressive,
		"relaxed_budget": relaxedBudget,
	})
	require.NoError(t, err)
	require.Len(t, results, 3)

	assert.Equal(t, 5, results["relaxed_budget"].Summary.MaxPriority)
	assert.Equal(t, 0, results["relaxed_budget"].Summary.Adjustments)
	assert.Equal(t, 5, results["relaxed_budget"].Summary.RuleCounts[RuleSteady])

	assert.Equal(t, 8, results["conservative"].Summary.MaxPriority)
	assert.Equal(t, 3500*time.Microsecond, results["conservative"].Summary.MaxTimeSlice)
	assert.Equal(t, 3, results["conservative"].Summary.Adjustments)
	assert.Equal(t, 2, results["conservative"].Summary.RuleCounts[RuleCooldown])

	assert.Equal(t, 8, results["aggressive"].Summary.MaxPriority)
	assert.Equal(t, 5*time.Millisecond, results["aggressive"].Summary.MaxTimeSlice)
	assert.Equal(t, 4, results["aggressive"].Summary.Clamped)
}

func TestInvalidInputsAndInvariantChecker(t *testing.T) {
	plan, rules := testPlan()
	now := plan.CompiledAt.Add(5 * time.Second)
	signal := Signals{ObservedAt: now, Window: time.Second, SafeToPreempt: true, DeviceFeederStarved: true}
	step := func() Decision { return rules.Step(plan, "decode", Decision{}, Tick{At: now, Signals: &signal}) }

	require.Equal(t, RuleInactive, rules.Step(nil, "decode", Decision{}, Tick{At: now, Signals: &signal}).Rule)
	require.Equal(t, RuleInactive, rules.Step(plan, "missing", Decision{}, Tick{At: now, Signals: &signal}).Rule)
	require.Equal(t, RuleInactive, rules.Step(plan, "checkpoint", Decision{}, Tick{At: now, Signals: &signal}).Rule)

	for _, mutate := range []func(*Signals){
		func(s *Signals) { s.ObservedAt = now.Add(-4 * time.Second) },
		func(s *Signals) { s.ObservedAt = now.Add(time.Second) },
		func(s *Signals) { s.Window = 0 },
		func(s *Signals) { s.Window = rules.MaxAge + time.Second },
		func(s *Signals) { s.RoleRuns = -1 },
		func(s *Signals) { s.BackgroundRuns = -1 },
		func(s *Signals) { s.WaitPerRun = -1 },
		func(s *Signals) { s.BackgroundWaitPerRun = -1 },
		func(s *Signals) { s.FeederWaitRatio = math.NaN() },
		func(s *Signals) { s.FeederWaitRatio = 1.1 },
	} {
		s := signal
		mutate(&s)
		d := rules.Step(plan, "decode", Decision{}, Tick{At: now, Signals: &s})
		require.Equal(t, RuleStatic, d.Rule)
		require.Equal(t, 5, d.After.Priority)
	}

	badRules := rules
	badRules.PriorityStep = -1
	require.Equal(t, RuleStatic, badRules.Step(plan, "decode", Decision{}, Tick{At: now, Signals: &signal}).Rule)

	plan.Roles[0].Bounds = nil
	require.Equal(t, RuleStatic, step().Rule)
	plan.State = policy.PlanFallback
	require.Zero(t, step().After)
	plan.State = policy.PlanReady
	plan.Roles[0].BoostDurationNs = 1
	require.Zero(t, step().After)
	plan.Roles[0].BoostExpiresAt = nil
	require.Zero(t, step().After)

	freshPlan, freshRules := testPlan()
	good := freshRules.Step(freshPlan, "decode", Decision{}, Tick{At: now, Signals: &signal})
	require.NoError(t, VerifyInvariants(freshPlan, "decode", []Decision{good}))

	overBound := good
	overBound.After.Priority = 7
	require.Error(t, VerifyInvariants(freshPlan, "decode", []Decision{overBound}))

	afterExpiry := good
	afterExpiry.Tick.At = *freshPlan.Roles[0].BoostExpiresAt
	require.Error(t, VerifyInvariants(freshPlan, "decode", []Decision{afterExpiry}))

	staleOverride := good
	staleOverride.Tick.Signals = nil
	require.Error(t, VerifyInvariants(freshPlan, "decode", []Decision{staleOverride}))
}

func TestConcurrentReplayRace(t *testing.T) {
	plan, rules := testPlan()
	trace := make([]Tick, 6)
	for i := range trace {
		at := plan.CompiledAt.Add(time.Duration(i+1) * time.Second)
		trace[i] = Tick{
			At: at,
			Signals: &Signals{
				ObservedAt:    at,
				Window:        time.Second,
				WaitPerRun:    2 * time.Millisecond,
				SafeToPreempt: true,
			},
		}
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := Compare(plan, "decode", trace, map[string]Rules{
				"default": rules,
				"tight":   {WaitBudget: 500 * time.Microsecond, BackgroundBudget: time.Millisecond, MaxAge: 3 * time.Second, Cooldown: time.Second},
			})
			assert.NoError(t, err)
			assert.Len(t, res, 2)
		}()
	}
	wg.Wait()
}
