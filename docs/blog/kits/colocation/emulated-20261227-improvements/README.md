# Can the policy beat EEVDF? Emulated sessions, 27 December 2026

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

> **Superseded for qumun#33.** Its code changed after review. The current results are in
> [emulated-20261231-review-fixes-33](../emulated-20261231-review-fixes-33/). The comparison of changes A to E below was not repeated.

QEMU 8.2.2 (TCG), guest kernel `7.0.0-56-generic`, guests with 3 and 4 vCPUs on a 4-CPU
container, the kit's workload as in the earlier sessions (two service threads, 2 ms of
CPU every 10 ms; two batch processes per vCPU), 5 repetitions of 60 s in shuffled order.
195 of 195 runs are valid (170 here and 25 for the side effect below), with no ejections.

**Answer: no.** With the fix and two improvements the policy matches EEVDF on p99, p99.9 and
batch throughput. It does not beat it, and it stays behind on p50 (about 5%) and on the
median wakeup delay (1.5 to 1.9 times). A win needed a median p99.9 at least 10% lower
and at least 4 of 5 repetitions better, in both guests; that rule was set before the
sessions. The final build ([Gthulhu/qumun#33](https://github.com/Gthulhu/qumun/pull/33)) failed it in all three. With 4 vCPUs its p99.9 was
0.51, 0.81 and 1.03 times that of EEVDF; with 3 vCPUs 0.90, 1.02 and 0.94.

Batch throughput leaves no room for a win: EEVDF lost only about 2% of the machine to
idle time and overhead.

## Builds

All are Gthulhu `2dfd190` with a different qumun, and the policy on (level 1, 5 ms slice).

| Name in the files | qumun |
|---|---|
| `eevdf-weighted` | none: EEVDF with Kubernetes weights |
| `newbase` | `main` at `f54c96f`, before the fix |
| `gthulhu-kernel-boost` | the ported fix, `80068ea` |
| `a` | plus A: no thread that polls an unused ring buffer in kernel mode |
| `ab` | plus B: full slices for CPU-bound tasks while priority tasks are active. Same source as `be1b396` |
| `abc` | plus C: place and dispatch priority tasks in `ops.select_cpu` |
| `abcde` | plus D and E |
| `abd` | `ab` plus D: do not kick a CPU that is about to pick a task anyway |
| `abe` | `ab` plus E: `running_task` as an array instead of a hash map |

C, D and E were dropped; [`dropped-c-d-e.diff`](dropped-c-d-e.diff) has the code.
Session 2 tests D and session 3 tests E, with rules written down beforehand
([`plan.txt`](plan.txt)). `abe` looks like a win with 3 vCPUs and is worse than EEVDF
with 4, so it fails both its own rule and the one for a win.

## Ratios to EEVDF

Ratio of medians, then the number of repetitions that were better than EEVDF's. Below 1
is better for latency, above 1 for throughput. *QEMU TCG emulated environment, relative
comparison only — absolute values are not bare-metal measurements.*

### 3 vCPUs

| Session | Build | p50 | p99 | p99.9 | median wakeup delay | batch throughput |
|---|---|---:|---:|---:|---:|---:|
| 1 | qumun main, before | 1.07 (0/5) | 1.22 (1/5) | 2.82 (1/5) | 1.43 (0/5) | 0.85 (0/5) |
| 1 | ported fix | 1.03 (1/5) | 1.00 (3/5) | 0.90 (4/5) | 1.33 (0/5) | 0.91 (1/5) |
| 1 | fix + A | 1.10 (0/5) | 1.15 (0/5) | 0.93 (3/5) | 1.51 (0/5) | 0.87 (0/5) |
| 1 | **fix + A + B (qumun#33)** | 1.04 (0/5) | 1.01 (2/5) | 0.90 (3/5) | 1.50 (0/5) | 0.98 (3/5) |
| 1 | fix + A + B + C | 1.06 (0/5) | 1.13 (1/5) | 0.95 (2/5) | 1.44 (0/5) | 0.91 (0/5) |
| 1 | fix + A + B + C + D + E | 1.02 (0/5) | 1.08 (1/5) | 0.93 (3/5) | 1.22 (0/5) | 0.96 (2/5) |
| 2 | qumun main, before | 1.05 (0/5) | 1.17 (2/5) | 1.38 (2/5) | 1.40 (0/5) | 0.90 (0/5) |
| 2 | ported fix | 1.03 (1/5) | 1.19 (1/5) | 0.96 (2/5) | 1.39 (0/5) | 0.90 (1/5) |
| 2 | **fix + A + B (qumun#33)** | 1.06 (0/5) | 1.20 (2/5) | 1.02 (3/5) | 1.52 (0/5) | 0.99 (2/5) |
| 2 | fix + A + B + D | 1.08 (0/5) | 1.28 (1/5) | 1.08 (3/5) | 1.54 (0/5) | 0.95 (2/5) |
| 3 | qumun main, before | 1.04 (1/5) | 1.07 (1/5) | 2.08 (1/5) | 1.43 (0/5) | 0.94 (0/5) |
| 3 | ported fix | 1.06 (1/5) | 1.00 (3/5) | 0.93 (2/5) | 1.40 (0/5) | 0.95 (1/5) |
| 3 | **fix + A + B (qumun#33)** | 1.04 (1/5) | 0.86 (2/5) | 0.94 (4/5) | 1.50 (0/5) | 1.06 (3/5) |
| 3 | fix + A + B + E | 1.05 (1/5) | 0.66 (5/5) | 0.72 (5/5) | 1.56 (0/5) | 1.06 (4/5) |
| all 3 | qumun main, before | 1.05 (1/15) | 1.02 (4/15) | 2.08 (4/15) | 1.41 (0/15) | 0.92 (0/15) |
| all 3 | ported fix | 1.04 (3/15) | 0.98 (7/15) | 0.93 (8/15) | 1.37 (0/15) | 0.92 (3/15) |
| all 3 | **fix + A + B (qumun#33)** | 1.05 (1/15) | 0.97 (6/15) | 0.95 (10/15) | 1.53 (0/15) | 1.00 (8/15) |

### 4 vCPUs

| Session | Build | p50 | p99 | p99.9 | median wakeup delay | batch throughput |
|---|---|---:|---:|---:|---:|---:|
| 1 | qumun main, before | 1.06 (0/5) | 1.74 (0/5) | 1.68 (0/5) | 1.53 (0/5) | 0.86 (0/5) |
| 1 | ported fix | 1.03 (2/5) | 0.94 (4/5) | 0.55 (5/5) | 1.69 (0/5) | 0.91 (1/5) |
| 1 | fix + A | 0.99 (3/5) | 0.89 (4/5) | 0.55 (5/5) | 1.61 (0/5) | 0.93 (2/5) |
| 1 | **fix + A + B (qumun#33)** | 0.98 (2/5) | 0.84 (4/5) | 0.51 (5/5) | 1.84 (0/5) | 1.01 (3/5) |
| 1 | fix + A + B + C | 0.97 (2/5) | 0.91 (4/5) | 0.53 (5/5) | 1.63 (0/5) | 1.01 (2/5) |
| 1 | fix + A + B + C + D + E | 0.93 (4/5) | 0.91 (4/5) | 0.55 (5/5) | 1.15 (1/5) | 1.03 (4/5) |
| 2 | qumun main, before | 1.15 (1/5) | 2.16 (0/5) | 3.79 (0/5) | 1.78 (0/5) | 0.88 (0/5) |
| 2 | ported fix | 1.05 (2/5) | 1.00 (3/5) | 0.91 (5/5) | 1.49 (0/5) | 0.91 (1/5) |
| 2 | **fix + A + B (qumun#33)** | 1.04 (3/5) | 0.92 (4/5) | 0.81 (5/5) | 1.82 (0/5) | 1.01 (4/5) |
| 2 | fix + A + B + D | 1.09 (1/5) | 1.06 (1/5) | 0.96 (4/5) | 1.84 (0/5) | 0.92 (1/5) |
| 3 | qumun main, before | 1.11 (0/5) | 2.33 (1/5) | 4.39 (0/5) | 1.64 (0/5) | 0.90 (0/5) |
| 3 | ported fix | 1.04 (1/5) | 1.08 (1/5) | 1.04 (2/5) | 1.82 (1/5) | 0.92 (1/5) |
| 3 | **fix + A + B (qumun#33)** | 1.02 (0/5) | 1.09 (1/5) | 1.03 (3/5) | 1.88 (0/5) | 0.93 (2/5) |
| 3 | fix + A + B + E | 1.07 (0/5) | 1.13 (0/5) | 1.08 (1/5) | 1.72 (0/5) | 0.94 (0/5) |
| all 3 | qumun main, before | 1.12 (1/15) | 2.02 (1/15) | 2.86 (0/15) | 1.63 (0/15) | 0.88 (0/15) |
| all 3 | ported fix | 1.07 (5/15) | 1.03 (8/15) | 0.90 (12/15) | 1.74 (1/15) | 0.86 (3/15) |
| all 3 | **fix + A + B (qumun#33)** | 1.05 (5/15) | 0.98 (9/15) | 0.83 (13/15) | 1.88 (0/15) | 0.97 (9/15) |


## What B costs other tasks

`side-effect-4cpu` adds one interactive thread **without a priority** (same load as a
service thread, in the batch cgroup), 5 x 40 s, 4 vCPUs. *QEMU TCG emulated environment,
relative comparison only — absolute values are not bare-metal measurements.*

| Build | its p50 ms | its p99 ms | its p99.9 ms |
|---|---:|---:|---:|
| ported fix | 4.9 | 10.4 | 15.5 |
| fix + A | 5.2 | 11.3 | 15.6 |
| fix + A + B | 5.8 | 13.0 | 18.0 |

B raises its p99 by 15%, and it was higher in 5 of 5 repetitions. EEVDF is left out
because it applies the batch cgroup's low weight to this thread and Gthulhu ignores it.

## Limits

- Each p99.9 rests on 12 requests per repetition, and the three sessions disagree with
  each other by more than most of the differences between builds.
- "Policy off" was not measured again. A also applies there; B does not.
