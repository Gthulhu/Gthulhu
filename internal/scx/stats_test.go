package scx

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func startFakeSCXStatsServer(t *testing.T, handler func(connNum int64, req statsRequest) string) (string, *atomic.Int64) {
	t.Helper()
	// Keep UNIX socket path under Darwin's 104-byte sun_path limit.
	dir, err := os.MkdirTemp("/tmp", "scxstats-*")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var accepts atomic.Int64
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			connNum := accepts.Add(1)
			go func(c net.Conn, id int64) {
				defer c.Close()
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					var req statsRequest
					if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
						return
					}
					resp := handler(id, req)
					_, _ = c.Write([]byte(resp + "\n"))
				}
			}(conn, connNum)
		}
	}()
	return sock, &accepts
}

func TestStatsClient_LayeredPersistentConnection(t *testing.T) {
	var calls atomic.Int64
	sock, accepts := startFakeSCXStatsServer(t, func(_ int64, req statsRequest) string {
		if req.Req != "stats" {
			return `{"errno":22,"args":{"resp":"bad req"}}`
		}
		n := calls.Add(1)
		if n == 1 {
			return `{"errno":0,"args":{"resp":{"at":1.0,"total":100,"busy":25.5,"util":40.0,"antistall":0,"layers":{"latency":{"index":0,"tasks":2,"util":10.5,"preempt":5.0,"preempt_fail":0.0,"migration":1.0,"slice_us":20000}}}}}`
		}
		return `{"errno":0,"args":{"resp":{"at":2.0,"total":250,"busy":30.0,"util":55.0,"antistall":1,"layers":{"latency":{"index":0,"tasks":3,"util":15.0,"preempt":8.0,"preempt_fail":0.5,"migration":2.0,"slice_us":20000}}}}}`
	})

	client := NewStatsClient(sock)
	defer client.Close()

	s1, err := client.FetchLayered(context.Background())
	if err != nil {
		t.Fatalf("FetchLayered #1: %v", err)
	}
	if s1.Total != 100 || s1.Layers["latency"].Tasks != 2 || s1.Layers["latency"].SliceUs != 20000 {
		t.Fatalf("unexpected layered stats #1: %+v", s1)
	}

	s2, err := client.FetchLayered(context.Background())
	if err != nil {
		t.Fatalf("FetchLayered #2: %v", err)
	}
	if s2.Total != 250 || s2.Antistall != 1 || s2.Layers["latency"].Tasks != 3 {
		t.Fatalf("unexpected layered stats #2: %+v", s2)
	}
	if accepts.Load() != 1 {
		t.Fatalf("expected persistent single connection, got %d accepts", accepts.Load())
	}
}

func TestStatsClient_LAVDAndErrnoReconnects(t *testing.T) {
	sock, accepts := startFakeSCXStatsServer(t, func(connNum int64, req statsRequest) string {
		if req.Args["target"] == "bad" {
			return `{"errno":22,"args":{"resp":"unknown stat target"}}`
		}
		// Connection 1 simulates sampler preemption (errno 22); only a fresh
		// connection succeeds, proving the client resets on errno != 0.
		if connNum == 1 {
			return `{"errno":22,"args":{"resp":"replaced by another sampler"}}`
		}
		return `{"errno":0,"args":{"resp":{"mseq":7,"nr_queued_task":4,"nr_active":2,"nr_sched":500,"nr_preempt":12,"pc_lc":33.3,"power_mode":"performance"}}}`
	})

	client := NewStatsClient(sock)
	defer client.Close()

	if _, err := client.FetchLAVD(context.Background()); err == nil {
		t.Fatalf("expected error on non-zero scx_stats errno")
	}

	lavd, err := client.FetchLAVD(context.Background())
	if err != nil {
		t.Fatalf("FetchLAVD after reconnect: %v", err)
	}
	if lavd.MSeq != 7 || lavd.NrPreempt != 12 || lavd.PowerMode != "performance" {
		t.Fatalf("unexpected lavd stats: %+v", lavd)
	}
	if accepts.Load() != 2 {
		t.Fatalf("expected reconnect after errno != 0, got %d accepts", accepts.Load())
	}

	if _, err := client.FetchRaw(context.Background(), "bad", nil); err == nil {
		t.Fatalf("expected error on non-zero scx_stats errno")
	}
}
