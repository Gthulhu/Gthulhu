package scheduler

import (
	"slices"
	"time"
)

// mapAuditResult is the outcome of one whole-map audit (invariant I6:
// actual BPF state equals, or is a safe subset of, desired state).
type mapAuditResult struct {
	Scanned int
	// Extra keys are present in a priority map but explained by no
	// current strategy. They are the unsafe case.
	Extra []uint32
	// Missing keys belong to a desired strategy but are in neither map.
	Missing []uint32
	// Mismatched keys are present but with values other than desired.
	Mismatched []uint32
	// Removed extra keys (only with removeExtra) whose removal was
	// verified by readback.
	Removed []uint32
}

// mapAuditor runs auditMap at most once per interval from the kernel-mode
// loop, so the scan never runs in the dispatch path and its cost is bounded.
type mapAuditor struct {
	interval    time.Duration
	removeExtra bool
	listKeys    func() (map[uint32]struct{}, error)
	now         func() time.Time
	last        time.Time
	startupDone bool
}

// startupReconcile runs once, right after the first authoritative Decision
// Maker snapshot has been applied (invariant I7). Priority-map entries that
// survived a restart (pinned maps, or a scheduler that kept running while
// this process restarted) are kept only if the current desired state
// explains them; everything else is removed, regardless of
// map_audit_remove_extra. Before the first snapshot nothing is touched,
// because the desired state is not known yet.
func (a *mapAuditor) startupReconcile(p *kernelPriorityTasks) {
	if a == nil || a.listKeys == nil || a.startupDone {
		return
	}
	a.startupDone = true
	if !p.synced {
		a.startupDone = false
		return
	}
	result, err := p.auditMap(a.listKeys, true)
	if err != nil {
		// Retry on the next snapshot rather than leave stale entries.
		a.startupDone = false
		return
	}
	if len(result.Removed) < len(result.Extra) {
		// Some leftover entries could not be removed (or their removal
		// was not confirmed): retry on the next snapshot.
		a.startupDone = false
	}
	p.logger.Info("priority_map_startup_reconcile",
		"scanned", result.Scanned, "kept", result.Scanned-len(result.Extra),
		"removed", len(result.Removed), "unremovable", len(result.Extra)-len(result.Removed),
		"missing", len(result.Missing), "mismatched", len(result.Mismatched))
}

func (a *mapAuditor) maybeRun(p *kernelPriorityTasks) {
	// Until the first authoritative snapshot the desired state is unknown:
	// every key would look extra, and removeExtra would delete entries the
	// pending snapshot justifies.
	if a == nil || a.interval <= 0 || a.listKeys == nil || !p.synced {
		return
	}
	now := a.now()
	if !a.last.IsZero() && now.Sub(a.last) < a.interval {
		return
	}
	a.last = now
	p.auditMap(a.listKeys, a.removeExtra)
}

// auditMap compares every key in both priority maps with the strategies the
// scheduler applied from the latest Decision Maker snapshot (p.last). It
// reports extra, missing and mismatched keys; with removeExtra it also
// removes extra keys and verifies their removal.
func (p *kernelPriorityTasks) auditMap(listKeys func() (map[uint32]struct{}, error), removeExtra bool) (mapAuditResult, error) {
	var result mapAuditResult
	keys, err := listKeys()
	if err != nil {
		p.logger.Warn("priority_map_audit", "result", "list_failed", "error", err)
		return result, err
	}
	result.Scanned = len(keys)

	desired := make(map[uint32]kernelStrategy, len(p.last))
	for pid, strategy := range p.last {
		if _, rolledBack := p.rolledBack[pid]; rolledBack {
			continue
		}
		if strategy.Priority > 0 {
			desired[uint32(pid)] = strategy
		}
	}

	for key := range keys {
		if _, ok := desired[key]; !ok {
			result.Extra = append(result.Extra, key)
		}
	}
	for key, strategy := range desired {
		if _, ok := keys[key]; !ok {
			result.Missing = append(result.Missing, key)
			continue
		}
		observed, lookupErr := p.lookup(key)
		if lookupErr != nil || !observed.matches(strategy) {
			result.Mismatched = append(result.Mismatched, key)
			attrs := []any{"result", "value_mismatch", "key", key,
				"want_execution_time", strategy.ExecutionTime, "want_priority", strategy.Priority,
				"slice_present", observed.slicePresent, "priority_present", observed.levelPresent,
				"actual_execution_time", observed.slice, "actual_priority", observed.level}
			if lookupErr != nil {
				attrs = append(attrs, "readback_error", lookupErr)
			}
			p.logger.Warn("priority_map_audit", attrs...)
		}
	}
	slices.Sort(result.Extra)
	slices.Sort(result.Missing)
	slices.Sort(result.Mismatched)

	for _, key := range result.Extra {
		observed, _ := p.lookup(key)
		attrs := []any{"result", "extra_key", "key", key,
			"actual_execution_time", observed.slice, "actual_priority", observed.level,
			"remove", removeExtra}
		if !removeExtra {
			p.logger.Warn("priority_map_audit", attrs...)
			continue
		}
		removeErr := p.writer.RemovePriorityTask(key)
		after, lookupErr := p.lookup(key)
		switch {
		case removeErr != nil:
			p.logger.Warn("priority_map_audit", append(attrs, "removal", "operation_failed", "error", removeErr)...)
		case lookupErr != nil:
			p.logger.Warn("priority_map_audit", append(attrs, "removal", "readback_failed", "error", lookupErr)...)
		case after.slicePresent || after.levelPresent:
			p.logger.Warn("priority_map_audit", append(attrs, "removal", "readback_mismatch")...)
		default:
			result.Removed = append(result.Removed, key)
			p.logger.Warn("priority_map_audit", append(attrs, "removal", "verified", "reason", "unexplained_entry")...)
		}
	}
	for _, key := range result.Missing {
		p.logger.Warn("priority_map_audit", "result", "missing_key", "key", key)
	}

	level := p.logger.Info
	if len(result.Extra) > 0 || len(result.Missing) > 0 || len(result.Mismatched) > 0 {
		level = p.logger.Warn
	}
	level("priority_map_audit_summary",
		"scanned", result.Scanned, "desired", len(desired),
		"extra", len(result.Extra), "missing", len(result.Missing),
		"mismatched", len(result.Mismatched), "removed", len(result.Removed))
	return result, nil
}
