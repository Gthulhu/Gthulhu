# Kit: userspace packet forwarding on shared cores

```bash
sudo python3 run.py --gthulhu ../../../../main
```

```text
CPU 0        upfload     sends GTP-U at 5000 packets/s, receives the result
CPUs 1..n-1  upffwd      receives, looks up the TEID, 10 us of CPU, forwards
             batchburn   2 processes per shared CPU
```

`upffwd` is a minimal stand-in for an interrupt-driven userspace UPF. It is not
free5GC, and everything runs over loopback. See [the shared rules](../README.md).

| Metric | Meaning |
|---|---|
| `fwd_p50/p99/p999_us` | send → kernel receive timestamp at the sink |
| `loss_pct` | packets that never came back; these have no latency sample |
| `gen_late_p99_us` | how late the generator was; over 1 ms invalidates the run |
| `batch_units_per_s`, `batch_rel_pct` | what the neighbour got |

The kernel timestamp keeps the sink's own scheduling delay out of the result. The
generator asks for `SCHED_FIFO`, which stays above sched_ext tasks; `gen_fifo` in
the raw output says whether it got it.

## What this cannot show

- **gtp5g**, free5GC's kernel module, forwards in softirq context. sched_ext does
  not schedule softirqs, so Gthulhu cannot prioritize that path directly.
- **DPDK** UPFs poll on dedicated cores, where there is nothing to schedule.
- No NIC, no NUMA, no line rate.
