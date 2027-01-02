# Game server tick loop: `cpu.weight` with the review fixes, fourth round

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

QEMU 8.2.2 (TCG), guest kernel `7.0.0-56-generic`, one guest with 3 and one with 4 vCPUs on a 4-CPU container.
[Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34) at `9516db2`, not merged, in kernel mode. 5 repetitions of 60 s in shuffled order.
90 of 90 runs are valid, with no ejections. Builds, arms, seeds and criteria were committed before the first run, in the
"Fourth round" part of [weight-plan.txt](../../weight-plan.txt).
These results replace the [second round](../emulated-20261228-cpu-weight-2) and the [first](../emulated-20261228-cpu-weight), which used code from before the review.

## Tick p99 against EEVDF

"Better" is a median at least 10% lower and at least 4 of 5 repetitions lower, in both guests. Changes are for 3 / 4 vCPUs.

| | against weights | against `nice 19` | against `SCHED_FIFO` | against the reviewed code |
|---|---:|---:|---:|---:|
| Policy | −44% / −52%: better | −6% / −4%: tie | +3% / −2%: tie | +0% / −1%: tie |
| No policy | −36% / −49%: better | +8% / +2%: tie | +17% / +5%: inconclusive | −4% / −3%: tie |

- The answers are the same as in the second round, and the review fixes made no measurable difference to p99.
- Without `cpu.weight`, the game server without a policy falls seconds behind with 4 vCPUs in 4 of 5 runs. That is what this PR fixes.

## Medians

Helper and batch work are relative to EEVDF with weights.

3 vCPUs, QEMU TCG emulated:

| | p50 | p99 | p99.9 | helper work | batch work | late ticks |
|---|---:|---:|---:|---:|---:|---:|
| EEVDF, Kubernetes weights | 6.2 ms | 15.9 ms | 21.0 ms | 100% | 100% | 1.2% |
| EEVDF, batch at `nice 19` | 4.6 ms | 9.4 ms | 15.3 ms | 71% | 131% | 0.1% |
| EEVDF, `SCHED_FIFO` | 4.5 ms | 8.7 ms | 10.5 ms | 102% | 105% | 0.0% |
| **this PR, policy** | 4.7 ms | 8.9 ms | 11.2 ms | 109% | 89% | 0.0% |
| **this PR, no policy** | 5.1 ms | 10.2 ms | 12.5 ms | 113% | 94% | 0.0% |
| reviewed code (`db1ba78`), policy | 4.7 ms | 8.9 ms | 11.5 ms | 110% | 90% | 0.0% |
| reviewed code (`db1ba78`), no policy | 5.1 ms | 10.6 ms | 14.1 ms | 113% | 94% | 0.1% |
| #33 without `cpu.weight`, policy | 4.6 ms | 8.9 ms | 10.9 ms | 77% | 125% | 0.0% |
| #33 without `cpu.weight`, no policy | 6.8 ms | 15.2 ms | 19.2 ms | 83% | 122% | 0.8% |

4 vCPUs, QEMU TCG emulated:

| | p50 | p99 | p99.9 | helper work | batch work | late ticks |
|---|---:|---:|---:|---:|---:|---:|
| EEVDF, Kubernetes weights | 7.4 ms | 28.8 ms | 52.4 ms | 100% | 100% | 8.4% |
| EEVDF, batch at `nice 19` | 5.6 ms | 14.4 ms | 20.7 ms | 81% | 116% | 0.7% |
| EEVDF, `SCHED_FIFO` | 5.7 ms | 14.1 ms | 18.9 ms | 100% | 103% | 0.5% |
| **this PR, policy** | 5.7 ms | 13.8 ms | 17.5 ms | 112% | 88% | 0.4% |
| **this PR, no policy** | 6.1 ms | 14.7 ms | 22.4 ms | 113% | 87% | 0.8% |
| reviewed code (`db1ba78`), policy | 5.6 ms | 14.0 ms | 19.0 ms | 112% | 88% | 0.5% |
| reviewed code (`db1ba78`), no policy | 6.2 ms | 15.2 ms | 23.2 ms | 111% | 84% | 0.8% |
| #33 without `cpu.weight`, policy | 5.5 ms | 12.2 ms | 16.3 ms | 75% | 137% | 0.1% |
| #33 without `cpu.weight`, no policy | 22.4 ms | 10973.0 ms | 11295.3 ms | 87% | 119% | 50.5% |

Every comparison, with repetition counts, is in [comparison.txt](comparison.txt) (all four cases). The kernel logs are `dmesg.txt` in each directory.
