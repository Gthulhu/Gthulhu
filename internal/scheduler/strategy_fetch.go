package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Gthulhu/api/decisionmaker/domain"
	"github.com/Gthulhu/plugin/plugin/util"
)

type strategyHTTPClient interface {
	MakeAuthenticatedRequest(method, url string, body io.Reader) (*http.Response, error)
}

// kernelRemoval is a Decision Maker's explanation for a plan-derived
// strategy it stopped publishing (claim released, Pod deleted, ...).
type kernelRemoval struct {
	PID        int       `json:"pid"`
	StartTime  uint64    `json:"startTime,omitempty"`
	Reason     string    `json:"reason"`
	Detail     string    `json:"detail,omitempty"`
	ReleasedAt time.Time `json:"releasedAt"`
	// ExecutionPlan is the provenance of the withdrawn strategy; a removal
	// only explains a strategy with the same provenance.
	ExecutionPlan *domain.ExecutionPlanMatch `json:"executionPlanMatch,omitempty"`
}

// kernelSnapshot is one complete strategies response.
type kernelSnapshot struct {
	strategies []kernelStrategy
	removals   []kernelRemoval
	receivedAt time.Time
}

func fetchKernelStrategies(client strategyHTTPClient, baseURL string) ([]kernelStrategy, error) {
	snapshot, err := fetchKernelSnapshot(client, baseURL)
	return snapshot.strategies, err
}

func fetchKernelSnapshot(client strategyHTTPClient, baseURL string) (kernelSnapshot, error) {
	resp, err := client.MakeAuthenticatedRequest(http.MethodGet, strings.TrimRight(baseURL, "/")+"/api/v1/scheduling/strategies", nil)
	if err != nil {
		return kernelSnapshot{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return kernelSnapshot{}, fmt.Errorf("decision maker strategies: HTTP %d", resp.StatusCode)
	}
	var result struct {
		Success    bool             `json:"success"`
		Scheduling []kernelStrategy `json:"scheduling"`
		Removed    []kernelRemoval  `json:"removed"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return kernelSnapshot{}, fmt.Errorf("decode decision maker strategies: %w", err)
	}
	if !result.Success || result.Scheduling == nil {
		return kernelSnapshot{}, fmt.Errorf("decision maker did not return a successful strategies snapshot")
	}
	return kernelSnapshot{strategies: result.Scheduling, removals: result.Removed, receivedAt: time.Now()}, nil
}

// The scheduler consumes only the latest successful complete snapshot. A
// network failure is never treated as an authoritative empty snapshot.
func pollKernelStrategies(ctx context.Context, client strategyHTTPClient, baseURL string, interval time.Duration, latest *atomic.Pointer[kernelSnapshot]) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if snapshot, err := fetchKernelSnapshot(client, baseURL); err == nil {
			latest.Store(&snapshot)
		} else {
			slog.Warn("Failed to fetch kernel scheduling strategies", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// pollPluginStrategies feeds the user-space scheduler's strategy map. A failed
// fetch keeps the current strategies.
func pollPluginStrategies(ctx context.Context, client strategyHTTPClient, baseURL string, interval time.Duration, update func([]util.SchedulingStrategy)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if fetched, err := fetchKernelStrategies(client, baseURL); err == nil {
			strategies := make([]util.SchedulingStrategy, 0, len(fetched))
			for _, s := range fetched {
				strategies = append(strategies, util.SchedulingStrategy{Priority: s.Priority, ExecutionTime: s.ExecutionTime, PID: s.PID})
			}
			update(strategies)
		} else {
			slog.Warn("Failed to fetch scheduling strategies", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
