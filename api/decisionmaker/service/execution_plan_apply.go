package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Gthulhu/api/decisionmaker/domain"
	"github.com/Gthulhu/api/pkg/executionpolicy"
	"github.com/Gthulhu/api/pkg/logger"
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
	for i := range set.Policies {
		if err := executionpolicy.Validate(&set.Policies[i].Policy, executionpolicy.DefaultClasses()); err != nil {
			return fmt.Errorf("policy %s/%s: %w", set.Policies[i].Policy.Namespace, set.Policies[i].Policy.Name, err)
		}
	}
	s := &svc.executionPlans
	s.mu.Lock()
	defer s.mu.Unlock()
	s.policies = &set
	// Drop plans of policies or Pods that are no longer desired; their
	// strategies disappear from the next snapshot and the scheduler
	// removes them with readback.
	desired := make(map[string]bool)
	for _, pw := range set.Policies {
		for _, w := range pw.Workloads {
			desired[planKey(pw.Policy.Namespace, pw.Policy.Name, w.PodUID)] = true
		}
	}
	for key := range s.plans {
		if !desired[key] {
			delete(s.plans, key)
		}
	}
	return nil
}

// executionPlanIntents snapshots the node's tasks (only when policies are
// set) and resolves plan-derived strategies.
func (svc *Service) executionPlanIntents(ctx context.Context) ([]*domain.SchedulingIntents, error) {
	svc.executionPlans.mu.Lock()
	empty := svc.executionPlans.policies == nil || len(svc.executionPlans.policies.Policies) == 0
	svc.executionPlans.mu.Unlock()
	if empty || svc.taskSource == nil {
		return nil, nil
	}
	tasks, err := svc.taskSource.Snapshot(ctx)
	if err != nil {
		return nil, fmt.Errorf("snapshot tasks: %w", err)
	}
	return svc.resolveExecutionPlanIntents(ctx, tasks, time.Now()), nil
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
	adapters := svc.WorkloadAdapters()

	var active []*executionpolicy.ExecutionPlan
	taskCPUs := make(map[string][]int)
	for i := range s.policies.Policies {
		pw := &s.policies.Policies[i]
		for _, w := range pw.Workloads {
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
				Bindings: bindings.Snapshot.Bindings, BindingsSynced: bindings.Usable, Now: now,
			})
			if err != nil {
				logger.Logger(ctx).Warn().Err(err).Msgf("execution policy %s/%s: cannot compile for pod %s", pw.Policy.Namespace, pw.Policy.Name, w.PodUID)
				delete(s.plans, key)
				continue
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
	for _, plan := range active {
		if plan.State != executionpolicy.PlanReady {
			plan.Assignments, plan.AssignmentConflicts = nil, nil
			continue
		}
		podTasks := tasksOfPod(tasks, plan.PodUID)
		matches, err := adapters.MatchAll(ctx, taskIdentities(podTasks))
		if err != nil {
			logger.Logger(ctx).Warn().Err(err).Msgf("workload adapters failed for pod %s", plan.PodUID)
			matches = nil
		}
		executionpolicy.AssignTasks(plan, executionpolicy.AssignInput{Tasks: podTasks, Matches: matches, TaskCPUs: taskCPUs})
	}
	executionpolicy.ResolveCrossPlanConflicts(active)

	var intents []*domain.SchedulingIntents
	for _, plan := range active {
		intents = append(intents, s.planIntents(ctx, plan, taskCPUs, now)...)
	}
	sort.Slice(intents, func(i, j int) bool { return intents[i].PID < intents[j].PID })
	return intents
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

// planIntents gates and converts one plan's assignments into strategies.
func (s *executionPlanStore) planIntents(ctx context.Context, plan *executionpolicy.ExecutionPlan, taskCPUs map[string][]int, now time.Time) []*domain.SchedulingIntents {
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
		if a.Priority <= 0 {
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
			Priority: a.Priority, ExecutionTime: uint64(a.TimeSliceNs), PID: a.TID, StartTime: a.StartTime,
			ExecutionPlanMatch: &domain.ExecutionPlanMatch{
				PolicyNamespace: plan.PolicyNamespace, PolicyName: plan.PolicyName, PolicyGeneration: plan.PolicyGeneration,
				PodUID: string(plan.PodUID), Role: a.Role, ExecutionClass: string(a.ExecutionClass),
				Adapter: a.Adapter, Reason: a.Reason, Claims: claims, BoostExpiresAt: a.BoostExpiresAt,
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
