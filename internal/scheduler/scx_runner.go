package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Gthulhu/Gthulhu/internal/config"
	"github.com/Gthulhu/Gthulhu/internal/schedext"
	"github.com/Gthulhu/Gthulhu/internal/scheduler/policy"
	"github.com/Gthulhu/Gthulhu/internal/scx"
	"github.com/Gthulhu/plugin/plugin/gthulhu"
)

const (
	scxHintMapReadyTimeout = 10 * time.Second
	// Must stay strictly shorter than daemon's 5s gracefulStopTimeout so this
	// wrapper can SIGKILL a SIGTERM-ignoring scx child before daemon kills us.
	scxChildStopTimeout = 2 * time.Second
)

func runSCXScheduler(ctx context.Context, cfg *config.Config) error {
	fallbackPipe := schedext.FallbackPipe()
	if fallbackPipe != nil {
		defer fallbackPipe.Close()
	}
	name := strings.TrimSpace(cfg.Scheduler.SchedulerName)
	binDir := cfg.Scheduler.SCX.BinDir
	if binDir == "" {
		exePath, err := os.Executable()
		if err != nil {
			return fmt.Errorf("resolve executable path for scx binary lookup: %w", err)
		}
		binDir = filepath.Dir(exePath)
	}
	binPath, err := scx.ResolveBinary(binDir, name)
	if err != nil {
		return err
	}

	var hintMapPath string
	var layerConfigPath string
	if name == scx.SchedulerLayered {
		hintMapPath, err = scx.PreparePrivateHintMapPath(cfg.Scheduler.SCX.HintMapDir)
		if err != nil {
			return err
		}
		defer func() { _ = os.Remove(hintMapPath) }()

		generatedPath, err := scx.WriteDefaultLayerConfig("", cfg.Scheduler.SliceNsDefault)
		if err != nil {
			return err
		}
		layerConfigPath = generatedPath
		defer func() { _ = os.Remove(generatedPath) }()
	}

	childArgs, err := scx.BuildArgs(name, cfg.Scheduler.SCX, layerConfigPath, hintMapPath)
	if err != nil {
		return err
	}

	sigCtx, stopSignals := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()
	runCtx, runCancel := context.WithCancel(sigCtx)

	slog.Info("starting upstream scx scheduler", "scheduler", name, "binary", binPath, "args", childArgs)
	child, err := scx.StartChild(binPath, childArgs)
	if err != nil {
		runCancel()
		return err
	}
	defer func() {
		runCancel()
		if stopErr := child.Stop(scxChildStopTimeout); stopErr != nil {
			slog.Warn("scx child exited during cleanup", "scheduler", name, "error", stopErr)
		}
	}()

	interval := time.Duration(policy.NormalizeAPIInterval(cfg.Api.Interval, cfg.Api.Enabled)) * time.Second
	if name == scx.SchedulerLayered || name == scx.SchedulerLAVD {
		statsClient := scx.NewStatsClient(cfg.Scheduler.SCX.StatsSocket)
		defer func() { _ = statsClient.Close() }()
		go pollSCXStats(runCtx, name, statsClient, interval)
	}

	if name != scx.SchedulerLayered {
		if name == scx.SchedulerLAVD && cfg.Api.Enabled {
			slog.Info("scx_lavd runs in observe-only mode; per-tid policies are not applied")
		}
		select {
		case <-runCtx.Done():
			_ = child.Stop(scxChildStopTimeout)
			return nil
		case <-child.Done():
			if err := child.ExitErr(); err != nil {
				return fmt.Errorf("%s exited: %w", name, err)
			}
			return fmt.Errorf("%s exited unexpectedly with status 0", name)
		}
	}

	if err := scx.WaitForPath(runCtx, hintMapPath, child, scxHintMapReadyTimeout); err != nil {
		return err
	}
	store, err := scx.OpenBPFHintStore(hintMapPath, readTaskStartTime)
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()

	var fallbackTriggered atomic.Bool
	// LayerObserver is intentionally unset in this prototype, so verified
	// neutral hints are retained until task exit/re-boost and
	// runnable_layer_transition_timeout is inactive in production for now.
	reconciler := scx.NewLayeredReconciler(scx.ReconcilerOptions{
		Store:        store,
		LayerSliceUs: scx.LayerSliceUs(cfg.Scheduler.SliceNsDefault),
		ForceFallback: func() {
			fallbackTriggered.Store(true)
			runCancel()
		},
		Logger:   slog.Default(),
		BootTime: scx.ReadBootTime("/proc"),
	})

	var latest atomic.Pointer[kernelSnapshot]
	snapReady := make(chan struct{}, 1)
	if scxAPIPollingEnabled(cfg.Api) {
		pluginCfg := buildPluginConfig(cfg)
		strategyClient, err := gthulhu.NewJWTClient(
			pluginCfg.APIConfig.PublicKeyPath,
			pluginCfg.APIConfig.BaseURL,
			pluginCfg.APIConfig.AuthEnabled,
			pluginCfg.APIConfig.MTLS,
		)
		if err != nil {
			return fmt.Errorf("create strategy client for scx_layered: %w", err)
		}
		go pollSCXStrategies(runCtx, strategyClient, cfg.Api.Url, interval, &latest, snapReady)
	} else {
		slog.Info("scx_layered running without Decision Maker API polling (api disabled or incomplete)")
	}

	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		if snap := latest.Swap(nil); snap != nil {
			reconciler.Reconcile(toSCXStrategies(snap.strategies), snap.receivedAt)
		} else {
			reconciler.Tick()
		}

		select {
		case <-snapReady:
		case <-child.Done():
			detail := "exited"
			if err := child.ExitErr(); err != nil {
				detail = err.Error()
			}
			reconciler.ReportShutdown("scx_child_exit", detail, true, 0)
			if err := child.ExitErr(); err != nil {
				return fmt.Errorf("%s exited: %w", name, err)
			}
			return fmt.Errorf("%s exited unexpectedly with status 0", name)
		case <-runCtx.Done():
			start := time.Now()
			_ = child.Stop(scxChildStopTimeout)
			if fallbackTriggered.Load() {
				if err := schedext.ReportForcedFallback(fallbackPipe); err != nil {
					slog.Error("failed to report forced EEVDF fallback to daemon", "error", err)
				}
				reconciler.ReportShutdown("forced_eevdf_fallback", "scx_layered stopped; holding in monitor-only EEVDF fallback", true, time.Since(start))
				// Hold in monitor-only mode until SIGTERM/config update so
				// daemon does not immediately restart the failed scheduler.
				// Use sigCtx so any signal received during child.Stop is not lost.
				slog.Error("scx_layered detached after unverified withdrawal; holding on EEVDF until config update or shutdown")
				<-sigCtx.Done()
				slog.Info("Gthulhu exit")
				return nil
			}
			reconciler.ReportShutdown("scheduler_shutdown", "scx_layered stopped", true, time.Since(start))
			return nil
		case <-ticker.C:
		}
	}
}

func scxAPIPollingEnabled(api config.ApiConfig) bool {
	if !api.Enabled || strings.TrimSpace(api.Url) == "" {
		return false
	}
	if api.AuthEnabled && strings.TrimSpace(api.PublicKeyPath) == "" {
		return false
	}
	return true
}

func pollSCXStrategies(ctx context.Context, client strategyHTTPClient, baseURL string, interval time.Duration, latest *atomic.Pointer[kernelSnapshot], notify chan<- struct{}) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if snapshot, err := fetchKernelSnapshot(client, baseURL); err == nil {
			latest.Store(&snapshot)
			select {
			case notify <- struct{}{}:
			default:
			}
		} else {
			slog.Warn("Failed to fetch scheduling strategies for scx_layered", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func toSCXStrategies(in []kernelStrategy) []scx.Strategy {
	out := make([]scx.Strategy, 0, len(in))
	for _, s := range in {
		if m := s.NodePolicy; m != nil && (s.PID != m.IntendedKey || s.PID != m.Task.TID) {
			slog.Warn("scx_layered: ignoring strategy with mismatched node policy key",
				"pid", s.PID, "intended_key", m.IntendedKey, "tid", m.Task.TID)
			continue
		}
		var expires *time.Time
		var gen int64
		if s.ExecutionPlan != nil {
			gen = s.ExecutionPlan.PolicyGeneration
			if s.ExecutionPlan.BoostExpiresAt != nil {
				t := *s.ExecutionPlan.BoostExpiresAt
				expires = &t
			}
		} else if s.NodePolicy != nil {
			gen = s.NodePolicy.Policy.Generation
		}
		out = append(out, scx.Strategy{
			PID:              s.PID,
			Priority:         s.Priority,
			ExecutionTime:    s.ExecutionTime,
			StartTime:        s.identityStartTime(),
			ProvenanceID:     provenanceID(s),
			PolicyGeneration: gen,
			PlanDerived:      s.ExecutionPlan != nil,
			BoostExpiresAt:   expires,
		})
	}
	return out
}

func pollSCXStats(ctx context.Context, schedulerName string, client *scx.StatsClient, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		switch schedulerName {
		case scx.SchedulerLayered:
			stats, err := client.FetchLayered(ctx)
			if err != nil {
				slog.Debug("scx_layered stats poll failed", "error", err)
				continue
			}
			slog.Info("scx_stats",
				"scheduler", schedulerName,
				"total", stats.Total,
				"busy", stats.Busy,
				"util", stats.Util,
				"antistall", stats.Antistall,
				"layers", stats.Layers,
			)
		case scx.SchedulerLAVD:
			stats, err := client.FetchLAVD(ctx)
			if err != nil {
				slog.Debug("scx_lavd stats poll failed", "error", err)
				continue
			}
			slog.Info("scx_stats",
				"scheduler", schedulerName,
				"mseq", stats.MSeq,
				"nr_queued_task", stats.NrQueuedTask,
				"nr_active", stats.NrActive,
				"nr_sched", stats.NrSched,
				"nr_preempt", stats.NrPreempt,
				"pc_lc", stats.PcLC,
				"power_mode", stats.PowerMode,
			)
		}
	}
}
