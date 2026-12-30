package daemon

import (
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Gthulhu/Gthulhu/internal/config"
	"github.com/Gthulhu/Gthulhu/internal/schedext"
	"github.com/Gthulhu/Gthulhu/internal/scx"
	"gopkg.in/yaml.v3"
)

const modeScheduler = "scheduler"
const restartResetInterval = time.Minute

var schedExtSupportChecker = schedext.CheckSupport

// defaultControlAddr is loopback only because the control API has no authentication. Its one caller, the
// Decision Maker sidecar, shares the pod's network namespace.
const defaultControlAddr = "127.0.0.1:18080"

func Run(args []string) error {
	runtimeStore := RuntimeConfigStore(fileRuntimeConfigStore{})
	commandResolver := SchedulerCommandResolver(defaultSchedulerCommandResolver{})

	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	fs.SetOutput(os.Stdout)
	fs.Usage = func() {
		fmt.Fprintf(os.Stdout, "Usage: %s daemon [flags]\n", os.Args[0])
		fmt.Fprintf(os.Stdout, "Runs gthulhud supervisor mode; starts and restarts scheduler child process.\n\n")
		fs.PrintDefaults()
	}
	configFile := fs.String("config", "", "Path to YAML configuration file")
	restartDelay := fs.Duration("restart-delay", 2*time.Second, "Initial delay after an unexpected scheduler exit (doubles up to 1m or the initial delay, whichever is larger)")
	schedulerBin := fs.String("scheduler-bin", "", "Path to scheduler binary (default: current executable)")
	runtimeConfigPath := fs.String("runtime-config-path", "/tmp/gthulhu/runtime-config.yaml", "Path to daemon-managed runtime YAML config file")
	controlAddr := fs.String("control-addr", defaultControlAddr, "Daemon control API bind address. The API has no authentication, so keep it on loopback")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if *restartDelay <= 0 {
		return fmt.Errorf("restart-delay must be positive")
	}
	binPath := *schedulerBin
	if binPath == "" {
		exePath, err := os.Executable()
		if err != nil {
			return fmt.Errorf("resolve executable path: %w", err)
		}
		binPath = exePath
	}

	if err := runtimeStore.InitializeRuntimeConfig(*configFile, *runtimeConfigPath); err != nil {
		return err
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	restartReqCh := make(chan struct{}, 1)
	state := &controlState{runtimeConfigPath: *runtimeConfigPath}
	state.set("bootstrap", false)
	if err := startControlServer(*controlAddr, *runtimeConfigPath, binPath, state, runtimeStore, restartReqCh); err != nil {
		return err
	}

	gracefulStopTimeout := 5 * time.Second
	var delay time.Duration

	for {
		if delay == 0 {
			state.clearRestartError()
		}
		childBinPath, childArgs, enabled, err := commandResolver.Resolve(*runtimeConfigPath, binPath)
		if err != nil {
			if errors.Is(err, schedext.ErrUnsupported) {
				state.recordError(err.Error())
				slog.Error("sched_ext is unavailable; not starting scheduler child", "error", err)
				select {
				case sig := <-sigCh:
					slog.Info("daemon received signal while scheduler unsupported", "signal", sig)
					return nil
				case <-restartReqCh:
					delay = 0
					continue
				}
			}
			return err
		}
		if !enabled {
			slog.Info("scheduler disabled by runtime config, waiting for config update", "configPath", *runtimeConfigPath)
			select {
			case sig := <-sigCh:
				slog.Info("daemon received signal while scheduler disabled", "signal", sig)
				return nil
			case <-restartReqCh:
				delay = 0
				continue
			}
		}

		cmd := exec.Command(childBinPath, childArgs...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		cmd.Stdin = os.Stdin

		slog.Info("starting scheduler child process", "binary", childBinPath, "args", childArgs)
		done, err := startScheduler(cmd, state)
		if err != nil {
			return fmt.Errorf("start scheduler child process: %w", err)
		}
		started := time.Now()

		select {
		case sig := <-sigCh:
			slog.Info("daemon received signal, forwarding to scheduler child", "signal", sig)
			err := stopChildProcess(cmd, done, sig, gracefulStopTimeout)
			if err != nil {
				slog.Warn("scheduler child exited after signal", "error", err)
			}
			return nil
		case <-restartReqCh:
			delay = 0
			slog.Info("runtime config updated, restarting scheduler child")
			err := stopChildProcess(cmd, done, syscall.SIGTERM, gracefulStopTimeout)
			if err != nil {
				slog.Warn("scheduler child stop during restart", "error", err)
			}
			time.Sleep(200 * time.Millisecond)
			continue
		case err := <-done:
			if isUnsupportedSchedExtExit(err) {
				errMsg := fmt.Sprintf("scheduler child exited because sched_ext is unsupported by this kernel: %v", err)
				state.recordRestart(errMsg)
				slog.Error("scheduler child reported unsupported sched_ext; not restarting", "error", err)
				select {
				case sig := <-sigCh:
					slog.Info("daemon received signal while scheduler unsupported", "signal", sig)
					return nil
				case <-restartReqCh:
					delay = 0
					continue
				}
			}
			delay = nextRestartDelay(*restartDelay, delay, time.Since(started))
			state.recordRestart(restartMessage(err, delay))
			slog.Warn("scheduler child exited unexpectedly, restarting", "error", err, "delay", delay)
			var shutdown bool
			delay, shutdown = waitForRestart(delay, sigCh, restartReqCh)
			if shutdown {
				return nil
			}
		}
	}
}

func restartMessage(err error, delay time.Duration) string {
	reason := "exit status 0"
	if err != nil {
		reason = err.Error()
	}
	return fmt.Sprintf("scheduler child exited unexpectedly (%s), retry in %s", reason, delay)
}

func nextRestartDelay(base, previous, uptime time.Duration) time.Duration {
	if previous == 0 || uptime >= restartResetInterval {
		return base
	}
	limit := max(base, time.Minute)
	if previous >= limit/2 {
		return limit
	}
	return previous * 2
}

func waitForRestart(delay time.Duration, signals <-chan os.Signal, updates <-chan struct{}) (next time.Duration, shutdown bool) {
	select {
	case <-signals:
		return 0, true
	case <-updates:
		return 0, false
	case <-time.After(delay):
		return delay, false
	}
}

func startScheduler(cmd *exec.Cmd, state *controlState) (<-chan error, error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer writer.Close()
	cmd.ExtraFiles = []*os.File{writer}
	cmd.Env = append(cmd.Environ(), schedext.FallbackPipeEnv+"=3")
	if err := cmd.Start(); err != nil {
		reader.Close()
		return nil, err
	}
	state.childStarted()
	reportDone := make(chan struct{})
	go func() {
		defer close(reportDone)
		var event [1]byte
		if n, _ := reader.Read(event[:]); n == 1 && event[0] == 1 {
			state.setForcedFallback(boolPtr(true))
		}
	}()
	done := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		// Join the reporter before a replacement child can publish its state.
		reader.Close()
		<-reportDone
		state.setForcedFallback(nil)
		done <- err
	}()
	return done, nil
}

func stopChildProcess(cmd *exec.Cmd, done <-chan error, sig os.Signal, timeout time.Duration) error {
	if cmd.Process != nil {
		_ = cmd.Process.Signal(sig)
	}
	select {
	case err := <-done:
		return err
	case <-time.After(timeout):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		return <-done
	}
}

func isUnsupportedSchedExtExit(err error) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == schedext.UnsupportedExitCode
}

func initializeRuntimeConfig(bootstrapConfigPath string, runtimeConfigPath string) error {
	cfg, err := config.LoadConfig(bootstrapConfigPath)
	if err != nil {
		return fmt.Errorf("load bootstrap config for daemon: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(runtimeConfigPath), 0o755); err != nil {
		return fmt.Errorf("create runtime config directory: %w", err)
	}
	if err := writeConfigFile(runtimeConfigPath, cfg); err != nil {
		return fmt.Errorf("initialize runtime config file: %w", err)
	}
	slog.Info("initialized daemon runtime config", "path", runtimeConfigPath)
	return nil
}

func applyRuntimeConfigToFile(runtimeConfigPath string, schedulerBinPath string, req runtimeConfigRequest) (bool, error) {
	cfg, err := config.LoadConfig(runtimeConfigPath)
	if err != nil {
		return false, fmt.Errorf("load current runtime config: %w", err)
	}

	prev := struct {
		Mode              string
		SchedulerName     string
		SliceNsDefault    uint64
		SliceNsMin        uint64
		KernelMode        bool
		MaxTimeWatchdog   bool
		EarlyProcessing   bool
		BuiltinIdle       bool
		MonitoringEnabled bool
	}{
		Mode:              cfg.Scheduler.Mode,
		SchedulerName:     cfg.Scheduler.SchedulerName,
		SliceNsDefault:    cfg.Scheduler.SliceNsDefault,
		SliceNsMin:        cfg.Scheduler.SliceNsMin,
		KernelMode:        cfg.Scheduler.KernelMode,
		MaxTimeWatchdog:   cfg.Scheduler.MaxTimeWatchdog,
		EarlyProcessing:   cfg.EarlyProcessing,
		BuiltinIdle:       cfg.BuiltinIdle,
		MonitoringEnabled: cfg.Monitor.Enabled,
	}

	if req.Mode != "" {
		cfg.Scheduler.Mode = req.Mode
	}
	if req.SchedulerName != "" {
		cfg.Scheduler.SchedulerName = req.SchedulerName
	}
	if req.SliceNsDefault != 0 {
		cfg.Scheduler.SliceNsDefault = req.SliceNsDefault
	}
	if req.SliceNsMin != 0 {
		cfg.Scheduler.SliceNsMin = req.SliceNsMin
	}
	if req.KernelMode != nil {
		cfg.Scheduler.KernelMode = *req.KernelMode
	}
	if req.MaxTimeWatchdog != nil {
		cfg.Scheduler.MaxTimeWatchdog = *req.MaxTimeWatchdog
	}
	if req.EarlyProcessing != nil {
		cfg.EarlyProcessing = *req.EarlyProcessing
	}
	if req.BuiltinIdle != nil {
		cfg.BuiltinIdle = *req.BuiltinIdle
	}
	if req.SchedulerEnabled != nil {
		if !*req.SchedulerEnabled && cfg.Scheduler.Mode == "" {
			cfg.Scheduler.Mode = "none"
		}
		if *req.SchedulerEnabled && cfg.Scheduler.Mode == "" {
			cfg.Scheduler.Mode = "gthulhu"
		}
	}
	if err := validateScheduler(cfg.Scheduler.Mode, cfg.Scheduler.SchedulerName); err != nil {
		return false, err
	}
	if cfg.Scheduler.Mode == "scx" {
		binDir := cfg.Scheduler.SCX.BinDir
		if binDir == "" {
			binDir = filepath.Dir(schedulerBinPath)
		}
		if _, err := scx.ResolveBinary(binDir, cfg.Scheduler.SchedulerName); err != nil {
			return false, err
		}
	}
	if req.MonitoringEnabled != nil {
		cfg.Monitor.Enabled = *req.MonitoringEnabled
	}

	changed := prev.Mode != cfg.Scheduler.Mode ||
		prev.SchedulerName != cfg.Scheduler.SchedulerName ||
		prev.SliceNsDefault != cfg.Scheduler.SliceNsDefault ||
		prev.SliceNsMin != cfg.Scheduler.SliceNsMin ||
		prev.KernelMode != cfg.Scheduler.KernelMode ||
		prev.MaxTimeWatchdog != cfg.Scheduler.MaxTimeWatchdog ||
		prev.EarlyProcessing != cfg.EarlyProcessing ||
		prev.BuiltinIdle != cfg.BuiltinIdle ||
		prev.MonitoringEnabled != cfg.Monitor.Enabled

	if !changed {
		return false, nil
	}

	if err := writeConfigFile(runtimeConfigPath, cfg); err != nil {
		return true, fmt.Errorf("write runtime config: %w", err)
	}
	return true, nil
}

func writeConfigFile(path string, cfg *config.Config) error {
	yamlBytes, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	return os.WriteFile(path, yamlBytes, 0o644)
}

func schedulerCommandFromConfig(configPath string, gthulhuBin string) (string, []string, bool, error) {
	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		return "", nil, false, fmt.Errorf("load runtime config: %w", err)
	}
	mode := strings.TrimSpace(cfg.Scheduler.Mode)
	if mode == "" {
		mode = "gthulhu"
	}
	if mode == "none" {
		if cfg.IsMonitorEnabled() {
			return gthulhuBin, []string{modeScheduler, "-config", configPath}, true, nil
		}
		return "", nil, false, nil
	}
	if err := validateScheduler(mode, cfg.Scheduler.SchedulerName); err != nil {
		return "", nil, false, err
	}
	if err := schedExtSupportChecker(); err != nil {
		if cfg.IsMonitorEnabled() {
			slog.Warn("sched_ext is unavailable; starting Gthulhu in monitor-only mode", "error", err)
			return gthulhuBin, []string{modeScheduler, "-config", configPath}, true, nil
		}
		return "", nil, false, err
	}
	switch mode {
	case "gthulhu", "simple":
		return gthulhuBin, []string{modeScheduler, "-config", configPath}, true, nil
	case "scx":
		binDir := cfg.Scheduler.SCX.BinDir
		if binDir == "" {
			binDir = filepath.Dir(gthulhuBin)
		}
		if _, err := scx.ResolveBinary(binDir, cfg.Scheduler.SchedulerName); err != nil {
			return "", nil, false, err
		}
		// Run through gthulhu scheduler so sched_monitor, scx_stats, typed
		// scx startup args, and scx_layered policy reconciliation stay active.
		return gthulhuBin, []string{modeScheduler, "-config", configPath}, true, nil
	default:
		return "", nil, false, fmt.Errorf("unsupported scheduler mode %q", mode)
	}
}

func validateScheduler(mode string, schedulerName string) error {
	mode = strings.TrimSpace(mode)
	if mode == "" {
		mode = "gthulhu"
	}
	switch mode {
	case "none", "gthulhu", "simple":
		return nil
	case "scx":
		return scx.ValidateSchedulerName(schedulerName)
	default:
		return fmt.Errorf("unsupported scheduler mode %q", mode)
	}
}
