package service

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Gthulhu/api/decisionmaker/domain"
	"github.com/Gthulhu/api/pkg/executionpolicy"
	"github.com/Gthulhu/api/pkg/executionpolicy/controller"
	"github.com/prometheus/client_golang/prometheus"
)

const maxControllerDecisions = 512

// RuntimeControllerConfig configures Decision Maker's Claim2Core Phase 6
// bounded runtime controller. Nil Classes defaults to
// executionpolicy.DefaultClasses(). Zero Rules leaves compiled plans static.
type RuntimeControllerConfig struct {
	Classes executionpolicy.ClassTable
	Rules   controller.Rules
	Measure controller.MeasureConfig
}

// TaskSchedStatReader reads cumulative scheduling counters for one task
// instance (TGID, TID, StartTime) from node-local telemetry (e.g. /proc).
type TaskSchedStatReader func(tgid, tid int, startTime uint64) (controller.SchedDelta, bool)

var runtimeControllerDecisions = prometheus.NewCounterVec(prometheus.CounterOpts{
	Name: "gthulhu_runtime_controller_decisions_total",
	Help: "Bounded runtime controller evaluations on Decision Maker, by rule and clamped state.",
}, []string{"rule", "clamped"})

type controllerRoleKey struct {
	planKey string
	role    string
}

type taskStatKey struct {
	tid       int
	startTime uint64
}

type taskStatSample struct {
	at    time.Time
	stats controller.SchedDelta
}

// executionPlanController holds in-memory Phase 6 controller config, per-role
// state, cumulative counter baselines and recent provenance records. Guarded
// by executionPlanStore.mu; never persisted across restarts (I7).
type executionPlanController struct {
	classes          executionpolicy.ClassTable
	rules            controller.Rules
	measure          controller.MeasureConfig
	prevDecisions    map[controllerRoleKey]controller.Decision
	prevTaskStats    map[taskStatKey]taskStatSample
	prevCongested    uint64
	hasPrevCongested bool
	decisions        []controller.Decision
}

func (c *executionPlanController) activeClasses() executionpolicy.ClassTable {
	if c.classes == nil {
		return executionpolicy.DefaultClasses()
	}
	return c.classes
}

func (c *executionPlanController) enabled() bool {
	return c.rules != (controller.Rules{})
}

func cloneClassTable(in executionpolicy.ClassTable) executionpolicy.ClassTable {
	if in == nil {
		return nil
	}
	out := make(executionpolicy.ClassTable, len(in))
	for k, v := range in {
		if v.MinPriority != nil {
			p := *v.MinPriority
			v.MinPriority = &p
		}
		if v.MaxPriority != nil {
			p := *v.MaxPriority
			v.MaxPriority = &p
		}
		if v.MinTimeSlice != nil {
			d := *v.MinTimeSlice
			v.MinTimeSlice = &d
		}
		if v.MaxTimeSlice != nil {
			d := *v.MaxTimeSlice
			v.MaxTimeSlice = &d
		}
		out[k] = v
	}
	return out
}

// ConfigureRuntimeController sets the node's admin class table and Phase 6
// runtime controller rules/measurement thresholds. Invalid class tables are
// rejected without changing active configuration.
func (svc *Service) ConfigureRuntimeController(cfg RuntimeControllerConfig) error {
	if cfg.Classes != nil {
		if err := executionpolicy.ValidateClassTable(cfg.Classes); err != nil {
			return fmt.Errorf("invalid class table: %w", err)
		}
	}
	s := &svc.executionPlans
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ctrl.classes = cloneClassTable(cfg.Classes)
	s.ctrl.rules = cfg.Rules
	s.ctrl.measure = cfg.Measure
	s.ctrl.prevDecisions = nil
	s.ctrl.prevTaskStats = nil
	s.ctrl.hasPrevCongested = false
	// Recompile cached plans against the updated class table so new bounds
	// take effect and requirePreview re-checks the new Fingerprint().
	// generations and boosts are kept intact (I5, boost budget).
	s.plans = nil
	return nil
}

// ControllerDecisions returns copies of recent Phase 6 controller decisions,
// oldest first, so operators can inspect or replay them offline. Always
// returns a non-nil slice so JSON encodes as [] rather than null.
func (svc *Service) ControllerDecisions() []controller.Decision {
	s := &svc.executionPlans
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]controller.Decision, len(s.ctrl.decisions))
	copy(out, s.ctrl.decisions)
	return out
}

func (svc *Service) executionClasses() executionpolicy.ClassTable {
	s := &svc.executionPlans
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneClassTable(s.ctrl.activeClasses())
}

func (svc *Service) schedStatReader() TaskSchedStatReader {
	if svc.taskSchedStatReader != nil {
		return svc.taskSchedStatReader
	}
	return readProcTaskSchedStat(procDir)
}

func (svc *Service) metricSnapshot() *domain.MetricSet {
	if svc.metricCollector == nil {
		return nil
	}
	return svc.metricCollector.Snapshot()
}

// evaluateController evaluates the bounded runtime controller for every active,
// preview-approved Ready plan without mutating any ExecutionPlan. Returns
// per-plan, per-role decisions keyed by planKey -> roleName.
func (s *executionPlanStore) evaluateController(
	plans []*executionpolicy.ExecutionPlan,
	now time.Time,
	readStat TaskSchedStatReader,
	metricSet *domain.MetricSet,
) map[string]map[string]controller.Decision {
	c := &s.ctrl
	if !c.enabled() {
		return nil
	}

	congested := metricSet != nil && c.hasPrevCongested && metricSet.NrSchedCongested > c.prevCongested
	nextStats := make(map[taskStatKey]taskStatSample)
	overrides := make(map[string]map[string]controller.Decision)

	for _, plan := range plans {
		if plan.State != executionpolicy.PlanReady {
			continue
		}
		if plan.RequirePreview && !s.wasPreviewed(plan.Fingerprint()) {
			continue
		}
		pk := planKey(plan.PolicyNamespace, plan.PolicyName, plan.PodUID)

		// Collect current counters and per-task deltas keyed by (TID, StartTime)
		// so a reused TID never inherits an older task's baseline (I3).
		roleDeltas := make(map[string]controller.SchedDelta)
		var bgDelta controller.SchedDelta
		var window time.Duration
		hasWindow := false

		for _, a := range plan.Assignments {
			tk := taskStatKey{tid: a.TID, startTime: a.StartTime}
			cur, sampled := nextStats[tk]
			if !sampled && readStat != nil {
				if raw, ok := readStat(a.TGID, a.TID, a.StartTime); ok {
					cur = taskStatSample{at: now, stats: raw}
					nextStats[tk] = cur
					sampled = true
				}
			}
			if !sampled {
				continue
			}
			prev, hadPrev := c.prevTaskStats[tk]
			if !hadPrev || !now.After(prev.at) {
				continue
			}
			delta, ok := diffSchedDelta(prev.stats, cur.stats)
			if !ok {
				continue
			}
			if !hasWindow {
				window = now.Sub(prev.at)
				hasWindow = true
			}
			rd := roleDeltas[a.Role]
			rd.WaitTimeNs += delta.WaitTimeNs
			rd.CPUTimeNs += delta.CPUTimeNs
			rd.RunCount += delta.RunCount
			roleDeltas[a.Role] = rd

			if a.ExecutionClass == executionpolicy.ClassBackground {
				bgDelta.WaitTimeNs += delta.WaitTimeNs
				bgDelta.CPUTimeNs += delta.CPUTimeNs
				bgDelta.RunCount += delta.RunCount
			}
		}

		if c.prevDecisions == nil {
			c.prevDecisions = make(map[controllerRoleKey]controller.Decision)
		}
		planOverrides := make(map[string]controller.Decision)
		for _, role := range plan.Roles {
			if role.Priority <= 0 {
				continue
			}
			tick := controller.Tick{At: now}
			if hasWindow {
				obs := controller.Observation{
					ObservedAt:         now,
					Window:             window,
					Role:               roleDeltas[role.Name],
					Background:         bgDelta,
					SchedulerCongested: congested,
				}
				if sig, ok := controller.Measure(obs, c.measure); ok {
					tick.Signals = &sig
				}
			}
			rk := controllerRoleKey{planKey: pk, role: role.Name}
			dec := c.rules.Step(plan, role.Name, c.prevDecisions[rk], tick)
			c.prevDecisions[rk] = dec
			c.recordDecision(dec)
			planOverrides[role.Name] = dec
		}
		overrides[pk] = planOverrides
	}

	c.prevTaskStats = nextStats
	if metricSet != nil {
		c.prevCongested = metricSet.NrSchedCongested
		c.hasPrevCongested = true
	}
	for rk := range c.prevDecisions {
		if _, live := s.plans[rk.planKey]; !live {
			delete(c.prevDecisions, rk)
		}
	}
	return overrides
}

func (c *executionPlanController) recordDecision(dec controller.Decision) {
	c.decisions = append(c.decisions, dec)
	if len(c.decisions) > maxControllerDecisions {
		excess := len(c.decisions) - maxControllerDecisions
		copy(c.decisions, c.decisions[excess:])
		clear(c.decisions[maxControllerDecisions:])
		c.decisions = c.decisions[:maxControllerDecisions]
	}
	runtimeControllerDecisions.WithLabelValues(dec.Rule, strconv.FormatBool(dec.Clamped)).Inc()
}

func diffSchedDelta(prev, cur controller.SchedDelta) (controller.SchedDelta, bool) {
	if cur.WaitTimeNs < prev.WaitTimeNs || cur.CPUTimeNs < prev.CPUTimeNs || cur.RunCount < prev.RunCount {
		return controller.SchedDelta{}, false
	}
	return controller.SchedDelta{
		WaitTimeNs: cur.WaitTimeNs - prev.WaitTimeNs,
		CPUTimeNs:  cur.CPUTimeNs - prev.CPUTimeNs,
		RunCount:   cur.RunCount - prev.RunCount,
	}, true
}

// readProcTaskSchedStat reads cumulative /proc/<tgid>/task/<tid>/schedstat
// counters ("cpu_time_ns wait_time_ns run_count") using only node-local procfs
// (I10). When startTime > 0, it verifies /proc/<tgid>/task/<tid>/stat field 22
// before and after reading schedstat so a reused TID does not feed another
// task's counters (I3). Returns false on mismatch or unreadable files.
func readProcTaskSchedStat(rootDir string) TaskSchedStatReader {
	if rootDir == "" {
		rootDir = procDir
	}
	return func(tgid, tid int, startTime uint64) (controller.SchedDelta, bool) {
		taskDir := fmt.Sprintf("%s/%d/task/%d", rootDir, tgid, tid)
		if startTime > 0 && !taskStartTimeMatches(taskDir, startTime) {
			return controller.SchedDelta{}, false
		}
		data, err := os.ReadFile(taskDir + "/schedstat")
		if err != nil {
			return controller.SchedDelta{}, false
		}
		if startTime > 0 && !taskStartTimeMatches(taskDir, startTime) {
			return controller.SchedDelta{}, false
		}
		fields := strings.Fields(string(data))
		if len(fields) < 3 {
			return controller.SchedDelta{}, false
		}
		cpuNs, err1 := strconv.ParseInt(fields[0], 10, 64)
		waitNs, err2 := strconv.ParseInt(fields[1], 10, 64)
		runs, err3 := strconv.ParseInt(fields[2], 10, 64)
		if err1 != nil || err2 != nil || err3 != nil || cpuNs < 0 || waitNs < 0 || runs < 0 {
			return controller.SchedDelta{}, false
		}
		return controller.SchedDelta{
			CPUTimeNs:  cpuNs,
			WaitTimeNs: waitNs,
			RunCount:   runs,
		}, true
	}
}

func taskStartTimeMatches(taskDir string, want uint64) bool {
	raw, err := os.ReadFile(taskDir + "/stat")
	if err != nil {
		return false
	}
	parsed, err := parseTaskStat(raw)
	return err == nil && parsed.startTime == want
}
