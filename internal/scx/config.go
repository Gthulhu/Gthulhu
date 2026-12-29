package scx

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/Gthulhu/Gthulhu/internal/config"
	"github.com/Gthulhu/api/pkg/executionpolicy"
)

const (
	DefaultHintMapDir  = "/sys/fs/bpf/gthulhu/scx_layered"
	DefaultStatsSocket = "/var/run/scx/root/stats"

	// Task hint values mapped to Gthulhu's static scx_layered layers.
	// Deleting a hint does not evict a task from its layer in scx_layered, so
	// withdrawal writes HintBaseline to move the task out of latency.
	HintLatency  uint64 = 1 // priority 1..9 (preemptive)
	HintBaseline uint64 = 2 // non-preemptive baseline and neutral withdrawal target

	// Layer indices matching DefaultLayerSpecs order.
	LayerLatency  uint32 = 0
	LayerBaseline uint32 = 1
	LayerDefault  uint32 = 2

	defaultSliceUs     uint64 = 20000
	minSliceUs         uint64 = 1000
	defaultLayerWeight uint32 = 100
)

// LayerSpec matches scx_layered's JSON layer specification schema.
type LayerSpec struct {
	Name    string        `json:"name"`
	Comment string        `json:"comment,omitempty"`
	Matches [][]LayerRule `json:"matches"`
	Kind    LayerKind     `json:"kind"`
}

// LayerRule is one match predicate inside an AND block.
type LayerRule struct {
	HintEquals *uint64 `json:"HintEquals,omitempty"`
}

// LayerKind wraps scx_layered's externally-tagged LayerKind enum.
type LayerKind struct {
	Open *OpenLayer `json:"Open,omitempty"`
}

// OpenLayer holds LayerCommon fields for an Open layer.
type OpenLayer struct {
	SliceUs uint64 `json:"slice_us,omitempty"`
	Preempt bool   `json:"preempt,omitempty"`
	Weight  uint32 `json:"weight,omitempty"`
}

// LayerSliceUs converts scheduler.slice_ns_default into a safe scx_layered
// slice_us value.
func LayerSliceUs(sliceNsDefault uint64) uint64 {
	if sliceNsDefault == 0 {
		return defaultSliceUs
	}
	us := sliceNsDefault / 1000
	if us < minSliceUs {
		return minSliceUs
	}
	return us
}

// DefaultLayerSpecs builds the minimal 3-layer static configuration for
// Gthulhu-managed scx_layered steering. All layers share the same slice_us so
// the latency layer cleanly isolates preemption. (Open layers in scx_layered
// do not participate in weighted CPU allocation, so non-preemptive 10..20
// requests degrade to baseline with an explicit warning.)
func DefaultLayerSpecs(sliceNsDefault uint64) []LayerSpec {
	sliceUs := LayerSliceUs(sliceNsDefault)
	hLatency := HintLatency
	hBaseline := HintBaseline
	return []LayerSpec{
		{
			Name:    "latency",
			Comment: "gthulhu preemptive priority band (1..9)",
			Matches: [][]LayerRule{{{HintEquals: &hLatency}}},
			Kind: LayerKind{Open: &OpenLayer{
				SliceUs: sliceUs,
				Preempt: true,
				Weight:  defaultLayerWeight,
			}},
		},
		{
			Name:    "baseline",
			Comment: "gthulhu non-preemptive baseline and neutral withdrawal target",
			Matches: [][]LayerRule{{{HintEquals: &hBaseline}}},
			Kind: LayerKind{Open: &OpenLayer{
				SliceUs: sliceUs,
				Preempt: false,
				Weight:  defaultLayerWeight,
			}},
		},
		{
			Name:    "default",
			Comment: "unhinted catch-all layer",
			Matches: [][]LayerRule{{}},
			Kind: LayerKind{Open: &OpenLayer{
				SliceUs: sliceUs,
				Preempt: false,
				Weight:  defaultLayerWeight,
			}},
		},
	}
}

// WriteDefaultLayerConfig marshals DefaultLayerSpecs to a private temp file and
// returns its path.
func WriteDefaultLayerConfig(dir string, sliceNsDefault uint64) (string, error) {
	data, err := json.MarshalIndent(DefaultLayerSpecs(sliceNsDefault), "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal scx_layered config: %w", err)
	}
	f, err := os.CreateTemp(dir, "gthulhu-scx-layered-*.json")
	if err != nil {
		return "", fmt.Errorf("create scx_layered config file: %w", err)
	}
	path := f.Name()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", fmt.Errorf("chmod scx_layered config file: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", fmt.Errorf("write scx_layered config file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("close scx_layered config file: %w", err)
	}
	return path, nil
}

// BuildArgs builds the CLI argument vector for an upstream scx_* scheduler.
// For scx_layered, Gthulhu supplies --task-hint-map and f:<layerConfigPath> so
// hint IDs, layer IDs, and slice_us stay aligned with Gthulhu's reconciler.
func BuildArgs(schedulerName string, cfg config.SCXConfig, layerConfigPath, hintMapPath string) ([]string, error) {
	name := strings.TrimSpace(schedulerName)
	for _, arg := range cfg.ExtraArgs {
		if strings.TrimSpace(arg) == "" {
			return nil, fmt.Errorf("scx extra_args must not contain empty arguments")
		}
	}

	if name == SchedulerLayered {
		if layerConfigPath == "" {
			return nil, fmt.Errorf("scx_layered requires a layer config path")
		}
		if hintMapPath == "" {
			return nil, fmt.Errorf("scx_layered requires a task hint map path")
		}
		for _, arg := range cfg.ExtraArgs {
			trimmed := strings.TrimSpace(arg)
			if trimmed == "--task-hint-map" || strings.HasPrefix(trimmed, "--task-hint-map=") {
				return nil, fmt.Errorf("scx extra_args must not override --task-hint-map; use scheduler.scx.hint_map_dir")
			}
			if trimmed == "--run-example" || strings.HasPrefix(trimmed, "--run-example=") ||
				trimmed == "--example" || strings.HasPrefix(trimmed, "--example=") ||
				hasLayeredShortFlag(trimmed, 'e') ||
				trimmed == "--print-and-exit" || strings.HasPrefix(trimmed, "--print-and-exit=") ||
				trimmed == "--monitor" || strings.HasPrefix(trimmed, "--monitor=") ||
				trimmed == "--" {
				return nil, fmt.Errorf("scx extra_args flag %q conflicts with gthulhu-managed scx_layered layers", arg)
			}
			if strings.HasPrefix(trimmed, "f:") || strings.HasPrefix(trimmed, "file:") ||
				strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "{") {
				return nil, fmt.Errorf("scx extra_args must not supply layer specs when managed by gthulhu: %q", arg)
			}
		}
		args := make([]string, 0, len(cfg.ExtraArgs)+3)
		args = append(args, "--task-hint-map", hintMapPath)
		args = append(args, cfg.ExtraArgs...)
		args = append(args, "f:"+layerConfigPath)
		return args, nil
	}

	args := make([]string, len(cfg.ExtraArgs))
	copy(args, cfg.ExtraArgs)
	return args, nil
}

// hasLayeredShortFlag checks Clap-style short option clusters (e.g. -e,
// -eexample.json, -veexample.json, -neexample.json), stopping once a short
// flag that consumes the rest of the token as a value is encountered.
func hasLayeredShortFlag(arg string, target byte) bool {
	if len(arg) < 2 || arg[0] != '-' || arg[1] == '-' {
		return false
	}
	for i := 1; i < len(arg); i++ {
		c := arg[i]
		if c == target {
			return true
		}
		switch c {
		case 's', 'M', 'i':
			// Value-taking short flags consume the remainder of the token.
			return false
		case 't':
			// -t uses require_equals=true in scx_layered, so it only consumes
			// the rest of the token when immediately followed by '='.
			if i+1 < len(arg) && arg[i+1] == '=' {
				return false
			}
		}
	}
	return false
}

// BandMapping describes how a Gthulhu strategy maps onto scx_layered's coarse
// static layers.
type BandMapping struct {
	Active         bool
	Layer          string
	Hint           uint64
	Preempt        bool
	AppliedSliceUs uint64
	Degraded       bool
	DegradeReason  string
}

// MapPriority maps a Gthulhu priority and optional per-TID slice onto the
// nearest scx_layered coarse layer, degrading instead of failing closed.
func MapPriority(priority int, requestedSliceNs uint64, layerSliceUs uint64) BandMapping {
	if priority <= 0 {
		return BandMapping{Active: false}
	}
	if layerSliceUs == 0 {
		layerSliceUs = defaultSliceUs
	}

	m := BandMapping{
		Active:         true,
		AppliedSliceUs: layerSliceUs,
		Degraded:       true,
	}

	var reasons []string
	switch {
	case executionpolicy.IsPreemptivePriority(priority):
		m.Layer = "latency"
		m.Hint = HintLatency
		m.Preempt = true
		reasons = append(reasons, "coarse_preemptive_band")
	case priority <= executionpolicy.MaxClassPriority:
		m.Layer = "baseline"
		m.Hint = HintBaseline
		m.Preempt = false
		reasons = append(reasons, "non_preemptive_band_degraded_to_baseline")
	default:
		m.Layer = "baseline"
		m.Hint = HintBaseline
		m.Preempt = false
		reasons = append(reasons, "priority_clamped_to_baseline")
	}

	if requestedSliceNs > 0 && requestedSliceNs != layerSliceUs*1000 {
		reasons = append(reasons, "per_tid_slice_replaced_by_layer_slice")
	}
	m.DegradeReason = strings.Join(reasons, ",")
	return m
}
