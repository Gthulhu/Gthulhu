---
title: "Batch jobs next to a latency-sensitive service: what a sched_ext scheduler changes"
draft: true
---

> **DRAFT. The measurements are placeholders.** See [README](README.md).

# Batch jobs next to a latency-sensitive service: what a sched_ext scheduler changes

Most clusters have CPU to spare and cannot use it. Fill a node with batch work and
the service that shares it still has enough CPU on average, but its slowest
requests get slower. So the spare capacity stays idle.

Researchers describe the same trade-off. The HarvestContainers paper (NSDI '26)
argues that cgroup controls divide CPU by *time*, while latency-sensitive
containers need *whole cores* at peak; its prototype shares up to 75% of unused
cores while keeping tail latency within 4% of running alone [1]. Meta reports 28%
lower p99 latency in its ads retrieval stage after moving from kernel 6.4 with CFS
to 6.9 with a custom sched_ext scheduler [2]. That is Meta's scheduler and
workload, not ours, but it shows that CPU scheduling policy can matter in
production.

This post measures what [Gthulhu](https://github.com/Gthulhu/Gthulhu), a
Kubernetes-aware sched_ext scheduler, does for a small, reproducible version of
the problem.

## The problem in one picture

A request arrives and its thread becomes runnable. If a batch process holds the
CPU, the thread waits until the scheduler takes the CPU away. That wait is often
zero. The 99th percentile is made of the times it is not.

Linux already has answers. EEVDF, the default scheduler, honours `cpu.weight`,
which Kubernetes derives from CPU requests, and `cpu.idle` marks a group as
background work. A fair test has to beat those, not an untuned machine.

Gthulhu's answer is different: name the threads that matter, and let them preempt
everything else as soon as they wake.

## Setup

| | |
|---|---|
| Machine | {{env.coloc.cpu}}, {{env.coloc.nproc}} CPUs, virtualization: {{env.coloc.virt}} |
| Kernel | {{env.coloc.kernel}} |
| Gthulhu | {{env.coloc.gthulhu_commit}} |
| Service | 2 threads; each handles a request every 1 ms that costs 200 µs of CPU |
| Batch | 2 busy processes per CPU |
| Runs | 5 repetitions of 60 s, in shuffled order |

The service is synthetic: a timer and a fixed amount of computation, without
network or disk. Latency counts from the moment a request was *due*, so one stall
is charged to every request it delays. The machine ran no Kubernetes; processes
were placed in cgroups with the weights Kubernetes would set for a 2-CPU request
and a BestEffort Pod.

We decided before measuring that the comparison that counts is boosted Gthulhu
against EEVDF with weights and with `cpu.idle`.

## Results

| | p50 µs | p99 µs | p99.9 µs | Batch throughput, % |
|---|---:|---:|---:|---:|
| EEVDF, service alone | {{coloc.eevdf-solo.resp_p50_us}} | {{coloc.eevdf-solo.resp_p99_us}} | {{coloc.eevdf-solo.resp_p999_us}} | – |
| Gthulhu, service alone | {{coloc.gthulhu-solo.resp_p50_us}} | {{coloc.gthulhu-solo.resp_p99_us}} | {{coloc.gthulhu-solo.resp_p999_us}} | – |
| EEVDF, equal weights | {{coloc.eevdf-equal.resp_p50_us}} | {{coloc.eevdf-equal.resp_p99_us}} | {{coloc.eevdf-equal.resp_p999_us}} | {{coloc.eevdf-equal.batch_rel_pct}} |
| **EEVDF, Kubernetes weights** | {{coloc.eevdf-weighted.resp_p50_us}} | {{coloc.eevdf-weighted.resp_p99_us}} | {{coloc.eevdf-weighted.resp_p999_us}} | {{coloc.eevdf-weighted.batch_rel_pct}} |
| **EEVDF, batch `cpu.idle`** | {{coloc.eevdf-idle.resp_p50_us}} | {{coloc.eevdf-idle.resp_p99_us}} | {{coloc.eevdf-idle.resp_p999_us}} | {{coloc.eevdf-idle.batch_rel_pct}} |
| Gthulhu, no policy | {{coloc.gthulhu-kernel.resp_p50_us}} | {{coloc.gthulhu-kernel.resp_p99_us}} | {{coloc.gthulhu-kernel.resp_p999_us}} | {{coloc.gthulhu-kernel.batch_rel_pct}} |
| **Gthulhu, service boosted** | {{coloc.gthulhu-kernel-boost.resp_p50_us}} | {{coloc.gthulhu-kernel-boost.resp_p99_us}} | {{coloc.gthulhu-kernel-boost.resp_p999_us}} | {{coloc.gthulhu-kernel-boost.batch_rel_pct}} |
| Gthulhu user mode, boosted | {{coloc.gthulhu-user-boost.resp_p50_us}} | {{coloc.gthulhu-user-boost.resp_p99_us}} | {{coloc.gthulhu-user-boost.resp_p999_us}} | {{coloc.gthulhu-user-boost.batch_rel_pct}} |

*Median of 5 repetitions, [min, max]. Throughput is relative to EEVDF with
Kubernetes weights.*

The Gthulhu process itself used {{coloc.gthulhu-kernel-boost.gthulhu_cpu_pct}}% of
one CPU in kernel mode and {{coloc.gthulhu-user-boost.gthulhu_cpu_pct}}% in user
mode.

[TO WRITE AFTER MEASUREMENT: what changed at p99 and p99.9 against the two bold
EEVDF rows, and what it cost in batch throughput. Say so if ranges overlap or if
EEVDF was better.]

[TO WRITE AFTER MEASUREMENT: number of runs ejected by the kernel watchdog or
otherwise invalid, per row, including zero.]

## What to know before trying this

- **CPU requests and limits stop working on that node.** Gthulhu does not implement
  the kernel's cgroup callbacks for CPU weight and bandwidth. While it is attached,
  requests lose their weight and limits are not enforced; `cpuset` still works.
  Without a policy, a batch Pod competes as an equal of your service.
- **A boost is close to absolute.** A boosted thread that never sleeps can starve
  others on its CPU. Boost threads that do short bursts of work.
- **Scheduling is not all of interference.** Shared cache, memory bandwidth and
  SMT siblings are untouched.
- **If Gthulhu stalls, the kernel removes it** after about 5 seconds and everything
  returns to EEVDF. The machine survives, but the benefit disappears quietly.
- **This was one small machine with a synthetic service**, not a cluster.

## Reproduce it

You need a kernel 6.12+ with `CONFIG_SCHED_CLASS_EXT=y`, and a
[built Gthulhu](measurement-runbook.md).

```bash
cd docs/blog/kits && sudo python3 colocation/run.py --gthulhu ../../../main
```

The [kit](kits/colocation) has the source, the raw output format and a Kubernetes
variant. If your numbers disagree with ours, please open an issue.

## Sources

1. A. Hall et al., [Harvesting Spare CPU Resources in Container Systems](https://www.usenix.org/conference/nsdi26/presentation/hall), NSDI '26.
2. Meta Engineering, [Modernizing the Meta Ads Service With an Open Source Kernel Scheduler](https://engineering.fb.com/2026/07/13/ml-applications/modernizing-the-meta-ads-service-with-an-open-source-kernel-scheduler/), July 2026.
