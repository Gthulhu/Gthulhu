package scheduler

import (
	"bytes"
	"errors"
	"log/slog"
	"math"
	"reflect"
	"testing"
	"time"
)

func mapKeys(m *testPriorityMap) func() (map[uint32]struct{}, error) {
	return func() (map[uint32]struct{}, error) {
		keys := make(map[uint32]struct{}, len(m.entries))
		for k := range m.entries {
			keys[k] = struct{}{}
		}
		return keys, nil
	}
}

func auditSetup(t *testing.T) (*testPriorityMap, *kernelPriorityTasks, *bytes.Buffer) {
	t.Helper()
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}}
	var logs bytes.Buffer
	p := &kernelPriorityTasks{writer: m, lookup: m.lookup, logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	p.reconcile([]kernelStrategy{
		{PID: 10, Priority: 5, ExecutionTime: 1000},
		{PID: 11, Priority: 6, ExecutionTime: 2000},
		{PID: 12, Priority: 7, ExecutionTime: 3000},
	})
	logs.Reset()
	return m, p, &logs
}

func TestAuditMapClean(t *testing.T) {
	m, p, logs := auditSetup(t)
	result, err := p.auditMap(mapKeys(m), false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Scanned != 3 || len(result.Extra)+len(result.Missing)+len(result.Mismatched) != 0 {
		t.Fatalf("unexpected result %+v", result)
	}
	if !bytes.Contains(logs.Bytes(), []byte(`"level":"INFO","msg":"priority_map_audit_summary"`)) {
		t.Fatalf("clean audit should log an INFO summary: %s", logs.String())
	}
}

func TestAuditMapFindsExtraMissingAndMismatched(t *testing.T) {
	m, p, logs := auditSetup(t)
	m.entries[99] = priorityTaskReadback{true, true, 5000, 3} // leaked entry
	m.entries[98] = priorityTaskReadback{false, true, 0, 1}   // half-leaked (level map only)
	delete(m.entries, 11)                                     // lost entry
	m.entries[12] = priorityTaskReadback{true, true, 3000, 1} // wrong priority
	m.removed = nil

	result, err := p.auditMap(mapKeys(m), false)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(result.Extra, []uint32{98, 99}) || !reflect.DeepEqual(result.Missing, []uint32{11}) ||
		!reflect.DeepEqual(result.Mismatched, []uint32{12}) {
		t.Fatalf("unexpected result %+v", result)
	}
	if len(m.removed) != 0 || len(result.Removed) != 0 {
		t.Fatalf("report-only audit must not remove: %v", m.removed)
	}
	for _, want := range []string{`"result":"extra_key"`, `"result":"missing_key"`, `"result":"value_mismatch"`,
		`"level":"WARN","msg":"priority_map_audit_summary"`} {
		if !bytes.Contains(logs.Bytes(), []byte(want)) {
			t.Fatalf("missing %s: %s", want, logs.String())
		}
	}
}

func TestAuditMapRemovesExtraWhenEnabled(t *testing.T) {
	m, p, logs := auditSetup(t)
	m.entries[99] = priorityTaskReadback{true, true, 5000, 3}
	m.removed = nil

	result, err := p.auditMap(mapKeys(m), true)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(m.removed, []uint32{99}) || !reflect.DeepEqual(result.Removed, []uint32{99}) {
		t.Fatalf("extra key must be removed: removed=%v result=%+v", m.removed, result)
	}
	if _, ok := m.entries[10]; !ok {
		t.Fatal("desired entries must be kept")
	}
	if !bytes.Contains(logs.Bytes(), []byte(`"removal":"verified","reason":"unexplained_entry"`)) {
		t.Fatalf("removal must be logged with its reason: %s", logs.String())
	}

	// A removal that does not take effect is reported, not counted.
	m.entries[97] = priorityTaskReadback{true, true, 1, 1}
	m.ignoreRemove = true
	result, _ = p.auditMap(mapKeys(m), true)
	if len(result.Removed) != 0 || !bytes.Contains(logs.Bytes(), []byte(`"removal":"readback_mismatch"`)) {
		t.Fatalf("failed removal must be reported: %+v %s", result, logs.String())
	}
}

func TestAuditMapListFailure(t *testing.T) {
	_, p, logs := auditSetup(t)
	_, err := p.auditMap(func() (map[uint32]struct{}, error) { return nil, errors.New("boom") }, true)
	if err == nil || !bytes.Contains(logs.Bytes(), []byte(`"result":"list_failed"`)) {
		t.Fatalf("list failure must be reported: %v %s", err, logs.String())
	}
}

func TestMapAuditorRateLimit(t *testing.T) {
	m, p, _ := auditSetup(t)
	calls := 0
	now := time.Unix(1000, 0)
	a := &mapAuditor{
		interval: 30 * time.Second,
		listKeys: func() (map[uint32]struct{}, error) { calls++; return mapKeys(m)() },
		now:      func() time.Time { return now },
	}
	a.maybeRun(p)
	now = now.Add(10 * time.Second)
	a.maybeRun(p)
	now = now.Add(25 * time.Second)
	a.maybeRun(p)
	if calls != 2 {
		t.Fatalf("want 2 audits, got %d", calls)
	}

	var nilAuditor *mapAuditor
	nilAuditor.maybeRun(p) // disabled (plugin path) must be a no-op
	(&mapAuditor{interval: 0, listKeys: a.listKeys, now: a.now}).maybeRun(p)
	if calls != 2 {
		t.Fatalf("disabled auditor ran: %d", calls)
	}
}

func TestStartupReconcileRemovesUnexplainedEntriesOnce(t *testing.T) {
	// Entries left from before a restart: 10 and 11 are still desired, 50
	// and 51 are not.
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{
		10: {true, true, 1000, 5},
		11: {true, true, 1, 1}, // stale values for a still-desired task
		50: {true, true, 9, 9},
		51: {false, true, 0, 2},
	}}
	var logs bytes.Buffer
	p := &kernelPriorityTasks{writer: m, lookup: m.lookup, logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	a := &mapAuditor{interval: 0, listKeys: mapKeys(m), now: time.Now}

	// The first snapshot after the restart.
	p.reconcile([]kernelStrategy{{PID: 10, Priority: 5, ExecutionTime: 1000}, {PID: 11, Priority: 6, ExecutionTime: 2000}})
	a.startupReconcile(p)

	if _, ok := m.entries[50]; ok {
		t.Fatal("unexplained entry 50 survived the startup reconcile")
	}
	if _, ok := m.entries[51]; ok {
		t.Fatal("unexplained entry 51 survived the startup reconcile")
	}
	if got := m.entries[11]; got.slice != 2000 || got.level != 6 {
		t.Fatalf("desired entry must hold the current values, got %+v", got)
	}
	if !bytes.Contains(logs.Bytes(), []byte(`"msg":"priority_map_startup_reconcile","scanned":4,"kept":2,"removed":2`)) {
		t.Fatalf("missing startup summary: %s", logs.String())
	}

	// Only once: later unexplained entries are left to the periodic audit.
	m.entries[60] = priorityTaskReadback{true, true, 1, 1}
	a.startupReconcile(p)
	if _, ok := m.entries[60]; !ok {
		t.Fatal("startup reconcile must run only once")
	}
}

func TestStartupReconcileRetriesAfterListFailure(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{50: {true, true, 9, 9}}}
	var logs bytes.Buffer
	p := &kernelPriorityTasks{writer: m, lookup: m.lookup, logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	p.reconcile(nil) // first authoritative snapshot
	fail := true
	a := &mapAuditor{listKeys: func() (map[uint32]struct{}, error) {
		if fail {
			return nil, errors.New("map not ready")
		}
		return mapKeys(m)()
	}, now: time.Now}
	a.startupReconcile(p)
	fail = false
	a.startupReconcile(p)
	if _, ok := m.entries[50]; ok {
		t.Fatal("startup reconcile must be retried after a failure")
	}
}

func TestNilAuditorStartupReconcile(t *testing.T) {
	var a *mapAuditor
	a.startupReconcile(&kernelPriorityTasks{})
}

func TestAuditWaitsForFirstSnapshot(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{10: {true, true, 1, 1}}}
	var logs bytes.Buffer
	p := &kernelPriorityTasks{writer: m, lookup: m.lookup, logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	a := &mapAuditor{interval: time.Second, removeExtra: true, listKeys: mapKeys(m), now: time.Now}

	a.maybeRun(p)
	if _, ok := m.entries[10]; !ok || logs.Len() != 0 {
		t.Fatalf("no audit before the first snapshot: %s", logs.String())
	}
	p.reconcile(nil) // an explicitly empty snapshot is authoritative
	a.maybeRun(p)
	if _, ok := m.entries[10]; ok {
		t.Fatal("after an empty snapshot the entry is unexplained and removed")
	}
}

func TestAuditReportsOutOfRangePriorityAsMismatch(t *testing.T) {
	m, p, _ := auditSetup(t)
	// The desired priority cannot be stored; the old value 5 remains.
	p.last[10] = kernelStrategy{PID: 10, Priority: math.MaxUint32 + 6, ExecutionTime: 1000}
	result, err := p.auditMap(mapKeys(m), false)
	if err != nil || !reflect.DeepEqual(result.Mismatched, []uint32{10}) {
		t.Fatalf("out-of-range priority must be a mismatch: %+v %v", result, err)
	}
}

func TestStartupReconcileRetriesUntilEverythingIsRemoved(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{50: {true, true, 9, 9}}}
	var logs bytes.Buffer
	p := &kernelPriorityTasks{writer: m, lookup: m.lookup, logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	a := &mapAuditor{listKeys: mapKeys(m), now: time.Now}

	a.startupReconcile(p) // no snapshot yet: nothing happens
	if _, ok := m.entries[50]; !ok {
		t.Fatal("startup reconcile must wait for the first snapshot")
	}
	p.reconcile(nil)
	m.ignoreRemove = true
	a.startupReconcile(p)
	if a.startupDone {
		t.Fatal("a failed cleanup must not complete the startup reconcile")
	}
	m.ignoreRemove = false
	a.startupReconcile(p)
	if _, ok := m.entries[50]; ok || !a.startupDone {
		t.Fatalf("the cleanup must be retried until verified (done=%v)", a.startupDone)
	}
}
