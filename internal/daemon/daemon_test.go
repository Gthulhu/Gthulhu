package daemon

import (
	"encoding/json"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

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

func TestRestartBackoff(t *testing.T) {
	var delay time.Duration
	for _, seconds := range []time.Duration{2, 4, 8, 16, 32, 60, 60} {
		delay = nextRestartDelay(2*time.Second, delay, time.Second)
		if delay != seconds*time.Second {
			t.Fatalf("got %v, want %vs", delay, seconds)
		}
	}
	if got := nextRestartDelay(2*time.Second, delay, time.Minute); got != 2*time.Second {
		t.Fatalf("after sustained uptime got %v", got)
	}
	if got := nextRestartDelay(2*time.Minute, 2*time.Minute, time.Second); got != 2*time.Minute {
		t.Fatalf("shortened explicit initial delay to %v", got)
	}
	updates := make(chan struct{}, 1)
	updates <- struct{}{}
	if got, stop := waitForRestart(delay, nil, updates); got != 0 || stop {
		t.Fatalf("config update: delay=%v stop=%v", got, stop)
	}
	signals := make(chan os.Signal, 1)
	signals <- os.Interrupt
	if _, stop := waitForRestart(delay, signals, nil); !stop {
		t.Fatal("shutdown should interrupt backoff")
	}
}

func TestRestartErrorLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state := &controlState{}
		state.set("v1", true)
		handler := newTestHandler(state, nil, nil).routes()
		check := func(want string, count int64) {
			t.Helper()
			for _, path := range []string{"/api/v1/status", "/api/v1/runtime-config"} {
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
				var result struct{ Data runtimeConfigStatus }
				if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if !result.Data.Applied || result.Data.LastError != want || result.Data.RestartCount != count {
					t.Fatalf("%s: %s, want error %q and count %d", path, w.Body, want, count)
				}
			}
		}

		state.recordRestart(restartMessage(errors.New("exit status 1"), time.Minute))
		time.Sleep(time.Minute) // Backoff does not count as healthy uptime.
		const first = "scheduler child exited unexpectedly (exit status 1), retry in 1m0s"
		check(first, 1)
		state.childStarted()
		state.set("v2", true) // A new version with unchanged settings.
		time.Sleep(59 * time.Second)
		check(first, 1)

		state.recordRestart(restartMessage(nil, time.Minute))
		state.childStarted()
		time.Sleep(59 * time.Second)
		check("scheduler child exited unexpectedly (exit status 0), retry in 1m0s", 2)
		time.Sleep(time.Second)
		check("", 2)

		state.recordRestart("retrying")
		state.childStarted()
		state.recordError("invalid config")
		time.Sleep(time.Minute)
		check("invalid config", 3)
	})
}

func TestForcedFallbackLifetime(t *testing.T) {
	if os.Getenv("TEST_FALLBACK_CHILD") == "1" {
		if err := schedext.ReportForcedFallback(schedext.FallbackPipe()); err != nil {
			t.Fatal(err)
		}
		var b [1]byte
		_, _ = os.Stdin.Read(b[:])
		return
	}
	state := &controlState{}
	state.set("v1", true)
	cmd := exec.Command(os.Args[0], "-test.run=^TestForcedFallbackLifetime$")
	cmd.Env = append(os.Environ(), "TEST_FALLBACK_CHILD=1")
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	done, err := startScheduler(cmd, state)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if f := state.snapshot().ForcedEEVDFFallback; f != nil && *f {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no fallback report from child")
		}
		time.Sleep(time.Millisecond)
	}
	state.set("v2", true) // A new version with unchanged settings keeps this child.
	handler := newTestHandler(state, nil, nil).routes()
	for _, path := range []string{"/api/v1/status", "/api/v1/runtime-config"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		var result struct{ Data runtimeConfigStatus }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		f := result.Data.ForcedEEVDFFallback
		if f == nil || !*f || !result.Data.Applied {
			t.Fatalf("%s: %s", path, w.Body)
		}
	}
	input.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if state.snapshot().ForcedEEVDFFallback != nil {
		t.Fatal("fallback outlived the reporting child")
	}
}
