package scx

import (
	"errors"
	"io/fs"
	"log/slog"
	"math"
	"slices"
	"time"
)

// DefaultWithdrawalBound is how long a runnable task observed in the boosted
// layer (or a failed neutral-hint write) may stay unverified during withdrawal
// before Gthulhu stops the owned scx_layered process to fall back to EEVDF.
const DefaultWithdrawalBound = 10 * time.Second

// Strategy is the scheduler-agnostic per-TID policy intent consumed by the
// scx_layered reconciler. StartTime must be non-zero so every hint operation
// is strictly bound to (TID, StartTime) for invariant I3.
type Strategy struct {
	PID              int
	Priority         int
	ExecutionTime    uint64
	StartTime        uint64
	ProvenanceID     string
	PolicyGeneration int64
	PlanDerived      bool
	BoostExpiresAt   *time.Time
}

func (s Strategy) equal(other Strategy) bool {
	if s.PID != other.PID || s.Priority != other.Priority ||
		s.ExecutionTime != other.ExecutionTime ||
		s.StartTime != other.StartTime ||
		s.ProvenanceID != other.ProvenanceID ||
		s.PolicyGeneration != other.PolicyGeneration ||
		s.PlanDerived != other.PlanDerived {
		return false
	}
	if s.BoostExpiresAt == nil || other.BoostExpiresAt == nil {
		return s.BoostExpiresAt == other.BoostExpiresAt
	}
	return s.BoostExpiresAt.Equal(*other.BoostExpiresAt)
}

// ReconcilerOptions configures a LayeredReconciler.
type ReconcilerOptions struct {
	Store           HintStore
	LayerSliceUs    uint64
	ReadTaskState   func(tid int) (TaskState, error)
	LayerObserver   LayerObserver
	ForceFallback   func()
	Logger          *slog.Logger
	Now             func() time.Time
	WithdrawalBound time.Duration
	// Optional boot time and USER_HZ (typically 100) for logging thread age
	// at hint-write time (actual layer switch happens on next select_cpu/enqueue).
	BootTime time.Time
	ClkTck   uint64
}

type appliedEntry struct {
	strategy Strategy
	mapping  BandMapping
	verified bool
}

type withdrawalEntry struct {
	strategy              Strategy
	reason                string
	since                 time.Time
	neutralWriteSucceeded bool
	neutralHintVerified   bool
	transitioned          bool
	sleeping              bool
	runnableSince         time.Time
	loggedDeferred        bool
}

// ReconcilerStats summarizes current ownership journal state.
type ReconcilerStats struct {
	ActiveHints         int
	PendingWithdrawals  int
	SleepingWithdrawals int
	DegradedApplies     uint64
}

type identityOutcome int

const (
	identityMatch identityOutcome = iota
	identityTaskExited
	identityTIDReused
	identityUnknown
)

// LayeredReconciler steers threads across scx_layered's static HintEquals
// layers using BPF_MAP_TYPE_TASK_STORAGE hints and an in-memory ownership
// journal (task storage does not support map_get_next_key iteration).
type LayeredReconciler struct {
	store           HintStore
	layerSliceUs    uint64
	readTaskState   func(tid int) (TaskState, error)
	layerObserver   LayerObserver
	forceFallback   func()
	logger          *slog.Logger
	now             func() time.Time
	withdrawalBound time.Duration
	bootTime        time.Time
	clkTck          uint64

	applied         map[int]appliedEntry
	withdrawing     map[int]withdrawalEntry
	rolledBack      map[int]struct{}
	degradedApplies uint64
}

// NewLayeredReconciler constructs a reconciler for scx_layered hint steering.
func NewLayeredReconciler(opts ReconcilerOptions) *LayeredReconciler {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	readState := opts.ReadTaskState
	if readState == nil {
		readState = func(tid int) (TaskState, error) {
			return ReadTaskState("/proc", tid)
		}
	}
	bound := opts.WithdrawalBound
	if bound <= 0 {
		bound = DefaultWithdrawalBound
	}
	sliceUs := opts.LayerSliceUs
	if sliceUs == 0 {
		sliceUs = defaultSliceUs
	}
	clkTck := opts.ClkTck
	if clkTck == 0 {
		clkTck = 100
	}
	return &LayeredReconciler{
		store:           opts.Store,
		layerSliceUs:    sliceUs,
		readTaskState:   readState,
		layerObserver:   opts.LayerObserver,
		forceFallback:   opts.ForceFallback,
		logger:          logger,
		now:             now,
		withdrawalBound: bound,
		bootTime:        opts.BootTime,
		clkTck:          clkTck,
		applied:         make(map[int]appliedEntry),
		withdrawing:     make(map[int]withdrawalEntry),
		rolledBack:      make(map[int]struct{}),
	}
}

// Stats returns a snapshot of the ownership journal counters.
func (r *LayeredReconciler) Stats() ReconcilerStats {
	active := 0
	for pid, entry := range r.applied {
		if _, rb := r.rolledBack[pid]; rb || !entry.verified {
			continue
		}
		active++
	}
	sleeping := 0
	for _, w := range r.withdrawing {
		if w.sleeping {
			sleeping++
		}
	}
	return ReconcilerStats{
		ActiveHints:         active,
		PendingWithdrawals:  len(r.withdrawing),
		SleepingWithdrawals: sleeping,
		DegradedApplies:     r.degradedApplies,
	}
}

// Reconcile applies an authoritative strategies snapshot from Decision Maker.
func (r *LayeredReconciler) Reconcile(snapshot []Strategy, receivedAt time.Time) {
	desired := make(map[int]Strategy, len(snapshot))
	removeReason := make(map[int]string)

	for _, s := range snapshot {
		if s.PID <= 0 || uint64(s.PID) > math.MaxInt32 {
			r.logger.Warn("scx_layered: ignoring strategy with invalid pid", "pid", s.PID)
			continue
		}
		// Require an explicit StartTime from Decision Maker so every pidfd
		// hint operation enforces invariant I3 without ambiguous re-binding.
		if s.StartTime == 0 {
			r.logger.Warn("scx_layered: ignoring strategy without start_time", "pid", s.PID, "provenance", s.ProvenanceID)
			removeReason[s.PID] = "missing_start_time"
			continue
		}
		// Check TTL before identity so a transient /proc read error never
		// orphans an expired boost.
		if r.boostExpired(s) {
			removeReason[s.PID] = "boost_expired"
			continue
		}
		outcome, err := r.checkIdentity(s)
		if outcome != identityMatch {
			r.logIdentityOutcome(s, outcome, err)
			switch outcome {
			case identityTaskExited:
				removeReason[s.PID] = "task_exited"
			case identityTIDReused:
				removeReason[s.PID] = "tid_reused"
			default:
				removeReason[s.PID] = "identity_unknown"
			}
			continue
		}
		desired[s.PID] = s // last-wins, matching qumun
	}

	var changed, removed []int
	for pid, s := range desired {
		prev, ok := r.applied[pid]
		if !ok || !s.equal(prev.strategy) {
			changed = append(changed, pid)
			continue
		}
		// Retry non-plan entries whose previous apply could not be verified.
		if !prev.verified {
			if _, rb := r.rolledBack[pid]; !rb {
				changed = append(changed, pid)
			}
		}
	}
	for pid := range r.applied {
		if _, ok := desired[pid]; !ok {
			removed = append(removed, pid)
		}
	}
	slices.Sort(changed)
	slices.Sort(removed)

	for _, pid := range changed {
		s := desired[pid]
		prev, hadPrev := r.applied[pid]
		delete(r.rolledBack, pid)
		if s.Priority <= 0 {
			if hadPrev {
				delete(r.applied, pid)
				r.withdrawIfPrevAlive(prev.strategy, "non_positive_priority")
			}
			continue
		}
		r.applyStrategy(s, prev, hadPrev, receivedAt)
	}

	for _, pid := range removed {
		prev := r.applied[pid]
		delete(r.rolledBack, pid)
		delete(r.applied, pid)
		reason := "strategy_removed"
		if rsn, ok := removeReason[pid]; ok {
			reason = rsn
		}
		// Never skip withdrawal based on an incoming stale strategy's start
		// time; check prev.strategy itself to verify whether the previously
		// boosted thread actually exited.
		r.withdrawIfPrevAlive(prev.strategy, reason)
	}

	r.retryWithdrawals()
}

// Tick runs between Decision Maker snapshots to enforce boost TTLs, drop
// confirmed exited/reused TIDs, and advance pending neutral-hint withdrawals.
func (r *LayeredReconciler) Tick() {
	pids := make([]int, 0, len(r.applied))
	for pid := range r.applied {
		pids = append(pids, pid)
	}
	slices.Sort(pids)

	for _, pid := range pids {
		entry := r.applied[pid]
		if _, rb := r.rolledBack[pid]; rb {
			continue
		}
		// Enforce TTL before identity checks so transient /proc errors cannot
		// defeat boost expiration.
		if r.boostExpired(entry.strategy) {
			delete(r.applied, pid)
			r.withdrawIfPrevAlive(entry.strategy, "boost_expired")
			continue
		}
		outcome, err := r.checkIdentity(entry.strategy)
		switch outcome {
		case identityMatch:
			continue
		case identityUnknown:
			// Keep ownership on transient /proc read errors so TTL and future
			// snapshots still withdraw the hint.
			r.logIdentityOutcome(entry.strategy, outcome, err)
			continue
		case identityTaskExited, identityTIDReused:
			r.logIdentityOutcome(entry.strategy, outcome, err)
			delete(r.applied, pid)
			delete(r.withdrawing, pid)
		}
	}

	r.retryWithdrawals()
}

// ReportShutdown logs any active or pending-withdrawal entries when the
// scheduler stops (kernelFallback is true once scx_layered has exited).
func (r *LayeredReconciler) ReportShutdown(trigger, detail string, kernelFallback bool, elapsed time.Duration) {
	tids := make([]int, 0, len(r.applied)+len(r.withdrawing))
	seen := make(map[int]struct{}, len(r.applied)+len(r.withdrawing))
	for pid := range r.applied {
		if _, rb := r.rolledBack[pid]; rb {
			continue
		}
		tids = append(tids, pid)
		seen[pid] = struct{}{}
	}
	for pid := range r.withdrawing {
		if _, ok := seen[pid]; !ok {
			tids = append(tids, pid)
		}
	}
	slices.Sort(tids)
	r.logger.Warn("scx_layered_shutdown",
		"trigger", trigger,
		"detail", detail,
		"kernel_fallback", kernelFallback,
		"tids", tids,
		"rollback_ms", elapsed.Milliseconds(),
	)
}

func (r *LayeredReconciler) withdrawIfPrevAlive(prev Strategy, reason string) {
	outcome, _ := r.checkIdentity(prev)
	if outcome == identityTaskExited || outcome == identityTIDReused {
		delete(r.withdrawing, prev.PID)
		r.logger.Info("scx_layered: cleared exited task from hint journal",
			"pid", prev.PID, "reason", reason)
		return
	}
	r.beginWithdrawal(prev, reason)
}

func (r *LayeredReconciler) applyStrategy(s Strategy, prev appliedEntry, hadPrev bool, receivedAt time.Time) {
	mapping := MapPriority(s.Priority, s.ExecutionTime, r.layerSliceUs)
	if !mapping.Active {
		return
	}

	// If a prior withdrawal for this exact thread had verified HintBaseline,
	// attempting to write a non-baseline hint invalidates that verification so
	// a failed re-boost cannot inherit neutralHintVerified=true.
	if mapping.Hint != HintBaseline {
		if w, ok := r.withdrawing[s.PID]; ok && w.strategy.StartTime == s.StartTime {
			w.neutralWriteSucceeded = false
			w.neutralHintVerified = false
			w.transitioned = false
			w.runnableSince = time.Time{}
			r.withdrawing[s.PID] = w
		}
	}

	err := r.store.SetHint(s.PID, s.StartTime, mapping.Hint)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrTaskIdentityMismatch) {
		r.logger.Warn("scx_layered: skipped hint apply for exited or reused task", "pid", s.PID, "error", err)
		return
	}
	gotHint, present, lookupErr := r.store.GetHint(s.PID, s.StartTime)
	if errors.Is(lookupErr, fs.ErrNotExist) || errors.Is(lookupErr, ErrTaskIdentityMismatch) {
		r.logger.Warn("scx_layered: task exited or changed during apply readback", "pid", s.PID, "error", lookupErr)
		return
	}

	verified := err == nil && lookupErr == nil && present && gotHint == mapping.Hint
	if !verified {
		r.logger.Warn("scx_layered: hint apply failed verification",
			"pid", s.PID,
			"provenance", s.ProvenanceID,
			"want_hint", mapping.Hint,
			"got_hint", gotHint,
			"present", present,
			"error", err,
			"readback_error", lookupErr,
		)
		// Only treat prev as the same live thread being replaced when its
		// StartTime matches s. If TID was reused by a new thread s, prev is
		// already dead and s itself owns the failed apply.
		sameTask := hadPrev && prev.strategy.StartTime == s.StartTime
		if sameTask && prev.mapping.Hint == HintLatency {
			delete(r.applied, s.PID)
			if s.PlanDerived {
				r.applied[s.PID] = appliedEntry{strategy: s, mapping: mapping, verified: false}
				r.rolledBack[s.PID] = struct{}{}
			}
			r.beginWithdrawal(prev.strategy, "replacement_apply_unverified")
			return
		}
		if hadPrev && !sameTask {
			delete(r.applied, s.PID)
			delete(r.withdrawing, s.PID)
		}
		if s.PlanDerived {
			// Record failed plan in journal + rolledBack so unchanged snapshots
			// do not retry a broken plan in a tight loop (matches qumun).
			r.applied[s.PID] = appliedEntry{strategy: s, mapping: mapping, verified: false}
			r.rolledBack[s.PID] = struct{}{}
			r.beginWithdrawal(s, "rollback_apply_unverified")
			return
		}
		// Journal any non-plan write that may have succeeded (write returned
		// nil, or readback could not confirm absence) so a later removal
		// withdraws it instead of leaking an untracked hint.
		if err == nil || lookupErr != nil || present {
			r.applied[s.PID] = appliedEntry{strategy: s, mapping: mapping, verified: false}
		}
		return
	}

	// Only supersede an in-flight withdrawal after the new hint write is
	// verified; if a replacement failed above, any existing withdrawal stays
	// active with its original start timestamp.
	delete(r.withdrawing, s.PID)
	r.applied[s.PID] = appliedEntry{strategy: s, mapping: mapping, verified: true}

	if mapping.Degraded {
		r.degradedApplies++
		r.logger.Warn("scx_layered: degraded fine-grained strategy to coarse layer",
			"pid", s.PID,
			"provenance", s.ProvenanceID,
			"requested_priority", s.Priority,
			"requested_slice_ns", s.ExecutionTime,
			"applied_layer", mapping.Layer,
			"applied_hint", mapping.Hint,
			"applied_preempt", mapping.Preempt,
			"applied_slice_us", mapping.AppliedSliceUs,
			"reason", mapping.DegradeReason,
		)
	}

	attrs := []any{
		"pid", s.PID,
		"provenance", s.ProvenanceID,
		"layer", mapping.Layer,
		"hint", mapping.Hint,
		"applied_slice_us", mapping.AppliedSliceUs,
	}
	now := r.now()
	if !receivedAt.IsZero() {
		attrs = append(attrs, "write_latency_ms", now.Sub(receivedAt).Milliseconds())
	}
	if !r.bootTime.IsZero() && s.StartTime > 0 && r.clkTck > 0 {
		createdAt := r.bootTime.Add(time.Duration(s.StartTime) * time.Second / time.Duration(r.clkTck))
		if age := now.Sub(createdAt); age >= 0 {
			attrs = append(attrs, "thread_age_at_write_ms", age.Milliseconds())
		}
	}
	r.logger.Info("scx_layered: applied task hint", attrs...)
}

func (r *LayeredReconciler) beginWithdrawal(s Strategy, reason string) {
	now := r.now()
	var w withdrawalEntry
	if existing, ok := r.withdrawing[s.PID]; ok && existing.strategy.StartTime == s.StartTime {
		// Preserve the original withdrawal deadline across repeated snapshots.
		w = existing
	} else {
		w = withdrawalEntry{
			strategy: s,
			reason:   reason,
			since:    now,
		}
	}
	if !w.neutralHintVerified {
		r.tryWriteNeutralHint(&w)
		if w.reason == "task_exited" {
			delete(r.withdrawing, s.PID)
			return
		}
	}
	if w.neutralHintVerified {
		if r.tryFinishWithdrawal(&w, now) {
			delete(r.withdrawing, s.PID)
			return
		}
	}
	r.withdrawing[s.PID] = w
}

func (r *LayeredReconciler) tryWriteNeutralHint(w *withdrawalEntry) {
	s := w.strategy
	var writeErr error
	if !w.neutralWriteSucceeded {
		writeErr = r.store.SetHint(s.PID, s.StartTime, HintBaseline)
		if errors.Is(writeErr, fs.ErrNotExist) || errors.Is(writeErr, ErrTaskIdentityMismatch) {
			r.logger.Info("scx_layered: task exited before neutral hint write", "pid", s.PID, "reason", w.reason)
			w.reason = "task_exited"
			return
		}
		if writeErr == nil {
			w.neutralWriteSucceeded = true
		}
	}

	got, present, lookupErr := r.store.GetHint(s.PID, s.StartTime)
	if errors.Is(lookupErr, fs.ErrNotExist) || errors.Is(lookupErr, ErrTaskIdentityMismatch) {
		r.logger.Info("scx_layered: task exited during neutral hint readback", "pid", s.PID, "reason", w.reason)
		w.reason = "task_exited"
		return
	}
	// If readback positively confirms HintBaseline is already in the map
	// (e.g. redundant write against a frozen/read-only map), withdrawal is
	// verified regardless of writeErr.
	if lookupErr == nil && present && got == HintBaseline {
		w.neutralWriteSucceeded = true
		w.neutralHintVerified = true
		w.runnableSince = time.Time{}
		r.logger.Info("scx_layered: wrote neutral baseline hint for withdrawal",
			"pid", s.PID, "reason", w.reason, "hint", HintBaseline)
		return
	}
	if lookupErr == nil && (!present || got != HintBaseline) {
		w.neutralWriteSucceeded = false
	}
	r.logger.Warn("scx_layered: neutral hint write not verified",
		"pid", s.PID, "reason", w.reason, "error", writeErr, "readback_error", lookupErr,
		"present", present, "got_hint", got)
}

// tryFinishWithdrawal checks whether a thread with verified HintBaseline has
// exited or been confirmed out of LayerLatency by LayerObserver.
//
// Deleting a hint in scx_layered does not evict a task from its layer, and an
// already-queued task can experience a context switch without running
// select_cpu/enqueue hint refresh. Therefore HintBaseline is ONLY deleted once
// LayerObserver positively confirms the thread left LayerLatency (or the thread
// exits). When LayerObserver is unavailable, HintBaseline stays in
// task_hint_map until task exit or re-boost.
func (r *LayeredReconciler) tryFinishWithdrawal(w *withdrawalEntry, now time.Time) bool {
	s := w.strategy
	ts, stateErr := r.readTaskState(s.PID)
	if errors.Is(stateErr, fs.ErrNotExist) {
		r.logger.Info("scx_layered: withdrawn task exited", "pid", s.PID, "reason", w.reason)
		return true
	}
	if stateErr == nil && s.StartTime != 0 && ts.StartTime != s.StartTime {
		r.logger.Info("scx_layered: withdrawn task exited (tid reused)", "pid", s.PID, "reason", w.reason)
		return true
	}

	w.sleeping = stateErr == nil && !IsRunnable(ts.State)

	// Once transition out of LayerLatency is confirmed, only neutral-hint
	// cleanup remains; delete errors retry without ever triggering fallback.
	if w.transitioned {
		w.runnableSince = time.Time{}
		return r.tryDeleteNeutralHint(w, now)
	}

	if r.layerObserver == nil {
		w.runnableSince = time.Time{}
		if !w.loggedDeferred {
			w.loggedDeferred = true
			r.logger.Info("scx_layered: layer observer unavailable; retaining verified neutral hint until task exit",
				"pid", s.PID, "reason", w.reason)
		}
		return false
	}

	layerID, ok, obsErr := r.layerObserver.CurrentLayer(s.PID, s.StartTime)
	if errors.Is(obsErr, fs.ErrNotExist) || errors.Is(obsErr, ErrTaskIdentityMismatch) {
		r.logger.Info("scx_layered: withdrawn task exited during layer check", "pid", s.PID, "reason", w.reason)
		return true
	}
	if obsErr != nil || !ok {
		w.runnableSince = time.Time{}
		return false
	}
	if layerID != LayerLatency {
		w.transitioned = true
		w.sleeping = false
		w.runnableSince = time.Time{}
		return r.tryDeleteNeutralHint(w, now)
	}

	// Positively observed still in LayerLatency. Only advance the fallback
	// timer with positive evidence that the thread is runnable ('R'); sleeping
	// threads or unreadable /proc states keep HintBaseline and retry.
	if stateErr == nil && IsRunnable(ts.State) {
		if w.runnableSince.IsZero() {
			w.runnableSince = now
		}
		return false
	}
	w.runnableSince = time.Time{}
	if w.sleeping && !w.loggedDeferred && now.Sub(w.since) > r.withdrawalBound {
		w.loggedDeferred = true
		r.logger.Info("scx_layered: keeping neutral hint for sleeping thread; retrying withdrawal",
			"pid", s.PID, "state", string(ts.State), "reason", w.reason)
	}
	return false
}

func (r *LayeredReconciler) tryDeleteNeutralHint(w *withdrawalEntry, now time.Time) bool {
	s := w.strategy
	if err := r.store.DeleteHint(s.PID, s.StartTime); err != nil &&
		!errors.Is(err, fs.ErrNotExist) && !errors.Is(err, ErrTaskIdentityMismatch) {
		r.logger.Warn("scx_layered: neutral hint delete failed after transition, will retry",
			"pid", s.PID, "error", err)
		return false
	}
	r.logger.Info("scx_layered: verified withdrawal and deleted neutral hint",
		"pid", s.PID,
		"reason", w.reason,
		"withdrawal_ms", now.Sub(w.since).Milliseconds(),
	)
	return true
}

func (r *LayeredReconciler) retryWithdrawals() {
	pids := make([]int, 0, len(r.withdrawing))
	for pid := range r.withdrawing {
		pids = append(pids, pid)
	}
	slices.Sort(pids)

	now := r.now()
	for _, pid := range pids {
		w := r.withdrawing[pid]
		if !w.neutralHintVerified {
			r.tryWriteNeutralHint(&w)
			if w.reason == "task_exited" {
				delete(r.withdrawing, pid)
				continue
			}
			if !w.neutralHintVerified {
				if !w.neutralWriteSucceeded {
					r.withdrawing[pid] = w
					if now.Sub(w.since) > r.withdrawalBound {
						r.escalateFallback(pid, w, "neutral_hint_write_timeout")
					}
					continue
				}
				// Neutral write succeeded and only GetHint readback is failing.
				// Sleeping threads cannot run in the boosted layer while asleep,
				// so only escalate when there is positive runnable evidence.
				ts, stateErr := r.readTaskState(pid)
				if errors.Is(stateErr, fs.ErrNotExist) || (stateErr == nil && w.strategy.StartTime != 0 && ts.StartTime != w.strategy.StartTime) {
					delete(r.withdrawing, pid)
					continue
				}
				w.sleeping = stateErr == nil && !IsRunnable(ts.State)
				if stateErr == nil && IsRunnable(ts.State) {
					if w.runnableSince.IsZero() {
						w.runnableSince = now
					}
				} else {
					w.runnableSince = time.Time{}
				}
				r.withdrawing[pid] = w
				if !w.runnableSince.IsZero() && now.Sub(w.runnableSince) > r.withdrawalBound {
					r.escalateFallback(pid, w, "neutral_hint_readback_timeout")
				}
				continue
			}
		}

		if r.tryFinishWithdrawal(&w, now) {
			delete(r.withdrawing, pid)
			continue
		}
		r.withdrawing[pid] = w

		if !w.transitioned && !w.runnableSince.IsZero() && now.Sub(w.runnableSince) > r.withdrawalBound {
			r.escalateFallback(pid, w, "runnable_layer_transition_timeout")
		}
	}
}

func (r *LayeredReconciler) escalateFallback(pid int, w withdrawalEntry, cause string) {
	if r.forceFallback == nil {
		return
	}
	r.logger.Error("scx_layered: withdrawal unverified within bound, stopping scheduler for EEVDF fallback",
		"pid", pid,
		"reason", w.reason,
		"cause", cause,
		"bound", r.withdrawalBound.String(),
	)
	fn := r.forceFallback
	r.forceFallback = nil // fire once
	fn()
}

func (r *LayeredReconciler) boostExpired(s Strategy) bool {
	return s.BoostExpiresAt != nil && !r.now().Before(*s.BoostExpiresAt)
}

func (r *LayeredReconciler) checkIdentity(s Strategy) (identityOutcome, error) {
	if s.StartTime == 0 {
		return identityUnknown, nil
	}
	ts, err := r.readTaskState(s.PID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return identityTaskExited, nil
	case err != nil:
		return identityUnknown, err
	case ts.StartTime != s.StartTime:
		return identityTIDReused, nil
	}
	return identityMatch, nil
}

func (r *LayeredReconciler) logIdentityOutcome(s Strategy, outcome identityOutcome, err error) {
	reason := "identity_unknown"
	switch outcome {
	case identityTaskExited:
		reason = "task_exited"
	case identityTIDReused:
		reason = "tid_reused"
	}
	attrs := []any{"pid", s.PID, "start_time", s.StartTime, "reason", reason}
	if err != nil {
		attrs = append(attrs, "error", err)
	}
	r.logger.Warn("scx_layered: task identity check failed", attrs...)
}
