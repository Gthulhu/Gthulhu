package scx

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"time"
)

const defaultStatsTimeout = 2 * time.Second

// StatsClient reads newline-delimited JSON stats from an upstream scx_stats
// UNIX stream socket (default /var/run/scx/root/stats). It holds a persistent
// connection because scx_stats servers compute per-client deltas across calls.
type StatsClient struct {
	socketPath string
	timeout    time.Duration

	mu     sync.Mutex
	conn   net.Conn
	reader *bufio.Reader
}

type statsRequest struct {
	Req  string            `json:"req"`
	Args map[string]string `json:"args"`
}

type statsResponse struct {
	Errno int                        `json:"errno"`
	Args  map[string]json.RawMessage `json:"args"`
}

// LayeredLayerStats is the subset of scx_layered's LayerStats used for
// diagnose-first observability.
type LayeredLayerStats struct {
	Index       int     `json:"index"`
	Util        float64 `json:"util"`
	Tasks       uint32  `json:"tasks"`
	Total       uint64  `json:"total"`
	Preempt     float64 `json:"preempt"`
	PreemptFail float64 `json:"preempt_fail"`
	Migration   float64 `json:"migration"`
	SliceUs     uint64  `json:"slice_us"`
}

// LayeredSysStats is the subset of scx_layered's top-level SysStats.
type LayeredSysStats struct {
	At              float64                      `json:"at"`
	Total           uint64                       `json:"total"`
	Busy            float64                      `json:"busy"`
	Util            float64                      `json:"util"`
	HiFB            float64                      `json:"hi_fb"`
	LoFB            float64                      `json:"lo_fb"`
	Antistall       uint64                       `json:"antistall"`
	FallbackCPUUtil float64                      `json:"fallback_cpu_util"`
	Layers          map[string]LayeredLayerStats `json:"layers"`
}

// LAVDSysStats is the subset of scx_lavd's top-level SysStats.
type LAVDSysStats struct {
	MSeq          uint64  `json:"mseq"`
	NrQueuedTask  uint64  `json:"nr_queued_task"`
	NrActive      uint32  `json:"nr_active"`
	NrSched       uint64  `json:"nr_sched"`
	NrPreempt     uint64  `json:"nr_preempt"`
	PcPC          float64 `json:"pc_pc"`
	PcLC          float64 `json:"pc_lc"`
	PcXMigration  float64 `json:"pc_x_migration"`
	PowerMode     string  `json:"power_mode"`
	PcPerformance float64 `json:"pc_performance"`
	PcBalanced    float64 `json:"pc_balanced"`
	PcPowersave   float64 `json:"pc_powersave"`
}

// NewStatsClient constructs a read-only scx_stats client for socketPath.
func NewStatsClient(socketPath string) *StatsClient {
	if socketPath == "" {
		socketPath = DefaultStatsSocket
	}
	return &StatsClient{
		socketPath: socketPath,
		timeout:    defaultStatsTimeout,
	}
}

// FetchRaw sends a "stats" request for target (default "top") and returns the
// raw JSON value from response args["resp"].
func (c *StatsClient) FetchRaw(ctx context.Context, target string, extraArgs map[string]string) (json.RawMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureConnected(ctx); err != nil {
		return nil, err
	}

	args := make(map[string]string, len(extraArgs)+1)
	for k, v := range extraArgs {
		args[k] = v
	}
	if target != "" && target != "top" {
		args["target"] = target
	}

	payload, err := json.Marshal(statsRequest{Req: "stats", Args: args})
	if err != nil {
		return nil, fmt.Errorf("marshal scx_stats request: %w", err)
	}
	payload = append(payload, '\n')

	deadline := time.Now().Add(c.timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = c.conn.SetDeadline(deadline)

	if _, err := c.conn.Write(payload); err != nil {
		c.resetLocked()
		return nil, fmt.Errorf("write scx_stats request: %w", err)
	}

	line, err := c.reader.ReadBytes('\n')
	if err != nil {
		c.resetLocked()
		return nil, fmt.Errorf("read scx_stats response: %w", err)
	}

	var resp statsResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		c.resetLocked()
		return nil, fmt.Errorf("decode scx_stats response: %w", err)
	}
	if resp.Errno != 0 {
		// Reset connection on protocol/errno errors (e.g. scx_lavd replacing
		// the active sampler with EINVAL) so the next poll reconnects cleanly.
		c.resetLocked()
		return nil, fmt.Errorf("scx_stats errno %d: %s", resp.Errno, string(resp.Args["resp"]))
	}
	raw, ok := resp.Args["resp"]
	if !ok {
		return nil, fmt.Errorf("scx_stats response missing resp field")
	}
	return raw, nil
}

// FetchLayered fetches scx_layered's top-level SysStats.
func (c *StatsClient) FetchLayered(ctx context.Context) (LayeredSysStats, error) {
	raw, err := c.FetchRaw(ctx, "top", nil)
	if err != nil {
		return LayeredSysStats{}, err
	}
	var out LayeredSysStats
	if err := json.Unmarshal(raw, &out); err != nil {
		return LayeredSysStats{}, fmt.Errorf("decode scx_layered stats: %w", err)
	}
	return out, nil
}

// FetchLAVD fetches scx_lavd's top-level SysStats.
func (c *StatsClient) FetchLAVD(ctx context.Context) (LAVDSysStats, error) {
	raw, err := c.FetchRaw(ctx, "top", nil)
	if err != nil {
		return LAVDSysStats{}, err
	}
	var out LAVDSysStats
	if err := json.Unmarshal(raw, &out); err != nil {
		return LAVDSysStats{}, fmt.Errorf("decode scx_lavd stats: %w", err)
	}
	return out, nil
}

// Close closes the underlying UNIX socket connection.
func (c *StatsClient) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return nil
	}
	err := c.conn.Close()
	c.conn = nil
	c.reader = nil
	return err
}

func (c *StatsClient) ensureConnected(ctx context.Context) error {
	if c.conn != nil {
		return nil
	}
	d := net.Dialer{Timeout: c.timeout}
	conn, err := d.DialContext(ctx, "unix", c.socketPath)
	if err != nil {
		return fmt.Errorf("connect scx_stats %s: %w", c.socketPath, err)
	}
	c.conn = conn
	c.reader = bufio.NewReader(conn)
	return nil
}

func (c *StatsClient) resetLocked() {
	if c.conn != nil {
		_ = c.conn.Close()
		c.conn = nil
		c.reader = nil
	}
}
