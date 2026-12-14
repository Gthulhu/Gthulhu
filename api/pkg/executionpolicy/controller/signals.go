package controller

import (
	"math"
	"time"
)

// SchedDelta holds per-role scheduling counters aggregated over one observation
// window, matching /proc/<pid>/schedstat and domain.TaskSchedMetrics.
type SchedDelta struct {
	WaitTimeNs int64 `json:"waitTimeNs"`
	CPUTimeNs  int64 `json:"cpuTimeNs"`
	RunCount   int64 `json:"runCount"`
}

func (d SchedDelta) valid() bool {
	return d.WaitTimeNs >= 0 && d.CPUTimeNs >= 0 && d.RunCount >= 0
}

// WaitPerRun returns the mean runqueue wait per dispatch (WaitTimeNs / RunCount).
func (d SchedDelta) WaitPerRun() (time.Duration, bool) {
	if !d.valid() || d.RunCount == 0 {
		return 0, false
	}
	return time.Duration(d.WaitTimeNs / d.RunCount), true
}

// WaitRatio returns the runqueue wait share WaitTimeNs / (WaitTimeNs + CPUTimeNs).
func (d SchedDelta) WaitRatio() (float64, bool) {
	if !d.valid() {
		return 0, false
	}
	total := float64(d.WaitTimeNs) + float64(d.CPUTimeNs)
	if total <= 0 {
		return 0, false
	}
	return float64(d.WaitTimeNs) / total, true
}

// Observation holds raw node-local counters over (ObservedAt-Window, ObservedAt].
type Observation struct {
	ObservedAt         time.Time     `json:"observedAt"`
	Window             time.Duration `json:"windowNs"`
	Role               SchedDelta    `json:"role"`
	Background         SchedDelta    `json:"background"`
	SchedulerCongested bool          `json:"schedulerCongested,omitempty"`
}

// MeasureConfig defines the thresholds used to turn raw scheduling deltas into
// bounded controller signals.
type MeasureConfig struct {
	// BackgroundBudget is the maximum background runqueue wait per dispatch for
	// which preemption is considered safe.
	BackgroundBudget time.Duration `json:"backgroundBudgetNs"`
	// FeederWaitRatioBudget is the runqueue wait share in (0, 1] above which a
	// device-facing role is marked device_feeder_starved.
	FeederWaitRatioBudget float64 `json:"feederWaitRatioBudget"`
}

// Signals is the normalized controller input over (ObservedAt-Window, ObservedAt].
// WaitPerRun and BackgroundWaitPerRun are mean runqueue wait per dispatch, not
// wakeup percentiles. RoleRuns and BackgroundRuns distinguish a measured zero
// wait from an unobserved window. A nil *Signals in a Tick means telemetry is
// missing.
type Signals struct {
	ObservedAt           time.Time     `json:"observedAt"`
	Window               time.Duration `json:"windowNs"`
	RoleRuns             int64         `json:"roleRuns,omitempty"`
	WaitPerRun           time.Duration `json:"waitPerRunNs"`
	FeederWaitRatio      float64       `json:"feederWaitRatio,omitempty"`
	BackgroundRuns       int64         `json:"backgroundRuns,omitempty"`
	BackgroundWaitPerRun time.Duration `json:"backgroundWaitPerRunNs"`
	DeviceFeederStarved  bool          `json:"deviceFeederStarved"`
	SafeToPreempt        bool          `json:"safeToPreempt"`
}

// Measure derives normalized controller signals from raw per-role scheduling
// deltas. It fails closed (I9): when the observation or config is malformed, or
// the controlled role had zero dispatches (Role.RunCount == 0), it returns
// false so callers supply a nil sample; when no background dispatches were
// observed (Background.RunCount == 0), SafeToPreempt is false.
func Measure(obs Observation, cfg MeasureConfig) (Signals, bool) {
	if obs.ObservedAt.IsZero() || obs.Window <= 0 || !obs.Role.valid() || !obs.Background.valid() {
		return Signals{}, false
	}
	if cfg.BackgroundBudget <= 0 || math.IsNaN(cfg.FeederWaitRatioBudget) || cfg.FeederWaitRatioBudget <= 0 || cfg.FeederWaitRatioBudget > 1 {
		return Signals{}, false
	}
	waitPerRun, roleOK := obs.Role.WaitPerRun()
	if !roleOK {
		return Signals{}, false
	}
	feederRatio, ratioOK := obs.Role.WaitRatio()
	bgWaitPerRun, bgOK := obs.Background.WaitPerRun()
	return Signals{
		ObservedAt:           obs.ObservedAt,
		Window:               obs.Window,
		RoleRuns:             obs.Role.RunCount,
		WaitPerRun:           waitPerRun,
		FeederWaitRatio:      feederRatio,
		BackgroundRuns:       obs.Background.RunCount,
		BackgroundWaitPerRun: bgWaitPerRun,
		DeviceFeederStarved:  ratioOK && feederRatio > cfg.FeederWaitRatioBudget,
		SafeToPreempt:        bgOK && !obs.SchedulerCongested && bgWaitPerRun <= cfg.BackgroundBudget,
	}, true
}
