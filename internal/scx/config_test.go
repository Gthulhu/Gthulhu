package scx

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Gthulhu/Gthulhu/internal/config"
)

func TestDefaultLayerSpecsJSON(t *testing.T) {
	specs := DefaultLayerSpecs(10_000_000) // 10ms
	if len(specs) != 3 {
		t.Fatalf("len(specs) = %d, want 3", len(specs))
	}
	if specs[0].Name != "latency" || !specs[0].Kind.Open.Preempt || *specs[0].Matches[0][0].HintEquals != HintLatency {
		t.Fatalf("unexpected latency layer: %+v", specs[0])
	}
	if specs[1].Name != "baseline" || specs[1].Kind.Open.Preempt || *specs[1].Matches[0][0].HintEquals != HintBaseline {
		t.Fatalf("unexpected baseline layer: %+v", specs[1])
	}
	if specs[2].Name != "default" || len(specs[2].Matches) != 1 || len(specs[2].Matches[0]) != 0 {
		t.Fatalf("terminal default layer must have empty match [[]], got %+v", specs[2].Matches)
	}
	for _, spec := range specs {
		if spec.Kind.Open.SliceUs != 10_000 {
			t.Fatalf("layer %s slice_us = %d, want 10000", spec.Name, spec.Kind.Open.SliceUs)
		}
	}

	raw, err := json.Marshal(specs)
	if err != nil {
		t.Fatalf("marshal specs: %v", err)
	}
	if !strings.Contains(string(raw), `"HintEquals":1`) || !strings.Contains(string(raw), `"HintEquals":2`) || !strings.Contains(string(raw), `"matches":[[]]`) {
		t.Fatalf("unexpected serialized json: %s", string(raw))
	}
}

func TestWriteDefaultLayerConfig(t *testing.T) {
	path, err := WriteDefaultLayerConfig(t.TempDir(), 0)
	if err != nil {
		t.Fatalf("WriteDefaultLayerConfig: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("perm = %04o, want 0600", info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var parsed []LayerSpec
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(parsed) != 3 || parsed[0].Kind.Open.SliceUs != 20_000 {
		t.Fatalf("unexpected parsed specs: %+v", parsed)
	}
}

func TestBuildArgs(t *testing.T) {
	args, err := BuildArgs(SchedulerLayered, config.SCXConfig{ExtraArgs: []string{"--interval", "2"}}, "/tmp/layers.json", "/sys/fs/bpf/gthulhu/scx_layered/task_hint_map")
	if err != nil {
		t.Fatalf("BuildArgs layered: %v", err)
	}
	want := []string{"--task-hint-map", "/sys/fs/bpf/gthulhu/scx_layered/task_hint_map", "--interval", "2", "f:/tmp/layers.json"}
	if strings.Join(args, "|") != strings.Join(want, "|") {
		t.Fatalf("args = %v, want %v", args, want)
	}

	if _, err := BuildArgs(SchedulerLayered, config.SCXConfig{ExtraArgs: []string{"--task-hint-map=/tmp/bad"}}, "/tmp/layers.json", "/sys/fs/bpf/x"); err == nil {
		t.Fatalf("expected error when extra_args overrides --task-hint-map")
	}
	if _, err := BuildArgs(SchedulerLayered, config.SCXConfig{ExtraArgs: []string{"f:/tmp/custom.json"}}, "/tmp/layers.json", "/sys/fs/bpf/x"); err == nil {
		t.Fatalf("expected error when extra_args injects custom layer spec")
	}
	for _, bad := range []string{"--run-example", "--example", "-e", "-eexample.json", "-veexample.json", "-neexample.json", "-teexample.json", "-vteexample.json", "--print-and-exit", "--monitor", "--", ` [{"name":"x"}]`, " f:/tmp/other.json"} {
		if _, err := BuildArgs(SchedulerLayered, config.SCXConfig{ExtraArgs: []string{bad}}, "/tmp/layers.json", "/sys/fs/bpf/x"); err == nil {
			t.Fatalf("expected error for conflicting scx_layered extra_arg %q", bad)
		}
	}
	if _, err := BuildArgs(SchedulerLayered, config.SCXConfig{}, "", "/sys/fs/bpf/x"); err == nil {
		t.Fatalf("expected error when layerConfigPath is empty")
	}

	lavdArgs, err := BuildArgs(SchedulerLAVD, config.SCXConfig{ExtraArgs: []string{"--performance", "--slice-max-us", "5000"}}, "", "")
	if err != nil {
		t.Fatalf("BuildArgs lavd: %v", err)
	}
	if strings.Join(lavdArgs, " ") != "--performance --slice-max-us 5000" {
		t.Fatalf("lavdArgs = %v", lavdArgs)
	}
}

func TestMapPriorityDegradation(t *testing.T) {
	if m := MapPriority(0, 0, 20_000); m.Active {
		t.Fatalf("priority 0 should be inactive: %+v", m)
	}
	m := MapPriority(3, 5_000_000, 20_000)
	if !m.Active || m.Hint != HintLatency || !m.Preempt || m.Layer != "latency" || !m.Degraded || m.AppliedSliceUs != 20_000 {
		t.Fatalf("unexpected priority 3 mapping: %+v", m)
	}
	if !strings.Contains(m.DegradeReason, "per_tid_slice_replaced_by_layer_slice") {
		t.Fatalf("expected slice degradation reason, got %q", m.DegradeReason)
	}

	m9 := MapPriority(9, 20_000_000, 20_000)
	if !m9.Active || m9.Hint != HintLatency || !m9.Preempt || m9.Layer != "latency" {
		t.Fatalf("priority 9 must map to preemptive latency layer: %+v", m9)
	}

	m10 := MapPriority(10, 20_000_000, 20_000)
	if !m10.Active || m10.Hint != HintBaseline || m10.Preempt || m10.Layer != "baseline" {
		t.Fatalf("priority 10 must map to non-preemptive baseline layer: %+v", m10)
	}

	m15 := MapPriority(15, 20_000_000, 20_000)
	if !m15.Active || m15.Hint != HintBaseline || m15.Preempt || m15.Layer != "baseline" {
		t.Fatalf("unexpected priority 15 mapping: %+v", m15)
	}
	if !strings.Contains(m15.DegradeReason, "non_preemptive_band_degraded_to_baseline") {
		t.Fatalf("unexpected priority 15 degrade reason: %q", m15.DegradeReason)
	}

	m25 := MapPriority(25, 0, 20_000)
	if !m25.Active || m25.Hint != HintBaseline || !strings.Contains(m25.DegradeReason, "priority_clamped_to_baseline") {
		t.Fatalf("unexpected priority 25 mapping: %+v", m25)
	}
}

func TestResolveBinary(t *testing.T) {
	dir := t.TempDir()
	execPath := filepath.Join(dir, SchedulerLayered)
	if err := os.WriteFile(execPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write exec: %v", err)
	}
	nonExec := filepath.Join(dir, SchedulerLAVD)
	if err := os.WriteFile(nonExec, []byte("nope"), 0o644); err != nil {
		t.Fatalf("write non-exec: %v", err)
	}

	got, err := ResolveBinary(dir, SchedulerLayered)
	if err != nil || got != execPath {
		t.Fatalf("ResolveBinary valid = (%q, %v), want (%q, nil)", got, err, execPath)
	}
	t.Chdir(dir)
	dotGot, err := ResolveBinary(".", SchedulerLayered)
	if err != nil || !filepath.IsAbs(dotGot) {
		t.Fatalf("ResolveBinary(\".\") = (%q, %v), want absolute path", dotGot, err)
	}
	if _, err := ResolveBinary(dir, SchedulerLAVD); err == nil {
		t.Fatalf("expected error for non-executable binary")
	}
	if _, err := ResolveBinary(dir, "../scx_layered"); err == nil {
		t.Fatalf("expected error for path traversal")
	}
	if _, err := ResolveBinary(dir, "scx_unknown"); err == nil {
		t.Fatalf("expected error for disallowed scheduler")
	}
}
