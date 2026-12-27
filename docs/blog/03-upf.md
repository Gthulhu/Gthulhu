---
title: "Sharing cores with a 5G user plane: where a sched_ext scheduler helps, and where it cannot"
draft: true
---

> **DRAFT. The measurements are placeholders.** See [README](README.md).

# Sharing cores with a 5G user plane: where a sched_ext scheduler helps, and where it cannot

The User Plane Function (UPF) carries every subscriber packet in a 5G core. In a
central site it gets dedicated cores. At the edge, on a node with a handful of
CPUs, it often has to share them, and a neighbour's burst becomes packet jitter.

A January 2026 study instrumented the GTP-U path of a UPF on Kubernetes and found
that even prioritized slices degrade when a noisy neighbour shares the hardware
[1]. This post looks at one part of that: the time a packet waits because the
thread that should forward it is not running.

## First, which UPF?

| Data path | Can Gthulhu help? |
|---|---|
| Userspace, interrupt-driven, on shared cores | **Yes: this post** |
| Kernel module, such as free5GC's gtp5g | Not directly. It forwards in softirq context, which sched_ext does not schedule |
| DPDK polling on dedicated cores | No. There is nothing to schedule |

If your UPF is in the last two rows, the numbers below do not apply to its data
path.

## Setup

| | |
|---|---|
| Machine | {{env.upf.cpu}}, {{env.upf.nproc}} CPUs, virtualization: {{env.upf.virt}} |
| Kernel | {{env.upf.kernel}} |
| Gthulhu | {{env.upf.gthulhu_commit}} |
| Forwarder | one thread: receive GTP-U, look up the tunnel, 10 µs of CPU, forward |
| Load | 5,000 packets per second from a separate CPU, over loopback |
| Neighbour | 2 busy processes per shared CPU |
| Runs | 5 repetitions of 60 s, in shuffled order |

The forwarder is a minimal stand-in, not free5GC. Latency runs from the send call
to the kernel's receive timestamp, so delays in the measuring thread do not count.

## Results

| | p50 µs | p99 µs | p99.9 µs | Loss % | Neighbour throughput, % |
|---|---:|---:|---:|---:|---:|
| EEVDF, no neighbour | {{upf.eevdf-solo.fwd_p50_us}} | {{upf.eevdf-solo.fwd_p99_us}} | {{upf.eevdf-solo.fwd_p999_us}} | {{upf.eevdf-solo.loss_pct}} | – |
| Gthulhu, no neighbour | {{upf.gthulhu-solo.fwd_p50_us}} | {{upf.gthulhu-solo.fwd_p99_us}} | {{upf.gthulhu-solo.fwd_p999_us}} | {{upf.gthulhu-solo.loss_pct}} | – |
| EEVDF, equal weights | {{upf.eevdf-equal.fwd_p50_us}} | {{upf.eevdf-equal.fwd_p99_us}} | {{upf.eevdf-equal.fwd_p999_us}} | {{upf.eevdf-equal.loss_pct}} | {{upf.eevdf-equal.batch_rel_pct}} |
| **EEVDF, Kubernetes weights** | {{upf.eevdf-weighted.fwd_p50_us}} | {{upf.eevdf-weighted.fwd_p99_us}} | {{upf.eevdf-weighted.fwd_p999_us}} | {{upf.eevdf-weighted.loss_pct}} | {{upf.eevdf-weighted.batch_rel_pct}} |
| **EEVDF, neighbour `cpu.idle`** | {{upf.eevdf-idle.fwd_p50_us}} | {{upf.eevdf-idle.fwd_p99_us}} | {{upf.eevdf-idle.fwd_p999_us}} | {{upf.eevdf-idle.loss_pct}} | {{upf.eevdf-idle.batch_rel_pct}} |
| Gthulhu, no policy | {{upf.gthulhu-kernel.fwd_p50_us}} | {{upf.gthulhu-kernel.fwd_p99_us}} | {{upf.gthulhu-kernel.fwd_p999_us}} | {{upf.gthulhu-kernel.loss_pct}} | {{upf.gthulhu-kernel.batch_rel_pct}} |
| **Gthulhu, forwarder boosted** | {{upf.gthulhu-kernel-boost.fwd_p50_us}} | {{upf.gthulhu-kernel-boost.fwd_p99_us}} | {{upf.gthulhu-kernel-boost.fwd_p999_us}} | {{upf.gthulhu-kernel-boost.loss_pct}} | {{upf.gthulhu-kernel-boost.batch_rel_pct}} |

*Median of 5 repetitions, [min, max].*

[TO WRITE AFTER MEASUREMENT: p99 and p99.9 against the two bold EEVDF rows, any
packet loss, and the neighbour's cost.]

[TO WRITE AFTER MEASUREMENT: invalid and ejected runs per row, including zero.]

## What to know before trying this

- **`SCHED_FIFO` is the usual telecom answer** and was not tested here. It can also
  give a forwarder immediate access to a CPU, at the price of privileges and its
  own starvation risks. Compare against it before choosing.
- **Dedicated cores are still the safest choice** if you can afford them. Sharing is
  for sites that cannot.
- **An ejection matters more here.** If the kernel removes a stalled scheduler,
  packets may have waited for seconds before it did.
- **Kubernetes CPU requests and limits are not enforced** on a node while Gthulhu is
  attached; see [the co-location post](01-colocation.md).
- **Loopback is not a network card.** There is no NIC interrupt, no NUMA effect and
  no line rate in these numbers.

## Reproduce it

```bash
cd docs/blog/kits && sudo python3 upf/run.py --gthulhu ../../../main
```

See the [kit](kits/upf). The next step is the same comparison with a real
userspace UPF and a radio simulator.

## Sources

1. Moreira et al., [Noisy Neighbor Influence in the Data Plane of Beyond 5G Networks](https://arxiv.org/abs/2601.12106), 2026 (preprint).
