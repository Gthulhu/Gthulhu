package scx

import (
	"bytes"
	"errors"
	"io/fs"
	"log/slog"
	"strings"
	"testing"
	"time"
)

type fakeHintStore struct {
	hints        map[int]uint64
	startTimes   map[int]uint64
	setErr       error
	getErr       error
	deleteErr    error
	overrideRead map[int]uint64
	deleteCalls  int
}

func newFakeHintStore() *fakeHintStore {
	return &fakeHintStore{
		hints:      make(map[int]uint64),
		startTimes: make(map[int]uint64),
	}
}

func (f *fakeHintStore) SetHint(tid int, startTime uint64, hint uint64) error {
	if startTime == 0 {
		return ErrTaskIdentityMismatch
	}
	if f.setErr != nil {
		return f.setErr
	}
	f.hints[tid] = hint
	f.startTimes[tid] = startTime
	return nil
}

func (f *fakeHintStore) GetHint(tid int, startTime uint64) (uint64, bool, error) {
	if startTime == 0 {
		return 0, false, ErrTaskIdentityMismatch
	}
	if f.getErr != nil {
		return 0, false, f.getErr
	}
	if v, ok := f.overrideRead[tid]; ok {
		return v, true, nil
	}
	v, ok := f.hints[tid]
	return v, ok, nil
}

func (f *fakeHintStore) DeleteHint(tid int, startTime uint64) error {
	if startTime == 0 {
		return ErrTaskIdentityMismatch
	}
	f.deleteCalls++
	if f.deleteErr != nil {
		return f.deleteErr
	}
	delete(f.hints, tid)
	return nil
}

func (f *fakeHintStore) Close() error { return nil }

type fakeTaskTable struct {
	tasks map[int]TaskState
	err   error
}

func (f *fakeTaskTable) read(tid int) (TaskState, error) {
	if f.err != nil {
		return TaskState{}, f.err
	}
	ts, ok := f.tasks[tid]
	if !ok {
		return TaskState{}, fs.ErrNotExist
	}
	return ts, nil
}

type fakeLayerObserver struct {
	layers map[int]uint32
	err    error
}

func (o *fakeLayerObserver) CurrentLayer(tid int, _ uint64) (uint32, bool, error) {
	if o.err != nil {
		return 0, false, o.err
	}
	id, ok := o.layers[tid]
	return id, ok, nil
}

func TestReconciler_ApplyLogsDegradationAndThreadAge(t *testing.T) {
	store := newFakeHintStore()
	boot := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	now := boot.Add(105 * time.Second)
	tasks := &fakeTaskTable{tasks: map[int]TaskState{
		101: {State: 'R', StartTime: 10_000},
	}}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	r := NewLayeredReconciler(ReconcilerOptions{
		Store:         store,
		LayerSliceUs:  20_000,
		ReadTaskState: tasks.read,
		Logger:        logger,
		Now:           func() time.Time { return now },
		BootTime:      boot,
		ClkTck:        100,
	})

	r.Reconcile([]Strategy{{
		PID:           101,
		Priority:      4,
		ExecutionTime: 5_000_000,
		StartTime:     10_000,
		ProvenanceID:  "plan:default/p1/uid/worker",
		PlanDerived:   true,
	}}, now.Add(-15*time.Millisecond))

	if got := store.hints[101]; got != HintLatency {
		t.Fatalf("hint[101] = %d, want %d", got, HintLatency)
	}
	if r.Stats().ActiveHints != 1 || r.Stats().DegradedApplies != 1 {
		t.Fatalf("unexpected stats: %+v", r.Stats())
	}
	logs := logBuf.String()
	for _, want := range []string{
		"requested_priority=4",
		"requested_slice_ns=5000000",
		"applied_layer=latency",
		"applied_slice_us=20000",
		"write_latency_ms=15",
		"thread_age_at_write_ms=5000",
	} {
		if !strings.Contains(logs, want) {
			t.Fatalf("expected log to contain %q, got:\n%s", want, logs)
		}
	}
}

func TestReconciler_SleepingThreadWithdrawalKeepsNeutralHintWithoutFallback(t *testing.T) {
	store := newFakeHintStore()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	tasks := &fakeTaskTable{tasks: map[int]TaskState{
		202: {State: 'S', StartTime: 500},
	}}
	obs := &fakeLayerObserver{layers: map[int]uint32{202: LayerLatency}}
	fallbackCalled := 0
	r := NewLayeredReconciler(ReconcilerOptions{
		Store:           store,
		LayerSliceUs:    20_000,
		ReadTaskState:   tasks.read,
		LayerObserver:   obs,
		ForceFallback:   func() { fallbackCalled++ },
		Now:             func() time.Time { return now },
		WithdrawalBound: 10 * time.Second,
	})

	r.Reconcile([]Strategy{{PID: 202, Priority: 2, StartTime: 500, PlanDerived: true}}, now)
	now = now.Add(time.Second)
	r.Reconcile(nil, now)
	if store.hints[202] != HintBaseline {
		t.Fatalf("expected neutral HintBaseline in map, got %d", store.hints[202])
	}

	// Sleep for 30s (> withdrawalBound): neutral hint stays in place, no EEVDF fallback.
	for i := 0; i < 30; i++ {
		now = now.Add(time.Second)
		r.Tick()
	}
	if fallbackCalled != 0 {
		t.Fatalf("sleeping thread must not trigger fallback, got %d calls", fallbackCalled)
	}
	if store.hints[202] != HintBaseline {
		t.Fatalf("neutral hint should remain while thread sleeps, got %d", store.hints[202])
	}
	stats := r.Stats()
	if stats.PendingWithdrawals != 1 || stats.SleepingWithdrawals != 1 {
		t.Fatalf("unexpected stats while sleeping: %+v", stats)
	}

	// Thread wakes up while observer still reports LayerLatency: must NOT
	// delete neutral hint or trigger fallback immediately on wake.
	tasks.tasks[202] = TaskState{State: 'R', StartTime: 500}
	now = now.Add(time.Second)
	r.Tick()
	if store.hints[202] != HintBaseline {
		t.Fatalf("must not delete neutral hint while observer reports LayerLatency")
	}
	if fallbackCalled != 0 {
		t.Fatalf("waking thread must get a full withdrawalBound window before fallback")
	}

	// Observer confirms transition to LayerBaseline; even if DeleteHint fails
	// transiently, fallback must never fire once transition is confirmed.
	obs.layers[202] = LayerBaseline
	store.deleteErr = errors.New("transient delete failure")
	for i := 0; i < 15; i++ {
		now = now.Add(time.Second)
		r.Tick()
	}
	if fallbackCalled != 0 {
		t.Fatalf("delete retry after confirmed transition must not trigger fallback, got %d", fallbackCalled)
	}

	store.deleteErr = nil
	now = now.Add(time.Second)
	r.Tick()
	if _, ok := store.hints[202]; ok {
		t.Fatalf("neutral hint should be deleted once DeleteHint succeeds")
	}
	if r.Stats().PendingWithdrawals != 0 {
		t.Fatalf("expected clean withdrawal completion, stats=%+v", r.Stats())
	}
}

func TestReconciler_WithoutObserverRetainsNeutralHintSafely(t *testing.T) {
	store := newFakeHintStore()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	tasks := &fakeTaskTable{tasks: map[int]TaskState{
		250: {State: 'R', StartTime: 600},
	}}
	fallbackCalled := 0
	r := NewLayeredReconciler(ReconcilerOptions{
		Store:           store,
		ReadTaskState:   tasks.read,
		ForceFallback:   func() { fallbackCalled++ },
		Now:             func() time.Time { return now },
		WithdrawalBound: 5 * time.Second,
	})

	r.Reconcile([]Strategy{{PID: 250, Priority: 2, StartTime: 600, PlanDerived: true}}, now)
	r.Reconcile(nil, now)

	// Without a LayerObserver, HintBaseline must be retained (never
	// prematurely deleted) and must never trigger fallback or miscount as sleeping.
	for i := 0; i < 10; i++ {
		now = now.Add(time.Second)
		r.Tick()
	}
	if store.hints[250] != HintBaseline || store.deleteCalls != 0 {
		t.Fatalf("without observer, HintBaseline must be retained (hint=%d deletes=%d)", store.hints[250], store.deleteCalls)
	}
	if fallbackCalled != 0 || r.Stats().SleepingWithdrawals != 0 {
		t.Fatalf("runnable task without observer must not fallback or count as sleeping: fallback=%d stats=%+v", fallbackCalled, r.Stats())
	}

	// Task exit clears withdrawal cleanly.
	delete(tasks.tasks, 250)
	r.Tick()
	if r.Stats().PendingWithdrawals != 0 {
		t.Fatalf("expected withdrawal to clear on task exit, stats=%+v", r.Stats())
	}
}

func TestReconciler_StuckRunnableWithdrawalTriggersFallback(t *testing.T) {
	store := newFakeHintStore()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	tasks := &fakeTaskTable{tasks: map[int]TaskState{
		303: {State: 'R', StartTime: 700},
	}}
	obs := &fakeLayerObserver{layers: map[int]uint32{303: LayerLatency}}
	fallbackCalled := 0
	r := NewLayeredReconciler(ReconcilerOptions{
		Store:           store,
		LayerSliceUs:    20_000,
		ReadTaskState:   tasks.read,
		LayerObserver:   obs,
		ForceFallback:   func() { fallbackCalled++ },
		Now:             func() time.Time { return now },
		WithdrawalBound: 10 * time.Second,
	})

	r.Reconcile([]Strategy{{PID: 303, Priority: 1, StartTime: 700, PlanDerived: true}}, now)
	r.Reconcile(nil, now)

	// Transient state read errors must not advance the runnable fallback timer.
	tasks.err = errors.New("transient EIO")
	for i := 0; i < 12; i++ {
		now = now.Add(time.Second)
		r.Tick()
	}
	if fallbackCalled != 0 {
		t.Fatalf("state read error must not trigger runnable fallback, got %d", fallbackCalled)
	}

	// Positive runnable evidence in LayerLatency past bound triggers fallback once.
	tasks.err = nil
	for i := 0; i < 12; i++ {
		now = now.Add(time.Second)
		r.Tick()
	}
	if fallbackCalled != 1 {
		t.Fatalf("expected single fallback escalation for stuck runnable thread, got %d", fallbackCalled)
	}
}

func TestReconciler_TransientIdentityErrorDoesNotOrphanOrDefeatTTL(t *testing.T) {
	store := newFakeHintStore()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	exp := now.Add(5 * time.Second)
	tasks := &fakeTaskTable{tasks: map[int]TaskState{
		350: {State: 'R', StartTime: 800},
	}}
	r := NewLayeredReconciler(ReconcilerOptions{
		Store:         store,
		ReadTaskState: tasks.read,
		Now:           func() time.Time { return now },
	})

	r.Reconcile([]Strategy{{PID: 350, Priority: 2, StartTime: 800, BoostExpiresAt: &exp, PlanDerived: true}}, now)
	if store.hints[350] != HintLatency {
		t.Fatalf("expected HintLatency")
	}

	// Transient /proc error during Tick must keep ownership alive.
	tasks.err = errors.New("transient read error")
	now = now.Add(2 * time.Second)
	r.Tick()
	if r.Stats().ActiveHints != 1 {
		t.Fatalf("transient identity error orphaned active boost: %+v", r.Stats())
	}

	// TTL expires while /proc still errors: must still withdraw with HintBaseline!
	now = now.Add(5 * time.Second)
	r.Tick()
	if store.hints[350] != HintBaseline || r.Stats().PendingWithdrawals != 1 {
		t.Fatalf("TTL expiry defeated by transient error: hint=%d stats=%+v", store.hints[350], r.Stats())
	}
}

func TestReconciler_NonPlanFailedReadbackStillTrackedAndWithdrawn(t *testing.T) {
	store := newFakeHintStore()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	tasks := &fakeTaskTable{tasks: map[int]TaskState{
		401: {State: 'R', StartTime: 901},
	}}
	r := NewLayeredReconciler(ReconcilerOptions{
		Store:         store,
		ReadTaskState: tasks.read,
		Now:           func() time.Time { return now },
	})

	// Write succeeds, but readback fails transiently.
	store.getErr = errors.New("transient readback err")
	r.Reconcile([]Strategy{{PID: 401, Priority: 2, StartTime: 901, PlanDerived: false}}, now)
	if store.hints[401] != HintLatency {
		t.Fatalf("expected write to have landed")
	}
	if r.Stats().ActiveHints != 0 || r.Stats().DegradedApplies != 0 {
		t.Fatalf("unverified apply must not count as active/degraded: %+v", r.Stats())
	}

	// Empty snapshot arrives after readback recovers: must withdraw the written hint!
	store.getErr = nil
	r.Reconcile(nil, now)
	if store.hints[401] != HintBaseline {
		t.Fatalf("failed non-plan readback leaked boost on removal: hint=%d", store.hints[401])
	}
}

func TestReconciler_ZeroStartTimeRejectedFailClosed(t *testing.T) {
	store := newFakeHintStore()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	tasks := &fakeTaskTable{tasks: map[int]TaskState{
		404: {State: 'R', StartTime: 1000},
	}}
	r := NewLayeredReconciler(ReconcilerOptions{
		Store:         store,
		ReadTaskState: tasks.read,
		Now:           func() time.Time { return now },
	})

	// Strategies without StartTime are rejected fail-closed so pidfd I3
	// identity checks are never bypassed.
	r.Reconcile([]Strategy{{PID: 404, Priority: 5, StartTime: 0}}, now)
	if _, ok := store.hints[404]; ok {
		t.Fatalf("must not apply hint when StartTime is 0")
	}
	if r.Stats().ActiveHints != 0 || r.Stats().PendingWithdrawals != 0 {
		t.Fatalf("expected empty journal after zero-start strategy: %+v", r.Stats())
	}
}

func TestReconciler_ReboostSupersedesExpiredWithdrawalBeforeFallback(t *testing.T) {
	store := newFakeHintStore()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	tasks := &fakeTaskTable{tasks: map[int]TaskState{
		505: {State: 'R', StartTime: 900},
	}}
	obs := &fakeLayerObserver{layers: map[int]uint32{505: LayerLatency}}
	fallbackCalled := 0
	r := NewLayeredReconciler(ReconcilerOptions{
		Store:           store,
		ReadTaskState:   tasks.read,
		LayerObserver:   obs,
		ForceFallback:   func() { fallbackCalled++ },
		Now:             func() time.Time { return now },
		WithdrawalBound: 5 * time.Second,
	})

	r.Reconcile([]Strategy{{PID: 505, Priority: 2, StartTime: 900, PlanDerived: true}}, now)
	r.Reconcile(nil, now)

	// Jump past withdrawalBound, then immediately receive a re-boost snapshot.
	now = now.Add(10 * time.Second)
	r.Reconcile([]Strategy{{PID: 505, Priority: 2, StartTime: 900, PlanDerived: true}}, now)
	if fallbackCalled != 0 {
		t.Fatalf("re-boost snapshot must supersede withdrawal before fallback, got %d", fallbackCalled)
	}
	if store.hints[505] != HintLatency || r.Stats().PendingWithdrawals != 0 {
		t.Fatalf("expected active re-boost, hint=%d stats=%+v", store.hints[505], r.Stats())
	}
}

func TestReconciler_PlanGenerationChangeRetriesRolledBackPlan(t *testing.T) {
	store := newFakeHintStore()
	store.overrideRead = map[int]uint64{606: 99}
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	tasks := &fakeTaskTable{tasks: map[int]TaskState{
		606: {State: 'R', StartTime: 111},
	}}
	r := NewLayeredReconciler(ReconcilerOptions{
		Store:         store,
		ReadTaskState: tasks.read,
		Now:           func() time.Time { return now },
	})

	r.Reconcile([]Strategy{{PID: 606, Priority: 2, StartTime: 111, ProvenanceID: "plan:ns/p/u/r", PolicyGeneration: 1, PlanDerived: true}}, now)
	if r.Stats().ActiveHints != 0 || r.Stats().PendingWithdrawals != 1 {
		t.Fatalf("rolled-back plan must not count as active: %+v", r.Stats())
	}

	// Fix readback and bump PolicyGeneration to 2 -> must retry and succeed!
	delete(store.overrideRead, 606)
	r.Reconcile([]Strategy{{PID: 606, Priority: 2, StartTime: 111, ProvenanceID: "plan:ns/p/u/r", PolicyGeneration: 2, PlanDerived: true}}, now)
	if store.hints[606] != HintLatency || r.Stats().ActiveHints != 1 || r.Stats().PendingWithdrawals != 0 {
		t.Fatalf("new policy generation should retry rolled-back plan: hint=%d stats=%+v", store.hints[606], r.Stats())
	}
}

func TestReconciler_StaleIncomingStartTimeStillWithdrawsLivePreviousTask(t *testing.T) {
	store := newFakeHintStore()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	tasks := &fakeTaskTable{tasks: map[int]TaskState{
		42: {State: 'R', StartTime: 700},
	}}
	r := NewLayeredReconciler(ReconcilerOptions{
		Store:         store,
		ReadTaskState: tasks.read,
		Now:           func() time.Time { return now },
	})

	r.Reconcile([]Strategy{{PID: 42, Priority: 2, StartTime: 700, PlanDerived: true}}, now)
	if store.hints[42] != HintLatency {
		t.Fatalf("expected HintLatency")
	}

	// Next snapshot sends a stale start time (500) while live 42@700 is still running.
	// Must still withdraw 42@700 rather than assuming it exited.
	r.Reconcile([]Strategy{{PID: 42, Priority: 2, StartTime: 500, PlanDerived: true}}, now)
	if store.hints[42] != HintBaseline || r.Stats().PendingWithdrawals != 1 {
		t.Fatalf("live 42@700 retained HintLatency after stale incoming startTime: hint=%d stats=%+v", store.hints[42], r.Stats())
	}
}

func TestReconciler_ZeroStartTimeAfterActiveBoostWithdrawsSafely(t *testing.T) {
	store := newFakeHintStore()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	tasks := &fakeTaskTable{tasks: map[int]TaskState{
		42: {State: 'R', StartTime: 1000},
	}}
	r := NewLayeredReconciler(ReconcilerOptions{
		Store:         store,
		ReadTaskState: tasks.read,
		Now:           func() time.Time { return now },
	})

	r.Reconcile([]Strategy{{PID: 42, Priority: 2, StartTime: 1000, PlanDerived: true}}, now)
	if store.hints[42] != HintLatency {
		t.Fatalf("expected HintLatency")
	}

	// Subsequent snapshot drops StartTime to 0 -> fails closed and withdraws 42@1000.
	r.Reconcile([]Strategy{{PID: 42, Priority: 2, StartTime: 0, PlanDerived: true}}, now)
	if store.hints[42] != HintBaseline || r.Stats().ActiveHints != 0 || r.Stats().PendingWithdrawals != 1 {
		t.Fatalf("expected withdrawal when StartTime drops to 0: hint=%d stats=%+v", store.hints[42], r.Stats())
	}
}

func TestReconciler_FailedBaselineReplacementRetainsWithdrawalAndFallback(t *testing.T) {
	store := newFakeHintStore()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	tasks := &fakeTaskTable{tasks: map[int]TaskState{
		42: {State: 'R', StartTime: 700},
	}}
	fallbackCalled := 0
	r := NewLayeredReconciler(ReconcilerOptions{
		Store:           store,
		ReadTaskState:   tasks.read,
		ForceFallback:   func() { fallbackCalled++ },
		Now:             func() time.Time { return now },
		WithdrawalBound: 5 * time.Second,
	})

	r.Reconcile([]Strategy{{PID: 42, Priority: 2, StartTime: 700, PlanDerived: true}}, now)
	if store.hints[42] != HintLatency {
		t.Fatalf("expected HintLatency")
	}

	// Non-plan baseline replacement (priority 15) fails to write HintBaseline.
	store.setErr = errors.New("bpf write failed")
	for i := 0; i < 8; i++ {
		now = now.Add(time.Second)
		r.Reconcile([]Strategy{{PID: 42, Priority: 15, StartTime: 700, PlanDerived: false}}, now)
	}
	if fallbackCalled != 1 {
		t.Fatalf("persistent failure replacing HintLatency with baseline must trigger fallback, got %d", fallbackCalled)
	}
}

func TestReconciler_SleepingThreadReadbackErrorDoesNotFallbackAfterNeutralWrite(t *testing.T) {
	store := newFakeHintStore()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	tasks := &fakeTaskTable{tasks: map[int]TaskState{
		42: {State: 'S', StartTime: 700},
	}}
	fallbackCalled := 0
	r := NewLayeredReconciler(ReconcilerOptions{
		Store:           store,
		ReadTaskState:   tasks.read,
		ForceFallback:   func() { fallbackCalled++ },
		Now:             func() time.Time { return now },
		WithdrawalBound: 5 * time.Second,
	})

	r.Reconcile([]Strategy{{PID: 42, Priority: 2, StartTime: 700, PlanDerived: true}}, now)

	// Neutral SetHint succeeds, only GetHint readback fails while thread sleeps.
	store.getErr = errors.New("transient readback err")
	r.Reconcile(nil, now)
	if store.hints[42] != HintBaseline {
		t.Fatalf("expected neutral HintBaseline written")
	}
	for i := 0; i < 15; i++ {
		now = now.Add(time.Second)
		r.Tick()
	}
	if fallbackCalled != 0 {
		t.Fatalf("sleeping thread with successful neutral write and GetHint error must not fallback, got %d", fallbackCalled)
	}
}

func TestReconciler_FailedReboostInvalidatesPriorNeutralVerification(t *testing.T) {
	store := newFakeHintStore()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	tasks := &fakeTaskTable{tasks: map[int]TaskState{
		42: {State: 'R', StartTime: 700},
	}}
	r := NewLayeredReconciler(ReconcilerOptions{
		Store:         store,
		ReadTaskState: tasks.read,
		Now:           func() time.Time { return now },
	})

	// Boost, then withdraw so withdrawing[42] has neutralHintVerified=true.
	r.Reconcile([]Strategy{{PID: 42, Priority: 2, StartTime: 700, PlanDerived: true}}, now)
	r.Reconcile(nil, now)
	if store.hints[42] != HintBaseline {
		t.Fatalf("expected HintBaseline in withdrawal")
	}

	// Re-boost writes HintLatency, then readback fails once -> rollback must
	// NOT inherit old neutralHintVerified=true; it must re-write HintBaseline.
	store.getErr = errors.New("one-shot readback err")
	r.Reconcile([]Strategy{{PID: 42, Priority: 2, StartTime: 700, PlanDerived: true}}, now)
	store.getErr = nil
	r.Tick()
	if store.hints[42] != HintBaseline {
		t.Fatalf("failed re-boost left HintLatency active instead of re-writing HintBaseline: got %d", store.hints[42])
	}
}

func TestReconciler_ReplacementForReusedTIDTracksNewTaskOnReadbackFailure(t *testing.T) {
	store := newFakeHintStore()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	tasks := &fakeTaskTable{tasks: map[int]TaskState{
		42: {State: 'R', StartTime: 700},
	}}
	r := NewLayeredReconciler(ReconcilerOptions{
		Store:         store,
		ReadTaskState: tasks.read,
		Now:           func() time.Time { return now },
	})

	r.Reconcile([]Strategy{{PID: 42, Priority: 2, StartTime: 700, PlanDerived: true}}, now)

	// Thread 42@700 exits and 42@800 reuses TID 42; apply to 42@800 succeeds
	// in BPF but GetHint readback fails.
	delete(store.hints, 42)
	tasks.tasks[42] = TaskState{State: 'R', StartTime: 800}
	store.getErr = errors.New("transient readback err")
	r.Reconcile([]Strategy{{PID: 42, Priority: 2, StartTime: 800, PlanDerived: false}}, now)
	if store.hints[42] != HintLatency {
		t.Fatalf("expected HintLatency written to 42@800")
	}

	// Empty snapshot arrives after readback recovers: must withdraw 42@800!
	store.getErr = nil
	r.Reconcile(nil, now)
	if store.hints[42] != HintBaseline {
		t.Fatalf("42@800 remained boosted after removal: hint=%d", store.hints[42])
	}
}

func TestReconciler_RedundantBaselineWriteErrorWithBaselineReadbackDoesNotFallback(t *testing.T) {
	store := newFakeHintStore()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	tasks := &fakeTaskTable{tasks: map[int]TaskState{
		42: {State: 'S', StartTime: 700},
	}}
	fallbackCalled := 0
	r := NewLayeredReconciler(ReconcilerOptions{
		Store:           store,
		ReadTaskState:   tasks.read,
		ForceFallback:   func() { fallbackCalled++ },
		Now:             func() time.Time { return now },
		WithdrawalBound: 5 * time.Second,
	})

	r.Reconcile([]Strategy{{PID: 42, Priority: 15, StartTime: 700, PlanDerived: true}}, now)
	if store.hints[42] != HintBaseline {
		t.Fatalf("expected HintBaseline")
	}

	// Simulate frozen map: SetHint fails, but GetHint confirms HintBaseline is present.
	store.setErr = errors.New("map frozen")
	r.Reconcile(nil, now)
	for i := 0; i < 10; i++ {
		now = now.Add(time.Second)
		r.Tick()
	}
	if fallbackCalled != 0 {
		t.Fatalf("confirmed HintBaseline readback must not trigger fallback on redundant write error, got %d", fallbackCalled)
	}
}
