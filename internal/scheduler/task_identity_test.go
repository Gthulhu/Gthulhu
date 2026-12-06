package scheduler

import (
	"bytes"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// fakeStartTimes simulates /proc start times; a missing TID does not exist.
type fakeStartTimes map[int]uint64

func (f fakeStartTimes) read(tid int) (uint64, error) {
	if st, ok := f[tid]; ok {
		return st, nil
	}
	return 0, fmt.Errorf("stat %d: %w", tid, fs.ErrNotExist)
}

func plainStrategy(pid int, startTime uint64) kernelStrategy {
	return kernelStrategy{PID: pid, Priority: 5, ExecutionTime: 1000000, StartTime: startTime}
}

func identityPriorities(m *testPriorityMap, procs fakeStartTimes, logs *bytes.Buffer) *kernelPriorityTasks {
	return &kernelPriorityTasks{writer: m, lookup: m.lookup, startTime: procs.read, logger: slog.New(slog.NewJSONHandler(logs, nil))}
}

func TestReconcileSkipsReusedTID(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}}
	var logs bytes.Buffer
	procs := fakeStartTimes{10: 500, 11: 600}
	p := identityPriorities(m, procs, &logs)

	// TID 11 now belongs to a task started at 600, not 599.
	p.reconcile([]kernelStrategy{plainStrategy(10, 500), plainStrategy(11, 599)})
	if !reflect.DeepEqual(m.updated, []uint32{10}) {
		t.Fatalf("only the matching identity may be applied, updated=%v", m.updated)
	}
	if !bytes.Contains(logs.Bytes(), []byte(`"reason":"tid_reused"`)) {
		t.Fatalf("missing tid_reused log: %s", logs.String())
	}
}

func TestReconcileRemovesEntryWhenIdentityChanges(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}}
	var logs bytes.Buffer
	procs := fakeStartTimes{10: 500}
	p := identityPriorities(m, procs, &logs)
	p.reconcile([]kernelStrategy{plainStrategy(10, 500)})

	// The task exits and TID 10 is reused before the Decision Maker notices:
	// the next snapshot still names the old identity.
	procs[10] = 777
	p.reconcile([]kernelStrategy{plainStrategy(10, 500)})
	if !reflect.DeepEqual(m.removed, []uint32{10}) {
		t.Fatalf("stale entry must be removed, removed=%v", m.removed)
	}
	if _, ok := m.entries[10]; ok {
		t.Fatal("map entry for reused TID still present")
	}
	if !bytes.Contains(logs.Bytes(), []byte(`"msg":"Removed priority task","pid":10,"reason":"tid_reused"`)) {
		t.Fatalf("removal must carry the identity reason: %s", logs.String())
	}

	// Once the Decision Maker reports the new task, it is applied normally.
	p.reconcile([]kernelStrategy{plainStrategy(10, 777)})
	if !reflect.DeepEqual(m.updated, []uint32{10, 10}) {
		t.Fatalf("new identity should be applied, updated=%v", m.updated)
	}
}

func TestVerifyIdentitiesBetweenSnapshots(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}}
	var logs bytes.Buffer
	procs := fakeStartTimes{10: 500, 11: 600, 12: 700}
	p := identityPriorities(m, procs, &logs)
	p.reconcile([]kernelStrategy{plainStrategy(10, 500), plainStrategy(11, 600), plainStrategy(12, 700)})

	procs[10] = 501 // reused
	delete(procs, 11)
	p.verifyIdentities()

	if !reflect.DeepEqual(m.removed, []uint32{10, 11}) {
		t.Fatalf("reused and exited TIDs must be removed, removed=%v", m.removed)
	}
	if _, ok := p.last[12]; !ok || len(p.last) != 1 {
		t.Fatalf("only the valid strategy may remain, last=%v", p.last)
	}
	for _, want := range []string{`"reason":"tid_reused"`, `"reason":"task_exited"`} {
		if !bytes.Contains(logs.Bytes(), []byte(want)) {
			t.Fatalf("missing %s in logs: %s", want, logs.String())
		}
	}

	// A later identical snapshot does not resurrect the removed entries.
	m.updated = nil
	p.reconcile([]kernelStrategy{plainStrategy(10, 500), plainStrategy(11, 600), plainStrategy(12, 700)})
	if len(m.updated) != 0 {
		t.Fatalf("stale identities re-applied: %v", m.updated)
	}
}

func TestIdentityCheckUsesNodePolicyStartTimeAndSkipsUnknown(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}}
	var logs bytes.Buffer
	node := threadStrategy() // TID 77, NodePolicy start time 240000, no top-level StartTime
	procs := fakeStartTimes{77: 240001, 5: 1}
	p := identityPriorities(m, procs, &logs)

	// Strategies from older Decision Makers carry no start time and are
	// not identity-checked.
	p.reconcile([]kernelStrategy{node, plainStrategy(5, 0)})
	if !reflect.DeepEqual(m.updated, []uint32{5}) {
		t.Fatalf("node policy with mismatched start time must be skipped, updated=%v", m.updated)
	}
}

func TestIdentityChecksDisabledWithoutReader(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}}
	var logs bytes.Buffer
	p := kernelPriorityTasks{writer: m, lookup: m.lookup, logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	p.reconcile([]kernelStrategy{plainStrategy(10, 500)})
	p.verifyIdentities()
	if !reflect.DeepEqual(m.updated, []uint32{10}) || len(m.removed) != 0 {
		t.Fatalf("update=%v remove=%v", m.updated, m.removed)
	}
}

func TestReadTaskStartTime(t *testing.T) {
	dir := t.TempDir()
	old := procRoot
	procRoot = dir
	defer func() { procRoot = old }()

	if err := os.MkdirAll(filepath.Join(dir, "42"), 0o755); err != nil {
		t.Fatal(err)
	}
	stat := "42 (we ird) (name)) S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 123456 20\n"
	if err := os.WriteFile(filepath.Join(dir, "42", "stat"), []byte(stat), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := readTaskStartTime(42)
	if err != nil || got != 123456 {
		t.Fatalf("got %d, %v", got, err)
	}
	if _, err := readTaskStartTime(43); !os.IsNotExist(err) {
		t.Fatalf("missing TID must report not-exist, got %v", err)
	}
	if _, err := parseStatStartTime([]byte("1 (x) S 1 2")); err == nil {
		t.Fatal("short stat must fail")
	}
}

func TestFailedRemovalIsRetriedUntilVerified(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}}
	var logs bytes.Buffer
	procs := fakeStartTimes{10: 500}
	p := identityPriorities(m, procs, &logs)
	p.reconcile([]kernelStrategy{plainStrategy(10, 500)})

	// TID reused, but the delete silently fails.
	procs[10] = 501
	m.ignoreRemove = true
	p.verifyIdentities()
	if _, ok := m.entries[10]; !ok {
		t.Fatal("test setup: entry should survive the failed delete")
	}
	if _, ok := p.pending[10]; !ok {
		t.Fatal("an unverified removal must be kept as pending")
	}
	if !bytes.Contains(logs.Bytes(), []byte(`"msg":"RemovePriorityTask not verified"`)) {
		t.Fatalf("unverified removal must be reported: %s", logs.String())
	}

	// A later snapshot (still naming the old identity) must not drop the
	// retry, and once deletes work again the entry goes away.
	p.reconcile([]kernelStrategy{plainStrategy(10, 500)})
	m.ignoreRemove = false
	p.verifyIdentities()
	if _, ok := m.entries[10]; ok {
		t.Fatal("pending removal was not retried")
	}
	if len(p.pending) != 0 {
		t.Fatalf("verified removal must leave pending empty: %v", p.pending)
	}
}

func TestPendingRemovalYieldsToNewStrategy(t *testing.T) {
	m := &testPriorityMap{entries: map[uint32]priorityTaskReadback{}}
	var logs bytes.Buffer
	procs := fakeStartTimes{10: 500}
	p := identityPriorities(m, procs, &logs)
	p.reconcile([]kernelStrategy{plainStrategy(10, 500)})
	m.ignoreRemove = true
	p.reconcile(nil)
	m.ignoreRemove = false

	// The Decision Maker now wants TID 10 again (same task).
	p.reconcile([]kernelStrategy{plainStrategy(10, 500)})
	p.verifyIdentities()
	if got := m.entries[10]; !got.slicePresent || got.level != 5 {
		t.Fatalf("the re-desired entry must stay applied, got %+v", got)
	}
	if len(p.pending) != 0 {
		t.Fatalf("pending removal must be dropped once the key is desired again: %v", p.pending)
	}
}
