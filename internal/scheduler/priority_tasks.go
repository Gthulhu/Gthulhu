package scheduler

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Gthulhu/api/decisionmaker/domain"
)

type kernelStrategy struct {
	PID           int                     `json:"pid"`
	Priority      int                     `json:"priority"`
	ExecutionTime uint64                  `json:"execution_time"`
	NodePolicy    *domain.NodePolicyMatch `json:"nodePolicyMatch,omitempty"`
	// StartTime is the start time (/proc/<tid>/stat field 22) of the task
	// the Decision Maker resolved PID to. Zero means unknown (older
	// Decision Makers); such strategies are not identity-checked.
	StartTime uint64 `json:"startTime,omitempty"`
	// ExecutionPlan is the provenance of a strategy derived from a
	// DRAExecutionPolicy plan (Claim2Core Phase 4).
	ExecutionPlan *domain.ExecutionPlanMatch `json:"executionPlanMatch,omitempty"`
}

// hasProvenance reports whether the strategy carries policy provenance whose
// map writes are verified by readback and logged.
func (s kernelStrategy) hasProvenance() bool {
	return s.NodePolicy != nil || s.ExecutionPlan != nil
}

// provenanceEvent names the transition log event for the strategy's kind.
func (s kernelStrategy) provenanceEvent(action string) string {
	if s.NodePolicy == nil && s.ExecutionPlan != nil {
		return "execution_plan_" + action
	}
	return "node_policy_" + action
}

// identityStartTime returns the start time the strategy is bound to, falling
// back to the node-policy match for Decision Makers that only report it
// there.
func (s kernelStrategy) identityStartTime() uint64 {
	if s.StartTime != 0 {
		return s.StartTime
	}
	if s.NodePolicy != nil {
		return s.NodePolicy.Task.StartTime
	}
	return 0
}

func (s kernelStrategy) equal(other kernelStrategy) bool {
	if s.PID != other.PID || s.Priority != other.Priority || s.ExecutionTime != other.ExecutionTime ||
		s.identityStartTime() != other.identityStartTime() {
		return false
	}
	if !reflect.DeepEqual(s.ExecutionPlan, other.ExecutionPlan) {
		return false
	}
	if s.NodePolicy == nil || other.NodePolicy == nil {
		return s.NodePolicy == other.NodePolicy
	}
	return *s.NodePolicy == *other.NodePolicy
}

type priorityTaskReadback struct {
	slicePresent bool
	levelPresent bool
	slice        uint64
	level        uint32
}

func (r priorityTaskReadback) matches(strategy kernelStrategy) bool {
	// A priority the map value cannot hold is never written (apply rejects
	// it), so no stored value can match it.
	if strategy.Priority < 0 || uint64(strategy.Priority) > math.MaxUint32 {
		return false
	}
	return r.slicePresent && r.levelPresent && r.slice == strategy.ExecutionTime && r.level == uint32(strategy.Priority)
}

type priorityTaskWriter interface {
	UpdatePriorityTaskWithPrio(key uint32, slice uint64, level uint32) error
	RemovePriorityTask(key uint32) error
}

type kernelPriorityTasks struct {
	writer priorityTaskWriter
	lookup func(uint32) (priorityTaskReadback, error)
	// startTime reads a TID's current start time; it returns an error
	// wrapping fs.ErrNotExist when the TID does not exist. Nil disables
	// identity checks.
	startTime func(tid int) (uint64, error)
	logger    *slog.Logger
	last      map[int]kernelStrategy
	// pending holds removals not yet verified by readback.
	pending map[int]pendingRemoval
	// removals are the Decision Maker's reasons for strategies it stopped
	// publishing, from the same snapshot as the next reconcile.
	removals []kernelRemoval
	now      func() time.Time
	// rolledBack holds plan-derived strategies withdrawn because their
	// apply could not be verified; they are not desired map state until
	// the strategy changes.
	rolledBack map[int]struct{}
	// forceFallback, when set, stops the scheduler so sched_ext detaches and
	// the kernel returns every task to the default scheduler. It is used
	// when a rolled-back entry cannot be removed within rollbackBound.
	forceFallback func()
	// synced is set once an authoritative snapshot (possibly empty) has
	// been reconciled; before that the desired state is unknown.
	synced bool
}

// releaseFor finds the Decision Maker's removal reason for a strategy that
// disappeared, matching TID and (when known) start time.
//
// Only plan-derived strategies are matched, and only by a removal carrying
// the same plan provenance: an explicit node or Pod strategy for the same
// task must never inherit a plan's release reason. Removals are searched
// newest first, so the current withdrawal wins over older ones for the
// same task.
func (p *kernelPriorityTasks) releaseFor(strategy kernelStrategy) (kernelRemoval, bool) {
	if strategy.ExecutionPlan == nil {
		return kernelRemoval{}, false
	}
	want := provenanceID(strategy)
	for i := len(p.removals) - 1; i >= 0; i-- {
		r := p.removals[i]
		if r.PID != strategy.PID || (r.StartTime != 0 && r.StartTime != strategy.identityStartTime()) {
			continue
		}
		if r.ExecutionPlan == nil || provenanceID(kernelStrategy{ExecutionPlan: r.ExecutionPlan}) != want {
			continue
		}
		return r, true
	}
	return kernelRemoval{}, false
}

// logRelease reports the time from a Decision Maker release to the
// verified removal of its entry (invariant I2). An unverified removal is
// reported as failed instead; it stays pending and is retried.
func (p *kernelPriorityTasks) logRelease(pid int, release kernelRemoval, verified bool) {
	attrs := []any{"pid", pid, "reason", release.Reason}
	if release.Detail != "" {
		attrs = append(attrs, "detail", release.Detail)
	}
	if !verified {
		p.logger.Warn("strategy_release_failed", attrs...)
		return
	}
	p.logger.Info("strategy_release", append(attrs, "release_to_removal_ms", p.clock().Sub(release.ReleasedAt).Milliseconds())...)
}

func (p *kernelPriorityTasks) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

// boostExpired reports whether a plan-derived strategy's boost deadline
// has passed. The scheduler enforces it locally, so a boost cannot outlive
// its TTL during a Decision Maker outage or between slow polls.
func (p *kernelPriorityTasks) boostExpired(s kernelStrategy) bool {
	return s.ExecutionPlan != nil && s.ExecutionPlan.BoostExpiresAt != nil && !p.clock().Before(*s.ExecutionPlan.BoostExpiresAt)
}

// Identity check outcomes.
const (
	identityMatch      = ""
	identityTIDReused  = "tid_reused"
	identityTaskExited = "task_exited"
)

// checkIdentity guards invariant I3: a strategy bound to (TID, starttime)
// must never affect a different task that later reuses the TID. It returns
// identityMatch when the strategy may be applied or kept.
//
// The check runs in user space, so between a TID being reused and the next
// check (at most one scheduler loop iteration, about a second) the new task
// can still see the old BPF entry. Closing that window entirely would need
// the start time in the BPF map key or value and a kernel-side comparison,
// which changes the qumun map layout; see #172.
func (p *kernelPriorityTasks) checkIdentity(strategy kernelStrategy) (string, error) {
	want := strategy.identityStartTime()
	if p.startTime == nil || want == 0 {
		return identityMatch, nil
	}
	got, err := p.startTime(strategy.PID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return identityTaskExited, nil
	case err != nil:
		// Unknown identity: fail closed rather than boost a task that
		// may not be the intended one.
		return identityTaskExited, err
	case got != want:
		return identityTIDReused, nil
	}
	return identityMatch, nil
}

// verifyIdentities re-checks every applied strategy between snapshots and
// removes those whose TID now belongs to another task (or no task).
func (p *kernelPriorityTasks) verifyIdentities() {
	p.retryPending()
	pids := make([]int, 0, len(p.last))
	for pid := range p.last {
		pids = append(pids, pid)
	}
	slices.Sort(pids)
	for _, pid := range pids {
		strategy := p.last[pid]
		if p.boostExpired(strategy) {
			if strategy.Priority > 0 {
				p.remove(strategy, "boost_expired")
			}
			delete(p.last, pid)
			continue
		}
		reason, err := p.checkIdentity(strategy)
		if reason == identityMatch {
			continue
		}
		p.logIdentityMismatch(strategy, reason, err)
		if strategy.Priority > 0 {
			p.remove(strategy, reason)
		}
		delete(p.last, pid)
	}
}

func (p *kernelPriorityTasks) logIdentityMismatch(strategy kernelStrategy, reason string, err error) {
	attrs := []any{"pid", strategy.PID, "start_time", strategy.identityStartTime(), "reason", reason}
	if err != nil {
		attrs = append(attrs, "error", err)
	}
	p.logger.Warn("Strategy task identity mismatch", attrs...)
}

// reconcile accepts an authoritative snapshot, not fetch failures. Retain the
// previous snapshot so removals can report the original task identity even
// after the task exits or the policy disappears from Decision Maker.
func (p *kernelPriorityTasks) reconcile(snapshot []kernelStrategy) {
	// Retry earlier unverified removals first, against the previous
	// desired state; a key this snapshot wants again is re-applied below.
	p.retryPending()
	next := make(map[int]kernelStrategy, len(snapshot))
	mismatched := make(map[int]string)
	for _, strategy := range snapshot {
		if strategy.PID <= 0 || uint64(strategy.PID) > math.MaxInt32 {
			p.logger.Warn("Invalid kernel strategy PID", "pid", strategy.PID)
			continue
		}
		if m := strategy.NodePolicy; m != nil && (strategy.PID != m.IntendedKey || strategy.PID != m.Task.TID) {
			p.logger.Warn("Invalid node policy key", matchLogAttrs(strategy)...)
			continue
		}
		if p.boostExpired(strategy) {
			mismatched[strategy.PID] = "boost_expired"
			continue
		}
		if reason, err := p.checkIdentity(strategy); reason != identityMatch {
			// Not part of the desired state: if an entry for this TID was
			// applied before, the removal loop below takes it out.
			p.logIdentityMismatch(strategy, reason, err)
			mismatched[strategy.PID] = reason
			continue
		}
		next[strategy.PID] = strategy // same last-wins convention as the plugin
	}

	var changed, removed []int
	for pid, strategy := range next {
		if previous, ok := p.last[pid]; !ok || !strategy.equal(previous) {
			changed = append(changed, pid)
		}
	}
	for pid := range p.last {
		if _, ok := next[pid]; !ok {
			removed = append(removed, pid)
		}
	}
	slices.Sort(changed)
	slices.Sort(removed)
	for _, pid := range changed {
		delete(p.rolledBack, pid)
		strategy := next[pid]
		if strategy.Priority > 0 {
			delete(p.pending, pid) // the new write supersedes a pending removal
		}
		if strategy.Priority <= 0 {
			// qumun treats priority 0 as highest and has no slice-only state.
			// When superseding a boost, attribute removal to its old provenance.
			if previous := p.last[pid]; previous.Priority > 0 {
				strategy = previous
			}
			p.remove(strategy, "non_positive_priority")
		} else {
			p.apply(strategy, p.last[pid])
		}
	}
	for _, pid := range removed {
		delete(p.rolledBack, pid)
		reason := "strategy_removed"
		release, released := p.releaseFor(p.last[pid])
		if r, ok := mismatched[pid]; ok {
			reason = r
		} else if released {
			reason = release.Reason
		}
		verified := p.remove(p.last[pid], reason)
		if released {
			p.logRelease(pid, release, verified)
		}
	}
	p.removals = nil
	p.last = next
	p.synced = true
}

func (p *kernelPriorityTasks) apply(strategy, previous kernelStrategy) {
	key := uint32(strategy.PID)
	var err error
	if uint64(strategy.Priority) > math.MaxUint32 {
		err = fmt.Errorf("priority %d exceeds BPF map value width", strategy.Priority)
	} else {
		err = p.writer.UpdatePriorityTaskWithPrio(key, strategy.ExecutionTime, uint32(strategy.Priority))
	}
	replaced := previous.Priority > 0 && previous.hasProvenance() && provenanceID(previous) != provenanceID(strategy)
	if strategy.hasProvenance() || replaced {
		observed, lookupErr := p.lookup(key)
		if replaced {
			// Another strategy took over the task. If the Decision Maker
			// withdrew the previous plan, keep its reason and latency.
			reason := "strategy_replaced"
			release, released := p.releaseFor(previous)
			if released {
				reason = release.Reason
			}
			p.logNodePolicyChange(previous.provenanceEvent("remove"), previous, reason, &strategy, observed, err, lookupErr)
			if released {
				p.logRelease(previous.PID, release, err == nil && lookupErr == nil && observed.matches(strategy))
			}
		}
		if strategy.hasProvenance() {
			p.logNodePolicyChange(strategy.provenanceEvent("apply"), strategy, "", nil, observed, err, lookupErr)
			if strategy.ExecutionPlan != nil {
				switch {
				case err != nil:
					p.rollback(strategy, "operation_failed")
				case lookupErr != nil:
					p.rollback(strategy, "readback_failed")
				case !observed.matches(strategy):
					p.rollback(strategy, "readback_mismatch")
				}
			}
			return
		}
	}
	if err != nil {
		p.logger.Warn("UpdatePriorityTaskWithPrio failed", "error", err, "pid", strategy.PID)
	} else {
		p.logger.Info("Updated priority task", "pid", strategy.PID, "executionTime", strategy.ExecutionTime, "priority", strategy.Priority)
	}
}

// remove deletes the strategy's entry and reports whether both maps were
// confirmed empty for the key by readback. An unverified removal is kept as
// pending and retried (retryPending) until it is verified, independently of
// later snapshots, so a stale boost cannot outlive a failed delete.
func (p *kernelPriorityTasks) remove(strategy kernelStrategy, reason string) bool {
	err := p.writer.RemovePriorityTask(uint32(strategy.PID))
	observed, lookupErr := p.lookup(uint32(strategy.PID))
	verified := err == nil && lookupErr == nil && !observed.slicePresent && !observed.levelPresent
	switch {
	case strategy.hasProvenance():
		p.logNodePolicyChange(strategy.provenanceEvent("remove"), strategy, reason, nil, observed, err, lookupErr)
	case !verified:
		attrs := []any{"pid", strategy.PID, "reason", reason,
			"slice_present", observed.slicePresent, "priority_present", observed.levelPresent}
		if err != nil {
			attrs = append(attrs, "error", err)
		}
		if lookupErr != nil {
			attrs = append(attrs, "readback_error", lookupErr)
		}
		p.logger.Warn("RemovePriorityTask not verified", attrs...)
	case reason != "non_positive_priority":
		p.logger.Info("Removed priority task", "pid", strategy.PID, "reason", reason)
	}
	if verified {
		delete(p.pending, strategy.PID)
	} else {
		if p.pending == nil {
			p.pending = make(map[int]pendingRemoval)
		}
		if _, ok := p.pending[strategy.PID]; !ok {
			p.pending[strategy.PID] = pendingRemoval{strategy: strategy, reason: reason, since: p.clock()}
		}
	}
	return verified
}

// pendingRemoval is a removal whose effect has not been verified yet.
type pendingRemoval struct {
	strategy kernelStrategy
	reason   string
	since    time.Time
	rollback bool
}

// rollbackBound is how long a rolled-back entry may stay unverified before
// the scheduler gives up on the map and falls back to the default
// scheduler as a whole (invariant I8).
const rollbackBound = 10 * time.Second

// retryPending retries unverified removals. A pending key that is desired
// again (the latest snapshot applied a strategy for it) belongs to that
// strategy and is no longer retried.
func (p *kernelPriorityTasks) retryPending() {
	pids := make([]int, 0, len(p.pending))
	for pid := range p.pending {
		pids = append(pids, pid)
	}
	slices.Sort(pids)
	for _, pid := range pids {
		pending := p.pending[pid]
		_, rolledBack := p.rolledBack[pid]
		if current, ok := p.last[pid]; ok && current.Priority > 0 && !rolledBack {
			delete(p.pending, pid)
			continue
		}
		if p.remove(pending.strategy, strings.TrimSuffix(pending.reason, "_retry")+"_retry") {
			continue
		}
		if pending.rollback && p.clock().Sub(pending.since) > rollbackBound && p.forceFallback != nil {
			p.logger.Error("execution_plan_rollback_unverified",
				"pid", pid, "since", pending.since, "bound", rollbackBound.String(), "action", "scheduler_fallback")
			p.forceFallback()
			p.forceFallback = nil // once
		}
	}
}

// provenanceID identifies the policy (and role) a strategy came from, so a
// change of origin is logged as a replacement.
func provenanceID(s kernelStrategy) string {
	switch {
	case s.NodePolicy != nil:
		return "node:" + s.NodePolicy.Policy.PolicyID
	case s.ExecutionPlan != nil:
		e := s.ExecutionPlan
		return "plan:" + e.PolicyNamespace + "/" + e.PolicyName + "/" + e.PodUID + "/" + e.Role
	}
	return ""
}

func matchLogAttrs(strategy kernelStrategy) []any {
	if strategy.NodePolicy == nil && strategy.ExecutionPlan != nil {
		e := strategy.ExecutionPlan
		attrs := []any{
			"policy_namespace", e.PolicyNamespace, "policy_name", e.PolicyName, "generation", e.PolicyGeneration,
			"pod_uid", e.PodUID, "role", e.Role, "execution_class", e.ExecutionClass,
			"adapter", e.Adapter, "match_reason", e.Reason, "claims", e.Claims,
			"tid", strategy.PID, "start_time", strategy.StartTime,
			"pid", strategy.PID, "priority", strategy.Priority, "execution_time", strategy.ExecutionTime,
		}
		if e.BoostExpiresAt != nil {
			attrs = append(attrs, "boost_expires_at", e.BoostExpiresAt.UTC().Format(time.RFC3339))
		}
		return attrs
	}
	m := strategy.NodePolicy
	return []any{
		"policy_id", m.Policy.PolicyID, "generation", m.Policy.Generation,
		"command_regex", m.Policy.CommandRegex,
		"node", m.Task.Node, "tgid", m.Task.TGID, "tid", m.Task.TID,
		"comm", m.Task.Comm, "start_time", m.Task.StartTime,
		"cgroup_path", m.Task.CgroupPath, "pod_uid", m.Task.PodUID,
		"kernel_thread", m.Task.KernelThread, "intended_key", m.IntendedKey,
		"pid", strategy.PID, "priority", strategy.Priority, "execution_time", strategy.ExecutionTime,
	}
}

func (p *kernelPriorityTasks) logNodePolicyChange(event string, strategy kernelStrategy, removalReason string, replacement *kernelStrategy, observed priorityTaskReadback, opErr, lookupErr error) {
	key := uint32(strategy.PID)
	attrs := append(matchLogAttrs(strategy), "lookup_key", key)
	if removalReason != "" {
		attrs = append(attrs, "reason", removalReason)
	}
	if replacement != nil && replacement.NodePolicy != nil {
		attrs = append(attrs, "replacement_policy_id", replacement.NodePolicy.Policy.PolicyID)
	}
	// A successful operation is not readback. Query the exact key on both
	// loaded maps; verify presence and values on apply or replacement, and
	// absence on removal without replacement.
	// This is a point-in-time observation, not proof of a scheduling decision.
	present := observed.slicePresent || observed.levelPresent
	if lookupErr == nil {
		attrs = append(attrs, "slice_present", observed.slicePresent, "priority_present", observed.levelPresent)
		if removalReason != "" {
			attrs = append(attrs, "map_removed", !present)
		}
		if present {
			attrs = append(attrs, "actual_map_key", key)
		}
		if observed.slicePresent {
			attrs = append(attrs, "actual_execution_time", observed.slice)
		}
		if observed.levelPresent {
			attrs = append(attrs, "actual_priority", observed.level)
		}
	}
	switch {
	case opErr != nil:
		attrs = append(attrs, "operation_error", opErr)
		if lookupErr != nil {
			attrs = append(attrs, "readback_error", lookupErr)
		}
		p.logger.Warn(event, append(attrs, "result", "operation_failed")...)
	case lookupErr != nil:
		p.logger.Warn(event, append(attrs, "result", "readback_failed", "readback_error", lookupErr)...)
	case replacement != nil && !observed.matches(*replacement):
		p.logger.Warn(event, append(attrs, "result", "readback_mismatch")...)
	case replacement == nil && removalReason != "" && present:
		p.logger.Warn(event, append(attrs, "result", "readback_mismatch")...)
	case removalReason == "" && !observed.matches(strategy):
		p.logger.Warn(event, append(attrs, "result", "readback_mismatch")...)
	default:
		p.logger.Info(event, append(attrs, "result", "verified")...)
	}
}

// rollback withdraws a plan-derived entry whose apply could not be verified
// (invariant I8: fail closed, bounded, observable). The strategy stays in
// the last-applied set, so an unchanged snapshot does not re-apply it; a
// changed strategy (new plan, generation or values) is tried again.
func (p *kernelPriorityTasks) rollback(strategy kernelStrategy, trigger string) {
	start := p.clock()
	if p.rolledBack == nil {
		p.rolledBack = make(map[int]struct{})
	}
	// Suppress re-apply first: retryPending must keep retrying this
	// removal even though the strategy stays in p.last.
	p.rolledBack[strategy.PID] = struct{}{}
	removed := p.remove(strategy, "rollback_"+trigger)
	if !removed {
		// Pending: retried every iteration; if it cannot be verified
		// within rollbackBound the scheduler falls back as a whole.
		pending := p.pending[strategy.PID]
		pending.rollback = true
		p.pending[strategy.PID] = pending
	}
	attrs := append(matchLogAttrs(strategy), "trigger", trigger, "removed", removed,
		"rollback_ms", p.clock().Sub(start).Milliseconds())
	p.logger.Warn("execution_plan_rollback", attrs...)
}

// reportShutdown records which plan-derived entries were in effect when the
// scheduler stopped (verified rollbacks excluded). kernelFallback is true
// only once sched_ext is known to be detached (a sched_ext exit, or after
// the module was closed on shutdown); rollback is the time that took.
func (p *kernelPriorityTasks) reportShutdown(trigger, detail string, kernelFallback bool, rollback time.Duration) {
	var tids []int
	pods := make(map[string]bool)
	policies := make(map[string]bool)
	for pid, strategy := range p.last {
		if strategy.ExecutionPlan == nil || strategy.Priority <= 0 {
			continue
		}
		_, rolledBack := p.rolledBack[pid]
		_, pending := p.pending[pid]
		if rolledBack && !pending {
			continue // already removed and verified
		}
		tids = append(tids, pid)
		pods[strategy.ExecutionPlan.PodUID] = true
		policies[fmt.Sprintf("%s/%s@%d", strategy.ExecutionPlan.PolicyNamespace, strategy.ExecutionPlan.PolicyName, strategy.ExecutionPlan.PolicyGeneration)] = true
	}
	slices.Sort(tids)
	p.logger.Warn("execution_plan_rollback",
		"trigger", trigger, "detail", detail, "kernel_fallback", kernelFallback,
		"tids", tids, "pods", sortedKeys(pods), "policies", sortedKeys(policies), "rollback_ms", rollback.Milliseconds())
}

func sortedKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
