package service

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Gthulhu/api/decisionmaker/domain"
	"github.com/Gthulhu/api/pkg/executionpolicy"
	"github.com/Gthulhu/api/pkg/executionpolicy/controller"
	"github.com/Gthulhu/api/pkg/logger"
	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/types"
)

// maxPreviewedPlans bounds the set of plan fingerprints remembered as
// previewed; the oldest are forgotten first.
const maxPreviewedPlans = 4096

// executionPlanStore keeps the node's desired DRAExecutionPolicies (pushed
// by the Manager), the plans compiled from them, and which plan
// fingerprints have been exposed through preview.
type executionPlanStore struct {
	mu        sync.Mutex
	policies  *executionpolicy.NodePolicySet
	plans     map[string]*executionpolicy.ExecutionPlan // key: policy/pod
	previewed map[string]struct{}
	order     []string // previewed fingerprints, oldest first

	// generations is the highest generation seen per policy; it survives
	// plan eviction so an older generation can never be applied later.
	generations map[string]int64
	// boosts keeps each plan's boost deadlines across recompiles of the
	// same policy generation and allocation, so a recompile (e.g. after a
	// temporary fallback) never grants a fresh boost.
	boosts map[string]boostBudget
	// Release tracking (invariant I2): what was published last cycle, why
	// plans stopped producing strategies, and recent removals.
	emitted    map[int]emittedStrategy
	keyReasons map[string]releaseReason
	tidReasons map[int]releaseReason
	removals   []domain.StrategyRemoval

	// Phase 6 bounded closed-loop runtime controller state.
	ctrl executionPlanController
}

type emittedStrategy struct {
	startTime uint64
	key       string
	match     *domain.ExecutionPlanMatch
}

type releaseReason struct {
	reason string
	detail string
	at     time.Time
}

// strategyRemovalTTL is how long a removal stays in the strategies response,
// several scheduler polls, so a missed poll cannot lose the reason.
const strategyRemovalTTL = 2 * time.Minute

var executionPlanReleases = prometheus.NewCounterVec(prometheus.CounterOpts{
	Name: "gthulhu_execution_plan_strategy_removals_total",
	Help: "Plan-derived scheduling strategies withdrawn by the Decision Maker, by reason.",
}, []string{"reason"})

// RecentStrategyRemovals returns the plan-derived strategies withdrawn in the
// last strategyRemovalTTL, oldest first.
func (svc *Service) RecentStrategyRemovals(now time.Time) []domain.StrategyRemoval {
	s := &svc.executionPlans
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneRemovals(now)
	return append([]domain.StrategyRemoval(nil), s.removals...)
}

func (s *executionPlanStore) pruneRemovals(now time.Time) {
	kept := s.removals[:0]
	for _, r := range s.removals {
		if now.Sub(r.RecordedAt) <= strategyRemovalTTL {
			kept = append(kept, r)
		}
	}
	s.removals = kept
}

func (s *executionPlanStore) setKeyReason(key, reason, detail string, at time.Time) {
	if s.keyReasons == nil {
		s.keyReasons = make(map[string]releaseReason)
	}
	if _, ok := s.keyReasons[key]; !ok {
		s.keyReasons[key] = releaseReason{reason: reason, detail: detail, at: at}
	}
}

func (s *executionPlanStore) setTIDReason(tid int, reason, detail string, at time.Time) {
	if s.tidReasons == nil {
		s.tidReasons = make(map[int]releaseReason)
	}
	if _, ok := s.tidReasons[tid]; !ok {
		s.tidReasons[tid] = releaseReason{reason: reason, detail: detail, at: at}
	}
}

func planKey(namespace, name string, pod types.UID) string {
	return namespace + "/" + name + "/" + string(pod)
}

func (s *executionPlanStore) markPreviewed(fingerprint string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.previewed == nil {
		s.previewed = make(map[string]struct{})
	}
	if _, ok := s.previewed[fingerprint]; ok {
		return
	}
	s.previewed[fingerprint] = struct{}{}
	s.order = append(s.order, fingerprint)
	if len(s.order) > maxPreviewedPlans {
		delete(s.previewed, s.order[0])
		s.order = s.order[1:]
	}
}

func (s *executionPlanStore) wasPreviewed(fingerprint string) bool {
	_, ok := s.previewed[fingerprint]
	return ok
}

// SetExecutionPolicies replaces the node's desired DRAExecutionPolicies. A
// set for another node is rejected.
func (svc *Service) SetExecutionPolicies(_ context.Context, set executionpolicy.NodePolicySet) error {
	node := localNodeName()
	if set.NodeName != "" && node != "" && set.NodeName != node {
		return fmt.Errorf("execution policies are for node %q, this decision maker runs on %q", set.NodeName, node)
	}
	classes := svc.executionClasses()
	for i := range set.Policies {
		if err := executionpolicy.Validate(&set.Policies[i].Policy, classes); err != nil {
			return fmt.Errorf("policy %s/%s: %w", set.Policies[i].Policy.Namespace, set.Policies[i].Policy.Name, err)
		}
	}
	s := &svc.executionPlans
	for _, fp := range set.ApprovedPlans {
		s.markPreviewed(fp)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.policies = &set
	// Drop plans of policies or Pods that are no longer desired; their
	// strategies disappear from the next snapshot and the scheduler
	// removes them with readback.
	desired := make(map[string]bool)
	policies := make(map[string]bool)
	for _, pw := range set.Policies {
		policies[pw.Policy.Namespace+"/"+pw.Policy.Name] = true
		for _, w := range pw.Workloads {
			desired[planKey(pw.Policy.Namespace, pw.Policy.Name, w.PodUID)] = true
		}
	}
	now := time.Now()
	for key, plan := range s.plans {
		if desired[key] {
			continue
		}
		if policies[plan.PolicyNamespace+"/"+plan.PolicyName] {
			s.setKeyReason(key, domain.RemovalPodDeleted, "the policy no longer selects this Pod on the node", now)
		} else {
			s.setKeyReason(key, domain.RemovalPolicyDeleted, "the policy no longer applies to this node", now)
		}
		delete(s.plans, key)
	}
	return nil
}

// executionPlanIntents snapshots the node's tasks (only when policies are
// set) and resolves plan-derived strategies.
func (svc *Service) executionPlanIntents(ctx context.Context) ([]*domain.SchedulingIntents, error) {
	s := &svc.executionPlans
	s.mu.Lock()
	empty := s.policies == nil || len(s.policies.Policies) == 0
	if empty && len(s.emitted) > 0 {
		// Policies were withdrawn: record why the last strategies went.
		s.recordRemovals(nil, nil, time.Now())
	}
	s.mu.Unlock()
	if empty || svc.taskSource == nil {
		return nil, nil
	}
	tasks, err := svc.taskSource.Snapshot(ctx)
	if err != nil {
		return nil, fmt.Errorf("snapshot tasks: %w", err)
	}
	intents := svc.resolveExecutionPlanIntents(ctx, tasks, time.Now())
	// A cancelled request gives an incomplete result, not an empty one.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return intents, nil
}

// ExecutionPlans returns copies of the currently compiled plans, sorted by
// policy and Pod, for inspection.
func (svc *Service) ExecutionPlans() []executionpolicy.ExecutionPlan {
	s := &svc.executionPlans
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, 0, len(s.plans))
	for k := range s.plans {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	result := make([]executionpolicy.ExecutionPlan, 0, len(keys))
	for _, k := range keys {
		result = append(result, *s.plans[k])
	}
	return result
}

// resolveExecutionPlanIntents turns the node's DRAExecutionPolicies into
// scheduling strategies. For every (policy, Pod) it reuses the cached plan
// while it is still fresh, recompiles it when the allocation, cpuset or
// policy generation changed, never lets an older policy generation replace
// a newer one, and emits strategies only for Ready plans that were
// previewed (when requirePreview) and only for boosts that have not expired.
func (svc *Service) resolveExecutionPlanIntents(ctx context.Context, tasks []domain.TaskInfo, now time.Time) []*domain.SchedulingIntents {
	s := &svc.executionPlans
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.policies == nil || len(s.policies.Policies) == 0 {
		s.recordRemovals(nil, nil, now)
		return nil
	}
	if s.plans == nil {
		s.plans = make(map[string]*executionpolicy.ExecutionPlan)
	}

	node := localNodeName()
	bindings := svc.ClaimBindings()
	cgroupsByPod := make(map[types.UID]map[string]struct{})
	for _, t := range tasks {
		if t.PodUID == "" {
			continue
		}
		uid := types.UID(t.PodUID)
		if cgroupsByPod[uid] == nil {
			cgroupsByPod[uid] = make(map[string]struct{})
		}
		// Keyed by the cpuset hierarchy's path; an empty path makes the
		// Pod's cpuset unknown.
		cgroupsByPod[uid][t.CpusetCgroupPath] = struct{}{}
	}
	topology, _ := readCPUToNUMA(hostSysfsRoot())

	var active []*executionpolicy.ExecutionPlan
	workloads := make(map[types.UID]executionpolicy.PreviewWorkload)
	taskCPUs := make(map[string][]int)
	for i := range s.policies.Policies {
		pw := &s.policies.Policies[i]
		for _, w := range pw.Workloads {
			workloads[w.PodUID] = w
			key := planKey(pw.Policy.Namespace, pw.Policy.Name, w.PodUID)
			cpus, perCgroup, _ := podEffectiveCPUs(cgroupsByPod[w.PodUID])
			if len(cgroupsByPod[w.PodUID]) == 0 {
				cpus = nil
			}
			for cg, c := range perCgroup {
				taskCPUs[cg] = c
			}

			cached := s.plans[key]
			policyID := policyIdentity(&pw.Policy)
			if hwm, seen := s.generations[policyID]; seen && pw.Policy.Generation < hwm {
				// An older generation of a policy already applied here
				// (I5): never compile it. The newer cached plan is kept
				// only while it is still valid for its own generation.
				if cached != nil && cached.PolicyGeneration == hwm && !needsRecompile(cached, hwm, cpus, bindings, now) {
					active = append(active, cached)
				}
				continue
			}
			if s.generations == nil {
				s.generations = make(map[string]int64)
			}
			if pw.Policy.Generation > s.generations[policyID] {
				s.generations[policyID] = pw.Policy.Generation
			}

			if cached != nil && !needsRecompile(cached, pw.Policy.Generation, cpus, bindings, now) {
				active = append(active, cached)
				continue
			}
			plan, err := executionpolicy.Compile(executionpolicy.CompileInput{
				Policy: &pw.Policy,
				Workload: executionpolicy.Workload{
					PodUID: w.PodUID, Namespace: w.Namespace, NodeName: node, Labels: w.Labels,
					AllocatedCPUs: cpus, CPUToNUMA: topology,
				},
				Bindings: bindings.Snapshot.Bindings, BindingsSynced: bindings.Usable,
				Classes: s.ctrl.activeClasses(), Now: now,
			})
			if err != nil {
				logger.Logger(ctx).Warn().Err(err).Msgf("execution policy %s/%s: cannot compile for pod %s", pw.Policy.Namespace, pw.Policy.Name, w.PodUID)
				s.setKeyReason(key, domain.RemovalPlanFallback, err.Error(), now)
				delete(s.plans, key)
				continue
			}
			if plan.State != executionpolicy.PlanReady {
				if !bindings.Usable {
					s.setKeyReason(key, domain.RemovalBindingsUnusable, strings.Join(plan.Reasons, "; "), now)
				} else if released := releasedClaims(cached, plan); released != "" {
					s.setKeyReason(key, domain.RemovalClaimReleased, released, now)
				} else {
					s.setKeyReason(key, domain.RemovalPlanFallback, strings.Join(plan.Reasons, "; "), now)
				}
			}
			if cached != nil && !plan.Supersedes(cached) {
				// Same generation compiled out of order; keep the cached
				// plan only while it is still valid.
				if !needsRecompile(cached, cached.PolicyGeneration, cpus, bindings, now) {
					active = append(active, cached)
				}
				continue
			}
			s.applyBoostBudget(key, policyID, plan)
			s.plans[key] = plan
			active = append(active, plan)
		}
	}

	s.pruneBoostBudgets(now)

	// Assignments are recomputed every cycle: threads come and go, while
	// the plan (and its approval) stays the same.
	hintsChanged := make(map[*executionpolicy.ExecutionPlan]bool)
	for _, plan := range active {
		// A changed hint can give a role to other threads without a recompile,
		// so the approval has to cover the current hints.
		if hints := workloads[plan.PodUID].RoleHints(); !reflect.DeepEqual(hints, plan.RoleHints) {
			hintsChanged[plan] = s.wasPreviewed(plan.Fingerprint())
			plan.RoleHints = hints
		}
		if plan.State != executionpolicy.PlanReady {
			plan.Assignments, plan.AssignmentConflicts = nil, nil
			plan.PreviewOnlyMatches, plan.RoleIssues = nil, nil
			continue
		}
		podTasks := tasksOfPod(tasks, plan.PodUID)
		report, err := svc.matchRoles(ctx, workloads[plan.PodUID], podTasks)
		if err != nil {
			// The caller is gone. Stop before the strategies that are still
			// published get recorded as removed.
			return nil
		}
		for _, warning := range report.Warnings {
			logger.Logger(ctx).Warn().Msgf("pod %s: %s", plan.PodUID, warning)
		}
		executionpolicy.AssignTasks(plan, executionpolicy.AssignInput{Tasks: podTasks, Report: report, TaskCPUs: taskCPUs})
	}
	executionpolicy.ResolveCrossPlanConflicts(active)

	overrides := s.evaluateController(active, now, svc.schedStatReader(), svc.metricSnapshot())

	var intents []*domain.SchedulingIntents
	keyOf := make(map[int]string)
	for _, plan := range active {
		key := planKey(plan.PolicyNamespace, plan.PolicyName, plan.PodUID)
		planned := s.planIntents(ctx, plan, overrides[key], taskCPUs, now)
		if plan.State == executionpolicy.PlanReady && plan.RequirePreview && !s.wasPreviewed(plan.Fingerprint()) {
			detail := "the recompiled plan has not been previewed"
			if hintsChanged[plan] {
				detail = "the Pod's role hints changed since the plan was previewed"
			}
			s.setKeyReason(key, domain.RemovalAwaitingPreview, detail, now)
		}
		for _, in := range planned {
			keyOf[in.PID] = key
		}
		intents = append(intents, planned...)
	}
	sort.Slice(intents, func(i, j int) bool { return intents[i].PID < intents[j].PID })
	s.recordRemovals(intents, keyOf, now)
	return intents
}

// recordRemovals compares this cycle's strategies with the previous ones
// and records a reasoned StrategyRemoval for every strategy that is gone
// (or whose TID now belongs to another task).
func (s *executionPlanStore) recordRemovals(intents []*domain.SchedulingIntents, keyOf map[int]string, now time.Time) {
	next := make(map[int]emittedStrategy, len(intents))
	for _, in := range intents {
		next[in.PID] = emittedStrategy{startTime: in.StartTime, key: keyOf[in.PID], match: in.ExecutionPlanMatch}
	}
	for pid, old := range s.emitted {
		// Same task and same plan: still published. A different plan for
		// the same task (another policy took over) is still a withdrawal
		// of the old plan and is recorded with its own reason.
		if cur, ok := next[pid]; ok && cur.startTime == old.startTime && cur.key == old.key {
			continue
		}
		removal := domain.StrategyRemoval{PID: pid, StartTime: old.startTime, ReleasedAt: now, RecordedAt: now, Match: old.match}
		switch {
		case s.keyReasons[old.key].reason != "":
			r := s.keyReasons[old.key]
			removal.Reason, removal.Detail, removal.ReleasedAt = r.reason, r.detail, r.at
		case s.tidReasons[pid].reason != "":
			r := s.tidReasons[pid]
			removal.Reason, removal.Detail, removal.ReleasedAt = r.reason, r.detail, r.at
		case old.match != nil && old.match.BoostExpiresAt != nil && !now.Before(*old.match.BoostExpiresAt):
			removal.Reason = domain.RemovalBoostExpired
			removal.ReleasedAt = *old.match.BoostExpiresAt
		default:
			removal.Reason = domain.RemovalTaskUnassigned
			removal.Detail = "the task is no longer assigned a boosting role of the plan"
		}
		s.removals = append(s.removals, removal)
		executionPlanReleases.WithLabelValues(removal.Reason).Inc()
	}
	s.emitted = next
	s.keyReasons = nil
	s.tidReasons = nil
	s.pruneRemovals(now)
}

// releasedClaims names the claims a previous plan used that have no
// allocation in the new plan; empty if none were released.
func releasedClaims(previous, current *executionpolicy.ExecutionPlan) string {
	if previous == nil {
		return ""
	}
	still := make(map[string]bool, len(current.Claims))
	for _, c := range current.Claims {
		still[c.PodClaimName] = true
	}
	var gone []string
	for _, c := range previous.Claims {
		if !still[c.PodClaimName] {
			gone = append(gone, fmt.Sprintf("%s (%s/%s/%s)", c.PodClaimName, c.Driver, c.Pool, c.Device))
		}
	}
	return strings.Join(gone, ", ")
}

// policyIdentity identifies a policy across generations: its UID when
// known, otherwise namespace/name.
func policyIdentity(p *executionpolicy.DRAExecutionPolicy) string {
	if p.UID != "" {
		return string(p.UID)
	}
	return p.Namespace + "/" + p.Name
}

type boostBudget struct {
	policy     string
	generation int64
	allocation string
	deadlines  map[string]time.Time // role name -> deadline
}

func allocationIdentity(plan *executionpolicy.ExecutionPlan) string {
	parts := make([]string, 0, len(plan.Claims))
	for _, c := range plan.Claims {
		parts = append(parts, fmt.Sprintf("%s|%d|%s|%s|%s|%s", c.PodClaimName, c.ClaimGeneration, c.ClaimUID, c.Driver, c.Pool, c.Device))
	}
	sort.Strings(parts)
	return strings.Join(parts, ";")
}

// applyBoostBudget reuses the boost deadlines granted earlier for the same
// (policy generation, allocation); only a policy or allocation change
// starts a new budget. Fallback plans neither consume nor reset it.
func (s *executionPlanStore) applyBoostBudget(key, policy string, plan *executionpolicy.ExecutionPlan) {
	if plan.State != executionpolicy.PlanReady {
		return
	}
	alloc := allocationIdentity(plan)
	if s.boosts == nil {
		s.boosts = make(map[string]boostBudget)
	}
	budget, ok := s.boosts[key]
	if ok && budget.policy == policy && budget.generation == plan.PolicyGeneration && budget.allocation == alloc {
		for i := range plan.Roles {
			if d, ok := budget.deadlines[plan.Roles[i].Name]; ok && plan.Roles[i].BoostExpiresAt != nil {
				deadline := d
				plan.Roles[i].BoostExpiresAt = &deadline
			}
		}
		return
	}
	budget = boostBudget{policy: policy, generation: plan.PolicyGeneration, allocation: alloc, deadlines: make(map[string]time.Time)}
	for _, r := range plan.Roles {
		if r.BoostExpiresAt != nil {
			budget.deadlines[r.Name] = *r.BoostExpiresAt
		}
	}
	s.boosts[key] = budget
}

// boostBudgetRetention keeps an evicted plan's spent budget long enough
// that a Pod briefly deselected and reselected does not get a new boost.
const boostBudgetRetention = time.Hour

func (s *executionPlanStore) pruneBoostBudgets(now time.Time) {
	for key, budget := range s.boosts {
		if _, live := s.plans[key]; live {
			continue
		}
		expired := true
		for _, d := range budget.deadlines {
			if now.Sub(d) < boostBudgetRetention {
				expired = false
			}
		}
		if expired {
			delete(s.boosts, key)
		}
	}
}

// needsRecompile reports whether a cached plan no longer describes the
// current inputs. An expired boost is not a reason: recompiling would grant
// a fresh boost.
func needsRecompile(plan *executionpolicy.ExecutionPlan, generation int64, cpus []int, bindings domain.ClaimBindingState, now time.Time) bool {
	if plan.State != executionpolicy.PlanReady {
		return true // retry fallbacks; they may recover
	}
	if plan.PolicyGeneration != generation || !slices.Equal(plan.Domain.CPUs, cpus) {
		return true
	}
	err := plan.CheckFresh(bindings.Snapshot.Bindings, bindings.Usable, now)
	return err != nil && !errors.Is(err, executionpolicy.ErrBoostExpired)
}

// planIntents gates and converts one plan's assignments into strategies,
// applying any bounded Phase 6 controller overrides without mutating plan.
func (s *executionPlanStore) planIntents(ctx context.Context, plan *executionpolicy.ExecutionPlan, overrides map[string]controller.Decision, taskCPUs map[string][]int, now time.Time) []*domain.SchedulingIntents {
	if plan.State != executionpolicy.PlanReady {
		return nil
	}
	if plan.RequirePreview && !s.wasPreviewed(plan.Fingerprint()) {
		logger.Logger(ctx).Info().Msgf("execution plan %s/%s for pod %s awaits preview (requirePreview)", plan.PolicyNamespace, plan.PolicyName, plan.PodUID)
		return nil
	}
	claims := make([]string, 0, len(plan.Claims))
	for _, c := range plan.Claims {
		claims = append(claims, fmt.Sprintf("%s@%d:%s/%s/%s", c.ClaimUID, c.ClaimGeneration, c.Driver, c.Pool, c.Device))
	}
	var intents []*domain.SchedulingIntents
	for _, a := range plan.Assignments {
		priority, timeSliceNs := a.Priority, a.TimeSliceNs
		var ctrlRule string
		var ctrlClamped bool
		if dec, ok := overrides[a.Role]; ok {
			ctrlRule, ctrlClamped = dec.Rule, dec.Clamped
			if dec.Rule == controller.RuleInactive {
				continue
			}
			priority = dec.After.Priority
			timeSliceNs = dec.After.TimeSlice.Nanoseconds()
			if priority <= 0 && a.Priority > 0 {
				s.setTIDReason(a.TID, domain.RemovalControllerDeboost,
					fmt.Sprintf("runtime controller reduced priority to 0 (rule: %s)", dec.Rule), now)
				continue
			}
		}
		if priority <= 0 {
			// The kernel-mode priority map has no slice-only state, so
			// non-boosting classes keep the default scheduling.
			continue
		}
		if a.BoostExpiresAt != nil && !now.Before(*a.BoostExpiresAt) {
			continue
		}
		// I1 at apply time: the task's container cpuset is re-read for
		// this cycle; a preference outside it is refused.
		if own, ok := taskCPUs[a.CpusetCgroupPath]; a.CpusetCgroupPath != "" && ok && !subset(a.PreferredCPUs, own) {
			logger.Logger(ctx).Warn().Msgf("execution plan %s/%s: tid %d preferred CPUs %v outside cpuset %v; not applied",
				plan.PolicyNamespace, plan.PolicyName, a.TID, a.PreferredCPUs, own)
			continue
		}
		intents = append(intents, &domain.SchedulingIntents{
			Priority: priority, ExecutionTime: uint64(timeSliceNs), PID: a.TID, StartTime: a.StartTime,
			ExecutionPlanMatch: &domain.ExecutionPlanMatch{
				PolicyNamespace: plan.PolicyNamespace, PolicyName: plan.PolicyName, PolicyGeneration: plan.PolicyGeneration,
				PodUID: string(plan.PodUID), Role: a.Role, ExecutionClass: string(a.ExecutionClass),
				Adapter: a.Adapter, Reason: a.Reason, Claims: claims, BoostExpiresAt: a.BoostExpiresAt,
				ControllerRule: ctrlRule, ControllerClamped: ctrlClamped,
			},
		})
	}
	return intents
}

func subset(cpus, of []int) bool {
	set := make(map[int]bool, len(of))
	for _, c := range of {
		set[c] = true
	}
	for _, c := range cpus {
		if !set[c] {
			return false
		}
	}
	return true
}
