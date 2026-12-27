package controller

import (
	"errors"
	"fmt"
	"sort"
	"time"

	policy "github.com/Gthulhu/api/pkg/executionpolicy"
)

// Summary aggregates metrics across a replayed trace for offline what-if
// comparison. MinPriority and MaxPriority are the numeric minimum (strongest
// positive or 0 when deboosted) and maximum priority values observed.
type Summary struct {
	Ticks         int            `json:"ticks"`
	ActiveTicks   int            `json:"activeTicks"`
	InactiveTicks int            `json:"inactiveTicks"`
	Adjustments   int            `json:"adjustments"`
	Clamped       int            `json:"clamped"`
	MinPriority   int            `json:"minPriority"`
	MaxPriority   int            `json:"maxPriority"`
	MinTimeSlice  time.Duration  `json:"minTimeSliceNs"`
	MaxTimeSlice  time.Duration  `json:"maxTimeSliceNs"`
	RuleCounts    map[string]int `json:"ruleCounts"`
}

// ReplayResult pairs the per-tick provenance log with its aggregated summary.
type ReplayResult struct {
	Decisions []Decision `json:"decisions"`
	Summary   Summary    `json:"summary"`
}

// Replay runs trace against plan from the static baseline without mutating
// plan, rejecting non-monotonic ticks and verifying Claim2Core invariants on
// every decision.
func (rules Rules) Replay(plan *policy.ExecutionPlan, role string, trace []Tick) ([]Decision, error) {
	var beforeFP string
	if plan != nil {
		beforeFP = plan.Fingerprint()
	}
	decisions := make([]Decision, 0, len(trace))
	var prev Decision
	for i, tick := range trace {
		if i > 0 && tick.At.Before(prev.Tick.At) {
			return nil, fmt.Errorf("tick %d precedes previous tick", i)
		}
		prev = rules.Step(plan, role, prev, tick)
		decisions = append(decisions, prev)
	}
	if plan != nil && plan.Fingerprint() != beforeFP {
		return nil, errors.New("execution plan mutated during replay")
	}
	if err := VerifyInvariants(plan, role, decisions); err != nil {
		return nil, err
	}
	return decisions, nil
}

// VerifyInvariants checks that every decision in decisions respects Claim2Core
// bounds, boost TTL, provenance and fail-closed invariants (I1, I2, I8, I9).
func VerifyInvariants(plan *policy.ExecutionPlan, roleName string, decisions []Decision) error {
	if plan == nil {
		for i, d := range decisions {
			if d.Rule != RuleInactive || d.After != (Params{}) {
				return fmt.Errorf("tick %d: nil plan must be inactive with zero params, got rule=%q after=%+v", i, d.Rule, d.After)
			}
		}
		return nil
	}

	wantPolicy := plan.PolicyNamespace + "/" + plan.PolicyName
	wantFP := plan.Fingerprint()
	role, found := findRole(plan, roleName)
	base := Params{Priority: role.Priority, TimeSlice: time.Duration(role.TimeSliceNs)}

	for i, d := range decisions {
		if d.Policy != wantPolicy || d.Generation != plan.PolicyGeneration || d.PodUID != string(plan.PodUID) || d.Fingerprint != wantFP || d.Role != roleName {
			return fmt.Errorf("tick %d: provenance mismatch for %s/%s", i, wantPolicy, roleName)
		}
		if !found || !roleAuthorized(plan, role, d.Tick.At) {
			if d.Rule != RuleInactive || d.After != (Params{}) {
				return fmt.Errorf("tick %d: unauthorized plan/TTL must be inactive with zero params, got rule=%q after=%+v", i, d.Rule, d.After)
			}
			continue
		}
		if d.Rule == RuleInactive {
			if d.After != (Params{}) {
				return fmt.Errorf("tick %d: inactive decision has non-zero params %+v", i, d.After)
			}
			continue
		}
		if role.Bounds == nil || !role.Bounds.ValidFor(base.Priority, base.TimeSlice) {
			if d.Rule != RuleStatic || d.After != base {
				return fmt.Errorf("tick %d: role without valid bounds must stay static %+v, got rule=%q after=%+v", i, base, d.Rule, d.After)
			}
			continue
		}
		if !role.Bounds.Contains(d.After.Priority, d.After.TimeSlice) {
			return fmt.Errorf("tick %d: params %+v outside controller bounds %+v", i, d.After, *role.Bounds)
		}
		if !d.Rules.valid() || !validSignal(d.Tick.Signals, plan.CompiledAt, d.Tick.At, d.Rules.MaxAge) {
			if d.Rule != RuleStatic || d.After != base {
				return fmt.Errorf("tick %d: invalid/stale signal must fail closed to static %+v, got rule=%q after=%+v", i, base, d.Rule, d.After)
			}
			continue
		}
		switch d.Rule {
		case RuleBackgroundStarved:
			if policy.PriorityStronger(d.After.Priority, d.Before.Priority) || d.After.TimeSlice > d.Before.TimeSlice {
				return fmt.Errorf("tick %d: %s strengthened params from %+v to %+v", i, d.Rule, d.Before, d.After)
			}
		case RuleUnsafeToPreempt:
			if policy.PriorityStronger(d.After.Priority, d.Before.Priority) || policy.PriorityStronger(d.After.Priority, base.Priority) ||
				d.After.TimeSlice > d.Before.TimeSlice || d.After.TimeSlice > base.TimeSlice {
				return fmt.Errorf("tick %d: %s strengthened params beyond baseline %+v (before=%+v after=%+v)", i, d.Rule, base, d.Before, d.After)
			}
		case RuleDeviceFeederStarved, RuleRuntimeSLOPressure:
			if policy.PriorityWeaker(d.After.Priority, d.Before.Priority) || d.After.TimeSlice < d.Before.TimeSlice {
				return fmt.Errorf("tick %d: %s weakened params from %+v to %+v", i, d.Rule, d.Before, d.After)
			}
		}
	}
	return nil
}

// Summarize aggregates decision counts and parameter ranges across a replay.
func Summarize(decisions []Decision) Summary {
	s := Summary{
		Ticks:      len(decisions),
		RuleCounts: make(map[string]int),
	}
	for _, d := range decisions {
		s.RuleCounts[d.Rule]++
		if d.Clamped {
			s.Clamped++
		}
		if d.Rule == RuleInactive {
			s.InactiveTicks++
			continue
		}
		if s.ActiveTicks == 0 {
			s.MinPriority, s.MaxPriority = d.After.Priority, d.After.Priority
			s.MinTimeSlice, s.MaxTimeSlice = d.After.TimeSlice, d.After.TimeSlice
		} else {
			s.MinPriority = min(s.MinPriority, d.After.Priority)
			s.MaxPriority = max(s.MaxPriority, d.After.Priority)
			s.MinTimeSlice = min(s.MinTimeSlice, d.After.TimeSlice)
			s.MaxTimeSlice = max(s.MaxTimeSlice, d.After.TimeSlice)
		}
		s.ActiveTicks++
		if d.After != d.Before {
			s.Adjustments++
		}
	}
	return s
}

// Compare replays the same trace across named Rules configurations for offline
// what-if evaluation.
func Compare(plan *policy.ExecutionPlan, role string, trace []Tick, scenarios map[string]Rules) (map[string]ReplayResult, error) {
	names := make([]string, 0, len(scenarios))
	for name := range scenarios {
		names = append(names, name)
	}
	sort.Strings(names)

	results := make(map[string]ReplayResult, len(names))
	for _, name := range names {
		decisions, err := scenarios[name].Replay(plan, role, trace)
		if err != nil {
			return nil, fmt.Errorf("scenario %q: %w", name, err)
		}
		results[name] = ReplayResult{
			Decisions: decisions,
			Summary:   Summarize(decisions),
		}
	}
	return results, nil
}
