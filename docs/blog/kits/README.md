# Experiment kits

Each kit runs one workload under several schedulers on one machine. Needs
kernel 6.12+ with `CONFIG_SCHED_CLASS_EXT=y`, root, cgroup v2, Python 3.8+, gcc,
make and a built Gthulhu ([runbook](../measurement-runbook.md)).

```bash
sudo python3 colocation/run.py --gthulhu /path/to/Gthulhu/main
```

## Arms

| Arm | Scheduler | Batch jobs | cgroup setting |
|---|---|---|---|
| `eevdf-solo` | EEVDF | no | |
| `eevdf-equal` | EEVDF | yes | both groups `cpu.weight` 100 |
| **`eevdf-weighted`** | EEVDF | yes | 79 and 1: a 2-CPU request next to a BestEffort Pod |
| **`eevdf-idle`** | EEVDF | yes | as above, and `cpu.idle` 1 for batch |
| **`eevdf-nice`** | EEVDF, helper threads at nice 19 | yes | 79 and 1 (kits with helper threads) |
| **`eevdf-fifo`** | EEVDF, critical threads `SCHED_FIFO` | yes | 79 and 1 (kits with helper threads) |
| `gthulhu-solo` | kernel mode, boosted | no | |
| `gthulhu-kernel` | kernel mode, no strategy | yes | 79 and 1; Gthulhu ignores them without [Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34) (not merged) |
| **`gthulhu-kernel-boost`** | kernel mode, boosted | yes | same |
| `gthulhu-user` | user mode, no strategy | yes | same (co-location kit only by default) |
| `gthulhu-user-boost` | user mode, boosted | yes | same (co-location kit only by default) |

The comparison that decides a post is fixed before measuring:
**`gthulhu-kernel-boost` against `eevdf-weighted` and `eevdf-idle`.** Those two
are what Linux offers with cgroup settings alone, and they are strong. In the `game-server`,
`game-streaming` and `rocksdb` kits, `eevdf-nice` and `eevdf-fifo` take the place of
`eevdf-idle`: they are what Linux offers per thread, and count as much as `eevdf-weighted`.
`eevdf-equal` shows how bad contention gets untuned; quoting only that one would
flatter Gthulhu.

To compare two builds or two policy slices, run them in one session, where they see
the same machine: `--variant before=gthulhu-kernel-boost,/path/to/old/main` adds an arm
named `before`. A slice in microseconds and a priority may follow: `,20000,9`.

## Rules

- Every repetition runs all arms once, in shuffled order. The seed is recorded.
- CPU work is a fixed iteration count, calibrated once per session, so all arms
  execute the same work. All processes share one start time.
- Load is open loop: latency counts from when a request was *due*.
- Percentiles are exact, per repetition. Tables show the median of the
  repetitions with `[min, max]`; percentiles are never pooled or averaged.
- A run is **invalid** if the scheduler was not the arm's from start to end, a
  boost was not applied, or a process failed. Invalid runs are listed, not hidden.
- An **overloaded** run stays in: collapsing is a result.
- `gthulhu_cpu_pct` is the CPU time of the Gthulhu process, in percent of one CPU.
  Time spent in BPF is charged to whichever task was running, so it is not in it.

## Before a real run

Idle machine, fixed CPU frequency if possible (`cpupower frequency-set -g
performance`), no hotplug. Keep `session.json`: it holds the kernel, CPU,
governor, SMT, virtualization and Gthulhu commit. On a VM, noise from the host is
part of the result; say so.

## Files

`common/bench.py` is the harness, `common/strategy_server.py` stands in for the
Decision Maker, `common/summarize.py` makes the tables and fills the posts,
`common/compare.py` applies the rule of the emulated sessions, and
`common/src/` has the workloads. `common/vng-check.sh` is the
functional check for a virtme-ng guest ([runbook, section 8](../measurement-runbook.md)).
`--smoke` runs a kit without root or cgroups to
test it; those results are refused by the post filler.

## On Kubernetes

Only the `colocation`, `llm-serving` and `upf` kits have manifests.

`common/k8s-run.sh CASE ARM NODE` runs a case's Jobs on one node. **Not yet run on
a cluster:** the manifests pass strict schema validation and the script was run
against a stub `kubectl` with real containers. It does not set up arms for you.
In the UPF case the generator could not get `SCHED_FIFO` inside a container
(`"gen_fifo":0`), so it is itself scheduled by Gthulhu there; prefer the
bare-metal numbers.

1. Build `common/Dockerfile` and make the image available on the node (`IMAGE=`).
2. Baseline, before installing Gthulhu: `common/k8s-run.sh colocation eevdf-weighted NODE`.
   Export the `IPU` it prints. `SOLO=1` leaves the batch Job out.
3. Install the Helm chart, whose default is kernel mode, and run arm
   `gthulhu-kernel`.
4. Create the boost through the Manager API with the case's
   `k8s/node-policy.json` (set the node name), check it with
   `POST /api/v1/node-scheduling-policies/preview`, then run
   `gthulhu-kernel-boost`:

   ```bash
   curl -X POST "$MANAGER/api/v1/node-scheduling-policies" -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d @colocation/k8s/node-policy.json
   ```

5. To go back to the baseline, uninstall the chart: its scheduler ConfigMap is
   immutable, so switching modes with `helm upgrade` is not reliable.

Use a **node policy**, not a Pod strategy. In kernel mode priorities are looked up
by thread ID, and a Pod strategy records process IDs only, so a multi-threaded
service would have just its main thread boosted.
