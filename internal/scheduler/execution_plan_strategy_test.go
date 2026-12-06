package scheduler

import (
	"bytes"
	"errors"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"github.com/Gthulhu/api/decisionmaker/domain"
)

// planExpiry is far in the future so tests using the wall clock never see
// the boost expire.
var planExpiry = time.Date(2099, 1, 1, 0, 0, 30, 0, time.UTC)

func planStrategy(role string) kernelStrategy {
	expires := planExpiry
	return kernelStrategy{
		PID: 300, Priority: 10, ExecutionTime: 2000000, StartTime: 42,
		ExecutionPlan: &domain.ExecutionPlanMatch{
			PolicyNamespace: "llm", PolicyName: "decode", PolicyGeneration: 3, PodUID: "pod-1",
			Role: role, ExecutionClass: "latency-critical", Adapter: "fixture", Reason: "comm == decode",
			Claims: []string{"uid@1:gpu.example.com/pool/gpu0"}, BoostExpiresAt: &expires,
		},
	}
}

func TestExecutionPlanStrategyIsVerifiedAndLogged(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}}
	var logs bytes.Buffer
	p := kernelPriorityTasks{writer: m, lookup: m.lookup, logger: slog.New(slog.NewJSONHandler(&logs, nil))}

	p.reconcile([]kernelStrategy{planStrategy("decode")})
	p.reconcile([]kernelStrategy{planStrategy("decode")}) // unchanged: no new write
	p.reconcile(nil)

	if !reflect.DeepEqual(m.updated, []uint32{300}) || !reflect.DeepEqual(m.removed, []uint32{300}) {
		t.Fatalf("update=%v remove=%v", m.updated, m.removed)
	}
	records := readPriorityLogs(t, &logs)
	if len(records) != 2 {
		t.Fatalf("want apply and remove records, got %v", records)
	}
	apply, remove := records[0], records[1]
	for key, want := range map[string]any{
		"msg": "execution_plan_apply", "result": "verified", "policy_name": "decode", "role": "decode",
		"generation": float64(3), "pod_uid": "pod-1", "adapter": "fixture", "boost_expires_at": "2099-01-01T00:00:30Z",
	} {
		if apply[key] != want {
			t.Fatalf("apply %s = %v, want %v (%v)", key, apply[key], want, apply)
		}
	}
	if remove["msg"] != "execution_plan_remove" || remove["reason"] != "strategy_removed" || remove["map_removed"] != true {
		t.Fatalf("unexpected removal record %v", remove)
	}
}

func TestExecutionPlanRoleChangeIsAReplacement(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}}
	var logs bytes.Buffer
	p := kernelPriorityTasks{writer: m, lookup: m.lookup, logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	p.reconcile([]kernelStrategy{planStrategy("decode")})
	logs.Reset()
	p.reconcile([]kernelStrategy{planStrategy("communication")})

	records := readPriorityLogs(t, &logs)
	if len(records) != 2 || records[0]["msg"] != "execution_plan_remove" || records[0]["reason"] != "strategy_replaced" ||
		records[1]["msg"] != "execution_plan_apply" {
		t.Fatalf("role change must log a replacement then an apply: %v", records)
	}
}

func TestReleaseReasonAndLatencyAreReported(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}}
	var logs bytes.Buffer
	now := time.Date(2026, 12, 1, 0, 1, 0, 0, time.UTC)
	p := kernelPriorityTasks{writer: m, lookup: m.lookup, logger: slog.New(slog.NewJSONHandler(&logs, nil)),
		now: func() time.Time { return now }}
	p.reconcile([]kernelStrategy{planStrategy("decode"), {PID: 301, Priority: 3, ExecutionTime: 1}})
	logs.Reset()

	match := planStrategy("decode").ExecutionPlan
	p.removals = []kernelRemoval{
		{PID: 300, StartTime: 42, Reason: "awaiting_preview", ReleasedAt: now.Add(-time.Minute), ExecutionPlan: match}, // older withdrawal
		{PID: 300, StartTime: 42, Reason: "claim_released", Detail: "gpu (gpu.example.com/pool/gpu0)", ReleasedAt: now.Add(-1500 * time.Millisecond), ExecutionPlan: match},
		{PID: 301, StartTime: 999, Reason: "pod_deleted", ReleasedAt: now}, // other task instance: not used
	}
	p.reconcile(nil)

	records := readPriorityLogs(t, &logs)
	var planRemoval, release, plain map[string]any
	for _, r := range records {
		switch r["msg"] {
		case "execution_plan_remove":
			planRemoval = r
		case "strategy_release":
			release = r
		case "Removed priority task":
			plain = r
		}
	}
	if planRemoval == nil || planRemoval["reason"] != "claim_released" || planRemoval["map_removed"] != true {
		t.Fatalf("plan removal must carry the release reason: %v", records)
	}
	if release == nil || release["release_to_removal_ms"] != float64(1500) || release["detail"] != "gpu (gpu.example.com/pool/gpu0)" {
		t.Fatalf("release latency not reported: %v", release)
	}
	if plain == nil || plain["reason"] != "strategy_removed" {
		t.Fatalf("a removal for another task instance must not be used: %v", plain)
	}
	if p.removals != nil {
		t.Fatal("removals apply to one snapshot only")
	}
}

func TestUnverifiedPlanApplyIsRolledBack(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}}
	var logs bytes.Buffer
	p := kernelPriorityTasks{writer: m, lookup: m.lookup, logger: slog.New(slog.NewJSONHandler(&logs, nil))}

	// The write "succeeds" but the map holds different values.
	m.ignoreUpdate = true
	m.entries[300] = priorityTaskReadback{true, true, 1, 1}
	p.reconcile([]kernelStrategy{planStrategy("decode")})
	if _, ok := m.entries[300]; ok {
		t.Fatal("an unverified plan entry must be removed")
	}
	if !bytes.Contains(logs.Bytes(), []byte(`"msg":"execution_plan_rollback"`)) ||
		!bytes.Contains(logs.Bytes(), []byte(`"trigger":"readback_mismatch","removed":true`)) {
		t.Fatalf("rollback must be logged with trigger and outcome: %s", logs.String())
	}

	// An unchanged snapshot does not re-apply it, and the audit does not
	// report it as missing.
	m.ignoreUpdate = false
	m.updated = nil
	p.reconcile([]kernelStrategy{planStrategy("decode")})
	if len(m.updated) != 0 {
		t.Fatalf("rolled-back strategy re-applied: %v", m.updated)
	}
	result, err := p.auditMap(mapKeys(m), false)
	if err != nil || len(result.Missing) != 0 {
		t.Fatalf("rolled-back entry reported as missing: %+v %v", result, err)
	}

	// A changed strategy is tried again.
	changed := planStrategy("decode")
	changed.ExecutionPlan.PolicyGeneration = 4
	p.reconcile([]kernelStrategy{changed})
	if !reflect.DeepEqual(m.updated, []uint32{300}) || m.entries[300].level != 10 {
		t.Fatalf("changed strategy must be applied: %v %+v", m.updated, m.entries[300])
	}
}

func TestUpdateErrorRollsBack(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}, updateErr: errors.New("map full")}
	var logs bytes.Buffer
	p := kernelPriorityTasks{writer: m, lookup: m.lookup, logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	p.reconcile([]kernelStrategy{planStrategy("decode")})
	if !bytes.Contains(logs.Bytes(), []byte(`"trigger":"operation_failed"`)) {
		t.Fatalf("failed write must trigger a rollback: %s", logs.String())
	}
}

func TestNodePolicyMismatchIsNotRolledBack(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}, ignoreUpdate: true}
	var logs bytes.Buffer
	p := kernelPriorityTasks{writer: m, lookup: m.lookup, logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	p.reconcile([]kernelStrategy{threadStrategy()})
	if bytes.Contains(logs.Bytes(), []byte("execution_plan_rollback")) || len(m.removed) != 0 {
		t.Fatalf("node-policy behaviour is unchanged: %s", logs.String())
	}
}

func TestReportShutdown(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}}
	var logs bytes.Buffer
	p := kernelPriorityTasks{writer: m, lookup: m.lookup, logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	other := planStrategy("decode")
	other.PID = 301
	p.reconcile([]kernelStrategy{planStrategy("decode"), other, {PID: 400, Priority: 3, ExecutionTime: 1}})
	logs.Reset()
	p.reportShutdown("sched_ext_exit", "runnable task stall", true, 0)
	records := readPriorityLogs(t, &logs)
	if len(records) != 1 {
		t.Fatalf("want one record, got %v", records)
	}
	r := records[0]
	if r["trigger"] != "sched_ext_exit" || r["kernel_fallback"] != true || r["detail"] != "runnable task stall" ||
		!reflect.DeepEqual(r["tids"], []any{float64(300), float64(301)}) ||
		!reflect.DeepEqual(r["pods"], []any{"pod-1"}) || !reflect.DeepEqual(r["policies"], []any{"llm/decode@3"}) {
		t.Fatalf("unexpected shutdown record %v", r)
	}
}

func TestExpiredPlanBoostIsEnforcedLocally(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}}
	var logs bytes.Buffer
	now := planExpiry.Add(-30 * time.Second)
	p := kernelPriorityTasks{writer: m, lookup: m.lookup, logger: slog.New(slog.NewJSONHandler(&logs, nil)),
		now: func() time.Time { return now }}
	p.reconcile([]kernelStrategy{planStrategy("decode")})
	if _, ok := m.entries[300]; !ok {
		t.Fatal("boost should be applied before its deadline")
	}

	// No new snapshot (Decision Maker outage): the deadline still applies.
	now = now.Add(31 * time.Second)
	p.verifyIdentities()
	if _, ok := m.entries[300]; ok {
		t.Fatal("expired boost must be removed between snapshots")
	}
	if !bytes.Contains(logs.Bytes(), []byte(`"reason":"boost_expired"`)) {
		t.Fatalf("removal reason missing: %s", logs.String())
	}

	// A late snapshot still carrying the expired strategy is not applied.
	m.updated = nil
	p.reconcile([]kernelStrategy{planStrategy("decode")})
	if len(m.updated) != 0 {
		t.Fatalf("expired strategy re-applied: %v", m.updated)
	}
}

func TestReleaseRequiresMatchingProvenance(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}}
	var logs bytes.Buffer
	p := kernelPriorityTasks{writer: m, lookup: m.lookup, logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	explicit := kernelStrategy{PID: 300, Priority: 3, ExecutionTime: 1, StartTime: 42}
	p.reconcile([]kernelStrategy{explicit})
	logs.Reset()

	// A leftover plan withdrawal for the same task must not be attributed
	// to the explicit strategy's removal.
	p.removals = []kernelRemoval{{PID: 300, StartTime: 42, Reason: "claim_released", ExecutionPlan: planStrategy("decode").ExecutionPlan}}
	p.reconcile(nil)
	if bytes.Contains(logs.Bytes(), []byte("claim_released")) || bytes.Contains(logs.Bytes(), []byte("strategy_release")) {
		t.Fatalf("explicit strategy inherited a plan release: %s", logs.String())
	}
}

func TestReleaseLatencyOnlyAfterVerifiedRemoval(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}}
	var logs bytes.Buffer
	p := kernelPriorityTasks{writer: m, lookup: m.lookup, logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	p.reconcile([]kernelStrategy{planStrategy("decode")})
	logs.Reset()
	m.ignoreRemove = true
	p.removals = []kernelRemoval{{PID: 300, StartTime: 42, Reason: "pod_deleted", ExecutionPlan: planStrategy("decode").ExecutionPlan}}
	p.reconcile(nil)
	if bytes.Contains(logs.Bytes(), []byte("release_to_removal_ms")) || !bytes.Contains(logs.Bytes(), []byte(`"msg":"strategy_release_failed"`)) {
		t.Fatalf("a failed removal must not report a release latency: %s", logs.String())
	}
}

func TestReplacementKeepsReleaseReason(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}}
	var logs bytes.Buffer
	p := kernelPriorityTasks{writer: m, lookup: m.lookup, logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	a := planStrategy("decode")
	p.reconcile([]kernelStrategy{a})
	logs.Reset()

	// Policy A is deleted while policy B takes over the same task.
	b := planStrategy("decode")
	b.ExecutionPlan.PolicyName = "other"
	b.Priority = 5
	p.removals = []kernelRemoval{{PID: 300, StartTime: 42, Reason: "policy_deleted", ReleasedAt: time.Now(), ExecutionPlan: a.ExecutionPlan}}
	p.reconcile([]kernelStrategy{b})

	records := readPriorityLogs(t, &logs)
	if len(records) < 2 || records[0]["msg"] != "execution_plan_remove" || records[0]["reason"] != "policy_deleted" {
		t.Fatalf("the replaced plan must keep its withdrawal reason: %v", records)
	}
	found := false
	for _, r := range records {
		found = found || (r["msg"] == "strategy_release" && r["reason"] == "policy_deleted")
	}
	if !found {
		t.Fatalf("replacement must report the release: %v", records)
	}
}

func TestUnverifiedRollbackIsRetriedThenForcesFallback(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}}
	var logs bytes.Buffer
	now := planExpiry.Add(-time.Hour)
	fellBack := 0
	p := kernelPriorityTasks{writer: m, lookup: m.lookup, logger: slog.New(slog.NewJSONHandler(&logs, nil)),
		now: func() time.Time { return now }, forceFallback: func() { fellBack++ }}

	// The write lands wrong and the delete does not work either.
	m.ignoreUpdate, m.ignoreRemove = true, true
	m.entries[300] = priorityTaskReadback{true, true, 1, 1}
	p.reconcile([]kernelStrategy{planStrategy("decode")})
	if _, ok := p.pending[300]; !ok {
		t.Fatal("an unverified rollback must stay pending")
	}

	// Retried every iteration, unchanged snapshots notwithstanding.
	m.removed = nil
	p.reconcile([]kernelStrategy{planStrategy("decode")})
	p.verifyIdentities()
	if len(m.removed) < 2 {
		t.Fatalf("pending rollback must be retried, removed=%v", m.removed)
	}
	if fellBack != 0 {
		t.Fatal("no fallback within the bound")
	}

	now = now.Add(rollbackBound + time.Second)
	p.verifyIdentities()
	p.verifyIdentities()
	if fellBack != 1 {
		t.Fatalf("an unverifiable rollback must force exactly one scheduler fallback, got %d", fellBack)
	}
	if !bytes.Contains(logs.Bytes(), []byte(`"msg":"execution_plan_rollback_unverified"`)) {
		t.Fatalf("missing unverified rollback record: %s", logs.String())
	}

	// Once deletes work again the retry completes.
	m.ignoreRemove = false
	p.verifyIdentities()
	if _, ok := m.entries[300]; ok || len(p.pending) != 0 {
		t.Fatalf("rollback must complete once possible: entries=%v pending=%v", m.entries, p.pending)
	}
}

func TestShutdownRecordExcludesVerifiedRollbacks(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}}
	var logs bytes.Buffer
	p := kernelPriorityTasks{writer: m, lookup: m.lookup, logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	ok := planStrategy("decode")
	ok.PID = 301
	m.entries[300] = priorityTaskReadback{true, true, 1, 1}
	m.ignoreUpdate = true // 300's write is wrong and gets rolled back (verified)
	p.reconcile([]kernelStrategy{planStrategy("decode")})
	m.ignoreUpdate = false
	p.reconcile([]kernelStrategy{planStrategy("decode"), ok})
	logs.Reset()

	p.reportShutdown("scheduler_shutdown", "sched_ext detached", true, 1500*time.Millisecond)
	records := readPriorityLogs(t, &logs)
	if len(records) != 1 || !reflect.DeepEqual(records[0]["tids"], []any{float64(301)}) ||
		records[0]["rollback_ms"] != float64(1500) || records[0]["kernel_fallback"] != true {
		t.Fatalf("verified rollbacks must not be reported as active: %v", records)
	}
}
