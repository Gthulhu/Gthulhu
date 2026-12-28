// Package controller implements Claim2Core Phase 6's bounded closed-loop
// runtime controller (see docs/claim2core.md and issue #180).
//
// Like package executionpolicy, this package is pure Go: it does not talk to
// Kubernetes, /proc or BPF maps. Callers supply an immutable ExecutionPlan and
// timestamped runtime signals, and receive bounded per-role parameter overrides
// with provenance records suitable for offline replay.
package controller

import (
	"math"
	"time"

	policy "github.com/Gthulhu/api/pkg/executionpolicy"
)

// Rule names recorded on Decision.Rule for provenance and replay.
const (
	RuleInactive            = "inactive"
	RuleStatic              = "static"
	RuleDuplicate           = "duplicate"
	RuleBackgroundStarved   = "background_starved"
	RuleUnsafeToPreempt     = "unsafe_to_preempt"
	RuleCooldown            = "cooldown"
	RuleDeviceFeederStarved = "device_feeder_starved"
	RuleRuntimeSLOPressure  = "runtime_slo_pressure"
	RuleRecover             = "recover"
	RuleSteady              = "steady"
)

const (
	defaultPriorityStep  = 1
	defaultTimeSliceStep = time.Millisecond
)

// Tick is one timestamped controller evaluation input.
type Tick struct {
	At      time.Time `json:"at"`
	Signals *Signals  `json:"signals,omitempty"`
}

// Rules configures the bounded deterministic rule evaluator.
type Rules struct {
	WaitBudget       time.Duration `json:"waitBudgetNs"`
	BackgroundBudget time.Duration `json:"backgroundBudgetNs"`
	MaxAge           time.Duration `json:"maxAgeNs"`
	Cooldown         time.Duration `json:"cooldownNs"`
	// PriorityStep and TimeSliceStep control per-adjustment step sizes.
	// Zero defaults to 1 priority level and 1ms; negative values fail closed.
	PriorityStep  int           `json:"priorityStep,omitempty"`
	TimeSliceStep time.Duration `json:"timeSliceStepNs,omitempty"`
}

func (r Rules) valid() bool {
	return r.WaitBudget > 0 && r.BackgroundBudget > 0 && r.MaxAge > 0 &&
		r.Cooldown >= 0 && r.PriorityStep >= 0 && r.TimeSliceStep >= 0
}

func (r Rules) priorityStep() int {
	if r.PriorityStep == 0 {
		return defaultPriorityStep
	}
	return r.PriorityStep
}

func (r Rules) timeSliceStep() time.Duration {
	if r.TimeSliceStep == 0 {
		return defaultTimeSliceStep
	}
	return r.TimeSliceStep
}

// Params is one role's effective scheduling parameters.
type Params struct {
	Priority  int           `json:"priority"`
	TimeSlice time.Duration `json:"timeSliceNs"`
}

// Decision records one controller evaluation with full plan, signal and rule
// provenance so any adjustment can be audited and replayed offline.
type Decision struct {
	Policy      string                   `json:"policy"`
	Generation  int64                    `json:"generation"`
	PodUID      string                   `json:"podUID"`
	Fingerprint string                   `json:"fingerprint"`
	Role        string                   `json:"role"`
	Claims      []policy.ClaimProvenance `json:"claims,omitempty"`
	Bounds      *policy.ControllerBounds `json:"controllerBounds,omitempty"`
	ExpiresAt   *time.Time               `json:"expiresAt,omitempty"`
	Tick        Tick                     `json:"tick"`
	Rules       Rules                    `json:"rules"`
	Rule        string                   `json:"rule"`
	Before      Params                   `json:"before"`
	After       Params                   `json:"after"`
	ChangedAt   time.Time                `json:"changedAt,omitempty"`
	Clamped     bool                     `json:"clamped,omitempty"`
}

// Step evaluates one role against tick without mutating plan.
//
// It returns zero Params (RuleInactive) whenever the plan cannot authorize a
// boost (nil or non-Ready plan, unknown or non-boosting role, invalid or
// expired boost TTL). Missing, stale, out-of-order or malformed telemetry
// withdraws only the dynamic override and falls back to the static plan
// (RuleStatic, invariant I9).
func (rules Rules) Step(plan *policy.ExecutionPlan, roleName string, prev Decision, tick Tick) Decision {
	d := Decision{
		Role:  roleName,
		Tick:  cloneTick(tick),
		Rules: rules,
		Rule:  RuleInactive,
	}
	if plan == nil {
		return d
	}
	d.Policy = plan.PolicyNamespace + "/" + plan.PolicyName
	d.Generation = plan.PolicyGeneration
	d.PodUID = string(plan.PodUID)
	d.Fingerprint = plan.Fingerprint()
	d.Claims = cloneClaims(plan.Claims)

	role, found := findRole(plan, roleName)
	if !found {
		return d
	}
	d.Bounds = clonePtr(role.Bounds)
	d.ExpiresAt = clonePtr(role.BoostExpiresAt)

	if !roleAuthorized(plan, role, tick.At) {
		return d
	}

	base := Params{Priority: role.Priority, TimeSlice: time.Duration(role.TimeSliceNs)}
	d.Before, d.After, d.Rule = base, base, RuleStatic

	bounds := role.Bounds
	if bounds == nil || !bounds.ValidFor(base.Priority, base.TimeSlice) {
		return d
	}
	signal := d.Tick.Signals
	if !rules.valid() || !validSignal(signal, plan.CompiledAt, tick.At, rules.MaxAge) {
		return d
	}

	if prev.Fingerprint == d.Fingerprint &&
		prev.Role == roleName &&
		prev.Rules == rules &&
		prev.ExpiresAt != nil && prev.ExpiresAt.Equal(*d.ExpiresAt) &&
		prev.Tick.Signals != nil &&
		!prev.Tick.At.After(tick.At) &&
		tick.At.Sub(prev.Tick.Signals.ObservedAt) <= rules.MaxAge &&
		bounds.Contains(prev.After.Priority, prev.After.TimeSlice) &&
		prev.Rule != RuleInactive {
		if signal.ObservedAt.Before(prev.Tick.Signals.ObservedAt) {
			// Regressed observation timestamp: fail closed to static baseline (I9).
			return d
		}
		d.Before, d.ChangedAt = prev.After, prev.ChangedAt
		if signal.ObservedAt.Equal(prev.Tick.Signals.ObservedAt) {
			d.After, d.Rule = d.Before, RuleDuplicate
			return d
		}
	}

	pStep, sStep := rules.priorityStep(), rules.timeSliceStep()
	next := d.Before
	var clamped bool
	switch {
	case signal.BackgroundWaitPerRun > rules.BackgroundBudget:
		// Safety back-off bypasses cooldown so background starvation is relieved promptly.
		// Weakening moves positive priorities up toward MaxPriority (and then 0 if AllowDeboost).
		d.Rule = RuleBackgroundStarved
		var pClamped, sClamped bool
		next.Priority, pClamped = stepPriority(d.Before.Priority, -pStep, *bounds)
		next.TimeSlice, sClamped = clampTimeSlice(d.Before.TimeSlice-sStep, *bounds)
		clamped = pClamped || sClamped
	case !signal.SafeToPreempt:
		// Preemption guard bypasses cooldown and caps any dynamic boost to static baseline
		// without strengthening a role that already backed off.
		d.Rule = RuleUnsafeToPreempt
		next.Priority = weakerPriority(d.Before.Priority, base.Priority)
		next.TimeSlice = min(d.Before.TimeSlice, base.TimeSlice)
	case !d.ChangedAt.IsZero() && tick.At.Sub(d.ChangedAt) < rules.Cooldown:
		d.Rule = RuleCooldown
	case signal.DeviceFeederStarved:
		d.Rule = RuleDeviceFeederStarved
		var pClamped, sClamped bool
		next.Priority, pClamped = stepPriority(d.Before.Priority, pStep, *bounds)
		next.TimeSlice, sClamped = clampTimeSlice(d.Before.TimeSlice+sStep, *bounds)
		clamped = pClamped || sClamped
	case signal.WaitPerRun > rules.WaitBudget:
		d.Rule = RuleRuntimeSLOPressure
		var pClamped, sClamped bool
		next.Priority, pClamped = stepPriority(d.Before.Priority, pStep, *bounds)
		next.TimeSlice, sClamped = clampTimeSlice(d.Before.TimeSlice+sStep, *bounds)
		clamped = pClamped || sClamped
	case d.Before != base:
		d.Rule, next = RuleRecover, base
	default:
		d.Rule, next = RuleSteady, base
	}

	d.After = next
	d.Clamped = clamped
	if d.After != d.Before {
		d.ChangedAt = tick.At
	}
	return d
}

func roleAuthorized(plan *policy.ExecutionPlan, role policy.RolePlan, at time.Time) bool {
	ttl := time.Duration(role.BoostDurationNs)
	return plan.State == policy.PlanReady &&
		role.Priority > 0 && role.Priority <= policy.MaxClassPriority &&
		role.TimeSliceNs > 0 && role.TimeSliceNs <= int64(policy.MaxClassTimeSlice) &&
		ttl > 0 && ttl <= policy.MaxBoostDurationLimit &&
		!at.Before(plan.CompiledAt) &&
		role.BoostExpiresAt != nil && at.Before(*role.BoostExpiresAt) &&
		!role.BoostExpiresAt.After(plan.CompiledAt.Add(ttl))
}

func findRole(plan *policy.ExecutionPlan, roleName string) (policy.RolePlan, bool) {
	for _, r := range plan.Roles {
		if r.Name == roleName {
			return r, true
		}
	}
	return policy.RolePlan{}, false
}

func validSignal(s *Signals, compiledAt, tickAt time.Time, maxAge time.Duration) bool {
	if s == nil || s.ObservedAt.IsZero() || s.Window <= 0 || s.Window > maxAge {
		return false
	}
	if s.RoleRuns < 0 || s.BackgroundRuns < 0 || s.WaitPerRun < 0 || s.BackgroundWaitPerRun < 0 ||
		math.IsNaN(s.FeederWaitRatio) || s.FeederWaitRatio < 0 || s.FeederWaitRatio > 1 {
		return false
	}
	return !s.ObservedAt.Before(compiledAt) && !s.ObservedAt.After(tickAt) && tickAt.Sub(s.ObservedAt) <= maxAge
}

// stepPriority moves cur by delta strength steps within b's ordered ladder:
// [0 (if AllowDeboost), MaxPriority, MaxPriority-1, ..., MinPriority].
// Positive delta strengthens (toward MinPriority); negative delta weakens
// (toward MaxPriority, and then 0 when AllowDeboost is set).
func stepPriority(cur, delta int, b policy.ControllerBounds) (int, bool) {
	maxRank := b.MaxPriority - b.MinPriority
	if b.AllowDeboost {
		maxRank++
	}
	target := priorityRank(cur, b) + delta
	clamped := target < 0 || target > maxRank
	if target < 0 {
		target = 0
	} else if target > maxRank {
		target = maxRank
	}
	return priorityFromRank(target, b), clamped
}

func priorityRank(p int, b policy.ControllerBounds) int {
	if p == 0 {
		return 0
	}
	r := b.MaxPriority - p
	if b.AllowDeboost {
		r++
	}
	return r
}

func priorityFromRank(r int, b policy.ControllerBounds) int {
	if b.AllowDeboost {
		if r == 0 {
			return 0
		}
		return b.MaxPriority - (r - 1)
	}
	return b.MaxPriority - r
}

func weakerPriority(a, b int) int {
	if policy.PriorityWeaker(a, b) {
		return a
	}
	return b
}

func clampTimeSlice(slice time.Duration, b policy.ControllerBounds) (time.Duration, bool) {
	minS := max(time.Nanosecond, b.MinTimeSlice)
	maxS := min(b.MaxTimeSlice, policy.MaxClassTimeSlice)
	clamped := max(minS, min(slice, maxS))
	return clamped, clamped != slice
}

func cloneTick(t Tick) Tick {
	return Tick{At: t.At, Signals: clonePtr(t.Signals)}
}

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

func cloneClaims(claims []policy.ClaimProvenance) []policy.ClaimProvenance {
	if claims == nil {
		return nil
	}
	out := make([]policy.ClaimProvenance, len(claims))
	for i, c := range claims {
		if c.NUMANodes != nil {
			c.NUMANodes = append([]int(nil), c.NUMANodes...)
		}
		out[i] = c
	}
	return out
}
