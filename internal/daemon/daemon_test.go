package daemon

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/Gthulhu/Gthulhu/internal/config"
	"github.com/Gthulhu/Gthulhu/internal/schedext"
)

func TestValidateScheduler(t *testing.T) {
	tests := []struct {
		name    string
		mode    string
		nameArg string
		wantErr bool
	}{
		{name: "default mode empty is allowed", mode: "", nameArg: "", wantErr: false},
		{name: "none mode", mode: "none", nameArg: "", wantErr: false},
		{name: "gthulhu mode", mode: "gthulhu", nameArg: "", wantErr: false},
		{name: "simple mode", mode: "simple", nameArg: "", wantErr: false},
		{name: "scx missing name", mode: "scx", nameArg: "", wantErr: true},
		{name: "scx invalid path", mode: "scx", nameArg: "../scx_bpfland", wantErr: true},
		{name: "scx disallowed name", mode: "scx", nameArg: "scx_unknown", wantErr: true},
		{name: "scx allowed name", mode: "scx", nameArg: "scx_bpfland", wantErr: false},
		{name: "unsupported mode", mode: "foo", nameArg: "", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateScheduler(tt.mode, tt.nameArg)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateScheduler(%q,%q) err=%v, wantErr=%v", tt.mode, tt.nameArg, err, tt.wantErr)
			}
		})
	}
}

func TestSchedulerCommandFromConfig_NoneModeMonitorEnabled(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "cfg.yaml")
	cfg := config.DefaultConfig()
	cfg.Scheduler.Mode = "none"
	cfg.Monitor.Enabled = true
	if err := writeConfigFile(cfgPath, cfg); err != nil {
		t.Fatalf("writeConfigFile failed: %v", err)
	}

	bin, args, enabled, err := schedulerCommandFromConfig(cfgPath, "/tmp/gthulhu")
	if err != nil {
		t.Fatalf("schedulerCommandFromConfig error: %v", err)
	}
	if !enabled {
		t.Fatalf("enabled=false, want true")
	}
	if bin != "/tmp/gthulhu" {
		t.Fatalf("bin=%q, want /tmp/gthulhu", bin)
	}
	if len(args) != 3 || args[0] != modeScheduler || args[1] != "-config" || args[2] != cfgPath {
		t.Fatalf("unexpected args: %v", args)
	}
}

func TestSchedulerCommandFromConfig_SchedExtUnsupportedFallsBackToMonitorOnly(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "cfg.yaml")
	cfg := config.DefaultConfig()
	cfg.Scheduler.Mode = "gthulhu"
	cfg.Monitor.Enabled = true
	if err := writeConfigFile(cfgPath, cfg); err != nil {
		t.Fatalf("writeConfigFile failed: %v", err)
	}

	orig := schedExtSupportChecker
	t.Cleanup(func() { schedExtSupportChecker = orig })
	schedExtSupportChecker = func() error { return schedext.ErrUnsupported }

	bin, args, enabled, err := schedulerCommandFromConfig(cfgPath, "/tmp/gthulhu")
	if err != nil {
		t.Fatalf("schedulerCommandFromConfig error: %v", err)
	}
	if !enabled {
		t.Fatalf("enabled=false, want true")
	}
	if bin != "/tmp/gthulhu" {
		t.Fatalf("bin=%q, want /tmp/gthulhu", bin)
	}
	if len(args) != 3 || args[0] != modeScheduler || args[1] != "-config" || args[2] != cfgPath {
		t.Fatalf("unexpected args: %v", args)
	}
}

func TestSchedulerCommandFromConfig_SchedExtUnsupportedWithoutMonitorReturnsError(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "cfg.yaml")
	cfg := config.DefaultConfig()
	cfg.Scheduler.Mode = "gthulhu"
	cfg.Monitor.Enabled = false
	if err := writeConfigFile(cfgPath, cfg); err != nil {
		t.Fatalf("writeConfigFile failed: %v", err)
	}

	orig := schedExtSupportChecker
	t.Cleanup(func() { schedExtSupportChecker = orig })
	schedExtSupportChecker = func() error { return schedext.ErrUnsupported }

	_, _, _, err := schedulerCommandFromConfig(cfgPath, "/tmp/gthulhu")
	if !errors.Is(err, schedext.ErrUnsupported) {
		t.Fatalf("error=%v, want ErrUnsupported", err)
	}
}

func TestSchedulerCommandFromConfig_SCXRunsThroughGthulhuScheduler(t *testing.T) {
	tmp := t.TempDir()
	gthulhuBin := filepath.Join(tmp, "gthulhu")
	scxBin := filepath.Join(tmp, "scx_layered")
	if err := os.WriteFile(scxBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write scx binary: %v", err)
	}

	cfgPath := filepath.Join(tmp, "cfg.yaml")
	cfg := config.DefaultConfig()
	cfg.Scheduler.Mode = "scx"
	cfg.Scheduler.SchedulerName = "scx_layered"
	if err := writeConfigFile(cfgPath, cfg); err != nil {
		t.Fatalf("writeConfigFile failed: %v", err)
	}

	orig := schedExtSupportChecker
	t.Cleanup(func() { schedExtSupportChecker = orig })
	schedExtSupportChecker = func() error { return nil }

	bin, args, enabled, err := schedulerCommandFromConfig(cfgPath, gthulhuBin)
	if err != nil {
		t.Fatalf("schedulerCommandFromConfig error: %v", err)
	}
	if !enabled {
		t.Fatalf("enabled=false, want true")
	}
	if bin != gthulhuBin {
		t.Fatalf("bin=%q, want %q", bin, gthulhuBin)
	}
	if len(args) != 3 || args[0] != modeScheduler || args[1] != "-config" || args[2] != cfgPath {
		t.Fatalf("unexpected args: %v", args)
	}
}

func TestSchedulerCommandFromConfig_SCXMissingBinaryReturnsError(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "cfg.yaml")
	cfg := config.DefaultConfig()
	cfg.Scheduler.Mode = "scx"
	cfg.Scheduler.SchedulerName = "scx_lavd"
	if err := writeConfigFile(cfgPath, cfg); err != nil {
		t.Fatalf("writeConfigFile failed: %v", err)
	}

	orig := schedExtSupportChecker
	t.Cleanup(func() { schedExtSupportChecker = orig })
	schedExtSupportChecker = func() error { return nil }

	if _, _, _, err := schedulerCommandFromConfig(cfgPath, filepath.Join(tmp, "gthulhu")); err == nil {
		t.Fatalf("expected error for missing scx_lavd binary")
	}
}

// The control API has no authentication, so its default address must not be reachable from other hosts.
func TestDefaultControlAddrIsLoopback(t *testing.T) {
	host, _, err := net.SplitHostPort(defaultControlAddr)
	if err != nil {
		t.Fatal(err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		t.Fatalf("defaultControlAddr = %q, want a loopback IP", defaultControlAddr)
	}
}
