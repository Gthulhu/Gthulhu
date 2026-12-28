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
	trace[3].Signals.BackgroundWaitPerRun = 5 * time.Millisecond // back off 4 -> 5
	trace[4].Signals.BackgroundWaitPerRun = 5 * time.Millisecond // back off 5 -> 6
	trace[6].Signals.DeviceFeederStarved = true                  // cooldown elapsed, strengthen 6 -> 5
	trace[7].Signals = nil                                       // missing telemetry -> static (5)
	trace[8].Signals.SafeToPreempt = false                       // unsafe -> capped at static (5)
	trace[9].Signals.WaitPerRun = 500 * time.Microsecond         // at base, calm -> steady
	trace[10].Signals.WaitPerRun = 2 * time.Millisecond          // pressure -> 5 -> 4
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
	wantPriorities := []int{4, 4, 4, 5, 6, 6, 5, 5, 5, 5, 4, 0}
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

// Regression test: stepping a boosting role past MaxPriority to 0 via
// AllowDeboost must weaken monotonically (never counting down through 1) and
// hold at 0 instead of oscillating back to the static baseline on the next tick.
func TestAllowDeboostToZeroDoesNotOscillate(t *testing.T) {
	for _, tc := range []struct {
		name     string
		base     int
		bounds   policy.ControllerBounds
		wantPrio []int
		wantHeld []int
	}{
		{
			name: "vtime band 10..11 -> 0",
			base: 10,
			bounds: policy.ControllerBounds{
				MinPriority:  10,
				MaxPriority:  11,
				AllowDeboost: true,
				MinTimeSlice: time.Millisecond,
				MaxTimeSlice: 4 * time.Millisecond,
			},
			// 10 -> 11 -> 0 -> clamped at 0 -> recover to 10 -> cooldown -> steady.
			wantPrio: []int{11, 0, 0, 10, 10, 10},
			wantHeld: []int{11, 0, 0, 10},
		},
		{
			name: "preemptive band 8..9 -> 0",
			base: 8,
			bounds: policy.ControllerBounds{
				MinPriority:  7,
				MaxPriority:  9,
				AllowDeboost: true,
				MinTimeSlice: time.Millisecond,
				MaxTimeSlice: 4 * time.Millisecond,
			},
			// 8 -> 9 -> 0 -> clamped at 0 -> recover to 8 -> cooldown -> steady.
			wantPrio: []int{9, 0, 0, 8, 8, 8},
			wantHeld: []int{9, 0, 0, 8},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, rules := testPlan()
			plan.Roles[0].Priority = tc.base
			b := tc.bounds
			plan.Roles[0].Bounds = &b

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

			gotPrio := make([]int, len(decisions))
			for i, d := range decisions {
				gotPrio[i] = d.After.Priority
			}
			require.Equal(t, tc.wantPrio, gotPrio)
			require.Equal(t, RuleBackgroundStarved, decisions[2].Rule)
			require.True(t, decisions[2].Clamped)
			require.Equal(t, RuleRecover, decisions[3].Rule)
			require.Equal(t, RuleCooldown, decisions[4].Rule)
			require.Equal(t, RuleSteady, decisions[5].Rule)

			// Cooldown also holds at Priority 0 immediately after stepping off to 0.
			shortTrace := []Tick{
				trace[0],
				trace[1],
				{At: at(3), Signals: &Signals{ObservedAt: at(3), Window: time.Second, WaitPerRun: 500 * time.Microsecond, SafeToPreempt: true}},
				trace[3],
			}
			held, err := rules.Replay(plan, "decode", shortTrace)
			require.NoError(t, err)
			gotHeld := make([]int, len(held))
			for i, d := range held {
				gotHeld[i] = d.After.Priority
			}
			require.Equal(t, tc.wantHeld, gotHeld)
			require.Equal(t, RuleCooldown, held[2].Rule)
			require.Equal(t, RuleRecover, held[3].Rule)
		})
	}
}

func TestPriorityDirectionSemantics(t *testing.T) {
	// Pin every rule's direction on both sides of the 9/10 boundary and including 0:
	// pressure never weakens, backoff and unsafe_to_preempt never strengthen.
	for _, tc := range []struct {
		name   string
		base   int
		bounds policy.ControllerBounds
	}{
		{
			name: "vtime band 10..14 with deboost",
			base: 12,
			bounds: policy.ControllerBounds{
				MinPriority:  10,
				MaxPriority:  14,
				AllowDeboost: true,
				MinTimeSlice: time.Millisecond,
				MaxTimeSlice: 4 * time.Millisecond,
			},
		},
		{
			name: "vtime band at boundary 10..12 without deboost",
			base: 10,
			bounds: policy.ControllerBounds{
				MinPriority:  10,
				MaxPriority:  12,
				AllowDeboost: false,
				MinTimeSlice: time.Millisecond,
				MaxTimeSlice: 4 * time.Millisecond,
			},
		},
		{
			name: "preemptive band 3..8 with deboost",
			base: 5,
			bounds: policy.ControllerBounds{
				MinPriority:  3,
				MaxPriority:  8,
				AllowDeboost: true,
				MinTimeSlice: time.Millisecond,
				MaxTimeSlice: 4 * time.Millisecond,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, rules := testPlan()
			rules.Cooldown = 0
			plan.Roles[0].Priority = tc.base
			b := tc.bounds
			plan.Roles[0].Bounds = &b

			at := func(sec int) time.Time { return plan.CompiledAt.Add(time.Duration(sec) * time.Second) }

			// 1. Pressure strengthens (or holds at MinPriority) and never weakens.
			var prev Decision
			for s := 1; s <= 4; s++ {
				sig := &Signals{ObservedAt: at(s), Window: time.Second, WaitPerRun: 2 * time.Millisecond, SafeToPreempt: true}
				if s%2 == 0 {
					sig.DeviceFeederStarved = true
				}
				d := rules.Step(plan, "decode", prev, Tick{At: at(s), Signals: sig})
				require.False(t, policy.PriorityWeaker(d.After.Priority, d.Before.Priority), "pressure weakened priority: %+v", d)
				require.GreaterOrEqual(t, d.After.TimeSlice, d.Before.TimeSlice)
				require.True(t, policy.SamePriorityBand(d.After.Priority, tc.base), "pressure crossed 9/10 boundary: %+v", d)
				prev = d
			}
			require.Equal(t, tc.bounds.MinPriority, prev.After.Priority)

			// 2. unsafe_to_preempt caps boosted priority back to baseline (never strengthens).
			dCap := rules.Step(plan, "decode", prev, Tick{
				At:      at(5),
				Signals: &Signals{ObservedAt: at(5), Window: time.Second, WaitPerRun: 2 * time.Millisecond, SafeToPreempt: false},
			})
			require.Equal(t, RuleUnsafeToPreempt, dCap.Rule)
			require.Equal(t, tc.base, dCap.After.Priority)
			require.Equal(t, 2*time.Millisecond, dCap.After.TimeSlice)

			// 3. Sustained background_starved weakens monotonically toward MaxPriority and then 0 (if AllowDeboost).
			prev = dCap
			for s := 6; s <= 11; s++ {
				d := rules.Step(plan, "decode", prev, Tick{
					At:      at(s),
					Signals: &Signals{ObservedAt: at(s), Window: time.Second, BackgroundWaitPerRun: 6 * time.Millisecond, SafeToPreempt: false},
				})
				require.Equal(t, RuleBackgroundStarved, d.Rule)
				require.False(t, policy.PriorityStronger(d.After.Priority, d.Before.Priority), "backoff strengthened priority: %+v", d)
				require.LessOrEqual(t, d.After.TimeSlice, d.Before.TimeSlice)
				if d.After.Priority != 0 {
					require.True(t, policy.SamePriorityBand(d.After.Priority, tc.base), "backoff crossed 9/10 boundary: %+v", d)
				}
				prev = d
			}
			if tc.bounds.AllowDeboost {
				require.Equal(t, 0, prev.After.Priority)
			} else {
				require.Equal(t, tc.bounds.MaxPriority, prev.After.Priority)
			}

			// 4. unsafe_to_preempt while backed off (or at 0) must NOT strengthen back toward baseline.
			tHold := plan.CompiledAt.Add(11500 * time.Millisecond)
			dHold := rules.Step(plan, "decode", prev, Tick{
				At:      tHold,
				Signals: &Signals{ObservedAt: tHold, Window: time.Second, WaitPerRun: 2 * time.Millisecond, SafeToPreempt: false},
			})
			require.Equal(t, RuleUnsafeToPreempt, dHold.Rule)
			require.Equal(t, prev.After.Priority, dHold.After.Priority, "unsafe_to_preempt must not strengthen backed-off task")

			// 5. From 0, pressure gently re-enters at MaxPriority (never jumping straight to MinPriority or 1).
			if tc.bounds.AllowDeboost {
				tReenter := plan.CompiledAt.Add(11800 * time.Millisecond)
				dReenter := rules.Step(plan, "decode", dHold, Tick{
					At:      tReenter,
					Signals: &Signals{ObservedAt: tReenter, Window: time.Second, WaitPerRun: 2 * time.Millisecond, SafeToPreempt: true},
				})
				require.Equal(t, RuleRuntimeSLOPressure, dReenter.Rule)
				require.Equal(t, tc.bounds.MaxPriority, dReenter.After.Priority)
			}
		})
	}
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
	require.Equal(t, 4, d1.After.Priority)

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

	assert.Equal(t, 5, results["relaxed_budget"].Summary.MinPriority)
	assert.Equal(t, 0, results["relaxed_budget"].Summary.Adjustments)
	assert.Equal(t, 5, results["relaxed_budget"].Summary.RuleCounts[RuleSteady])

	assert.Equal(t, 2, results["conservative"].Summary.MinPriority)
	assert.Equal(t, 3500*time.Microsecond, results["conservative"].Summary.MaxTimeSlice)
	assert.Equal(t, 3, results["conservative"].Summary.Adjustments)
	assert.Equal(t, 2, results["conservative"].Summary.RuleCounts[RuleCooldown])

	assert.Equal(t, 2, results["aggressive"].Summary.MinPriority)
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

	// VerifyInvariants catches inverted rule directions.
	invertedPressure := good
	invertedPressure.After.Priority = 6 // weakened from 5 -> 6 under pressure
	require.Error(t, VerifyInvariants(freshPlan, "decode", []Decision{invertedPressure}))

	invertedBackoff := good
	invertedBackoff.Rule = RuleBackgroundStarved
	invertedBackoff.Before = Params{Priority: 5, TimeSlice: 2 * time.Millisecond}
	invertedBackoff.After = Params{Priority: 4, TimeSlice: time.Millisecond} // strengthened 5 -> 4
	require.Error(t, VerifyInvariants(freshPlan, "decode", []Decision{invertedBackoff}))

	invertedUnsafe := good
	invertedUnsafe.Rule = RuleUnsafeToPreempt
	invertedUnsafe.Before = Params{Priority: 4, TimeSlice: 2 * time.Millisecond}
	invertedUnsafe.After = Params{Priority: 4, TimeSlice: 2 * time.Millisecond} // still stronger than base 5
	require.Error(t, VerifyInvariants(freshPlan, "decode", []Decision{invertedUnsafe}))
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
