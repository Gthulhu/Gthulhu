package scx

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadTaskState(t *testing.T) {
	root := t.TempDir()
	tidDir := filepath.Join(root, "42")
	if err := os.MkdirAll(tidDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// comm contains spaces and nested parens; field 3 is S, field 22 is 98765.
	statLine := "42 (my (worker) 1) S 1 42 42 0 -1 4194304 10 0 0 0 0 0 0 0 20 0 1 0 98765 100 10\n"
	if err := os.WriteFile(filepath.Join(tidDir, "stat"), []byte(statLine), 0o644); err != nil {
		t.Fatalf("write stat: %v", err)
	}

	ts, err := ReadTaskState(root, 42)
	if err != nil {
		t.Fatalf("ReadTaskState: %v", err)
	}
	if ts.State != 'S' || IsRunnable(ts.State) {
		t.Fatalf("State = %q, want S", ts.State)
	}
	if ts.StartTime != 98765 {
		t.Fatalf("StartTime = %d, want 98765", ts.StartTime)
	}
}
