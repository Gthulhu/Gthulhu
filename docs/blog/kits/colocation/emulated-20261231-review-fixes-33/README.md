# Fourth round: qumun#33 with the review fixes

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

QEMU 8.2.2 (TCG), guest kernel `7.0.0-56-generic`, 3 and 4 vCPUs on a 4-CPU container.
Builds, arms, seeds and the criterion were committed before the first run, in the
"Fourth round" part of [weight-plan.txt](../../weight-plan.txt). 175 of 175 runs are valid
(150 in three sessions per guest, 25 for the side effect), and the scheduler was never ejected.
These sessions replace the `be1b396` results in
[emulated-20261227-improvements](../emulated-20261227-improvements/).

**Answer: still no win.** A win needs a median p99.9 at least 10% below EEVDF's and at
least 4 of 5 repetitions lower, in both guests. All three sessions miss it.

| p99.9 against EEVDF | Session 1 | Session 2 | Session 3 |
|---|---:|---:|---:|
| 3 vCPUs | 1.21 (3/5) | 1.00 (2/5) | 1.10 (3/5) |
| 4 vCPUs | 1.00 (3/5) | 0.72 (5/5) | 0.89 (4/5) |
| Criterion | missed | missed | missed |

All cells are ratios of medians, then the repetitions that were better. Below 1 is better
for latency, above 1 for throughput.

## Against EEVDF, all 15 repetitions

| Guest | Build | p50 | p99 | p99.9 | median wakeup delay | batch throughput |
|---|---|---:|---:|---:|---:|---:|
| 3 vCPUs | `main` | 1.04 (3/15) | 1.15 (6/15) | 1.20 (4/15) | 1.42 (0/15) | 0.95 (2/15) |
| 3 vCPUs | ported fix | 1.04 (2/15) | 1.03 (7/15) | 1.02 (10/15) | 1.41 (0/15) | 0.95 (2/15) |
| 3 vCPUs | reviewed code (`be1b396`) | 1.04 (0/15) | 1.10 (7/15) | 1.10 (8/15) | 1.51 (0/15) | 0.97 (3/15) |
| 3 vCPUs | **this PR (`72b2da1`)** | 1.03 (2/15) | 1.12 (6/15) | 1.08 (8/15) | 1.47 (0/15) | 0.99 (5/15) |
| 4 vCPUs | `main` | 1.09 (3/15) | 1.55 (2/15) | 2.55 (0/15) | 1.62 (0/15) | 0.98 (1/15) |
| 4 vCPUs | ported fix | 1.02 (3/15) | 0.95 (8/15) | 0.94 (9/15) | 1.58 (0/15) | 0.97 (2/15) |
| 4 vCPUs | reviewed code (`be1b396`) | 1.01 (5/15) | 0.94 (8/15) | 0.90 (11/15) | 1.57 (0/15) | 1.02 (10/15) |
| 4 vCPUs | **this PR (`72b2da1`)** | 1.00 (5/15) | 0.93 (9/15) | 0.89 (12/15) | 1.57 (0/15) | 1.02 (9/15) |

- **The review fixes changed nothing we can measure.** p99.9 against the reviewed code is 0.98 (8/15) with
  3 vCPUs and 0.99 (7/15) with 4.
- **With 3 vCPUs it is behind EEVDF** on p99 and p99.9 in this round. The earlier sessions had 0.97 and 0.95.
- **The gain over `main` is clear only with 4 vCPUs:** p99.9 is 0.35 times that of `main` (15/15). With 3 it is
  0.90 (11/15), because `main` itself was 1.20 times EEVDF here and 2.08 times before.

## Side effect

| Thread without a priority, 4 vCPUs, 5 repetitions | p50 | p99 | p99.9 |
|---|---:|---:|---:|
| against the ported fix | 1.15 (0/5) | 1.10 (0/5) | 1.12 (1/5) |
| against the reviewed code | 0.99 (4/5) | 0.92 (3/5) | 0.96 (3/5) |

## Each session

### Session 1

| Guest | Build | p50 | p99 | p99.9 | median wakeup delay | batch throughput |
|---|---|---:|---:|---:|---:|---:|
| 3 vCPUs | `main` | 1.02 (0/5) | 1.15 (2/5) | 1.05 (2/5) | 1.61 (0/5) | 0.95 (0/5) |
| 3 vCPUs | ported fix | 1.04 (0/5) | 1.03 (1/5) | 1.06 (2/5) | 1.50 (0/5) | 0.95 (0/5) |
| 3 vCPUs | reviewed code (`be1b396`) | 1.04 (0/5) | 1.10 (2/5) | 1.27 (2/5) | 1.65 (0/5) | 0.97 (1/5) |
| 3 vCPUs | **this PR (`72b2da1`)** | 1.04 (0/5) | 1.12 (2/5) | 1.21 (3/5) | 1.58 (0/5) | 0.98 (1/5) |
| 4 vCPUs | `main` | 1.10 (0/5) | 1.20 (1/5) | 2.31 (0/5) | 1.71 (0/5) | 0.95 (0/5) |
| 4 vCPUs | ported fix | 1.06 (0/5) | 1.03 (1/5) | 1.04 (1/5) | 1.60 (0/5) | 0.97 (0/5) |
| 4 vCPUs | reviewed code (`be1b396`) | 1.05 (1/5) | 1.03 (1/5) | 1.01 (2/5) | 1.48 (0/5) | 1.01 (3/5) |
| 4 vCPUs | **this PR (`72b2da1`)** | 1.05 (0/5) | 1.01 (2/5) | 1.00 (3/5) | 1.55 (0/5) | 1.01 (3/5) |

### Session 2

| Guest | Build | p50 | p99 | p99.9 | median wakeup delay | batch throughput |
|---|---|---:|---:|---:|---:|---:|
| 3 vCPUs | `main` | 1.00 (3/5) | 0.96 (3/5) | 1.50 (0/5) | 1.30 (0/5) | 0.96 (1/5) |
| 3 vCPUs | ported fix | 1.01 (1/5) | 0.90 (3/5) | 0.97 (4/5) | 1.37 (0/5) | 0.97 (1/5) |
| 3 vCPUs | reviewed code (`be1b396`) | 1.03 (0/5) | 0.90 (3/5) | 1.02 (3/5) | 1.35 (0/5) | 0.98 (1/5) |
| 3 vCPUs | **this PR (`72b2da1`)** | 1.04 (2/5) | 1.04 (3/5) | 1.00 (2/5) | 1.44 (0/5) | 0.99 (4/5) |
| 4 vCPUs | `main` | 1.13 (1/5) | 2.06 (0/5) | 2.45 (0/5) | 1.53 (0/5) | 0.97 (1/5) |
| 4 vCPUs | ported fix | 1.03 (0/5) | 0.98 (3/5) | 0.69 (5/5) | 1.67 (0/5) | 0.95 (2/5) |
| 4 vCPUs | reviewed code (`be1b396`) | 1.02 (1/5) | 0.96 (4/5) | 0.69 (5/5) | 1.57 (0/5) | 1.00 (3/5) |
| 4 vCPUs | **this PR (`72b2da1`)** | 1.03 (1/5) | 0.98 (4/5) | 0.72 (5/5) | 1.69 (0/5) | 0.99 (3/5) |

### Session 3

| Guest | Build | p50 | p99 | p99.9 | median wakeup delay | batch throughput |
|---|---|---:|---:|---:|---:|---:|
| 3 vCPUs | `main` | 1.05 (0/5) | 1.13 (1/5) | 1.21 (2/5) | 1.37 (0/5) | 0.92 (1/5) |
| 3 vCPUs | ported fix | 1.04 (1/5) | 1.01 (3/5) | 0.96 (4/5) | 1.36 (0/5) | 0.93 (1/5) |
| 3 vCPUs | reviewed code (`be1b396`) | 1.06 (0/5) | 1.20 (2/5) | 0.98 (3/5) | 1.45 (0/5) | 0.94 (1/5) |
| 3 vCPUs | **this PR (`72b2da1`)** | 1.05 (0/5) | 1.26 (1/5) | 1.10 (3/5) | 1.40 (0/5) | 0.98 (0/5) |
| 4 vCPUs | `main` | 1.09 (2/5) | 1.03 (1/5) | 2.55 (0/5) | 1.52 (0/5) | 0.98 (0/5) |
| 4 vCPUs | ported fix | 1.03 (3/5) | 0.95 (4/5) | 0.94 (3/5) | 1.63 (0/5) | 0.96 (0/5) |
| 4 vCPUs | reviewed code (`be1b396`) | 1.02 (3/5) | 0.95 (3/5) | 0.90 (4/5) | 1.66 (0/5) | 1.03 (4/5) |
| 4 vCPUs | **this PR (`72b2da1`)** | 0.99 (4/5) | 0.90 (3/5) | 0.89 (4/5) | 1.56 (0/5) | 1.03 (3/5) |

[comparison.txt](comparison.txt) has the output of `common/r4crit.py 33`.
