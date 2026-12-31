# Software encoder: `cpu.weight` with the review fixes, fourth round

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

QEMU 8.2.2 (TCG), guest kernel `7.0.0-56-generic`, one guest with 3 and one with 4 vCPUs on a 4-CPU container.
[Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34) at `9516db2`, not merged, in kernel mode. 5 repetitions of 60 s in shuffled order.
90 of 90 runs are valid, with no ejections. Builds, arms, seeds and criteria were committed before the first run, in the
"Fourth round" part of [weight-plan.txt](../../weight-plan.txt).
These results replace the [second round](../emulated-20261228-cpu-weight-2) and the [first](../emulated-20261228-cpu-weight), which used code from before the review.

## Frame p99 against EEVDF

"Better" is a median at least 10% lower and at least 4 of 5 repetitions lower, in both guests. Changes are for 3 / 4 vCPUs.

| | against weights | against `nice 19` | against `SCHED_FIFO` | against the reviewed code |
|---|---:|---:|---:|---:|
| Policy | −51% / −59%: better | −18% / −45%: better | +19% / +1%: tie | +3% / −21%: inconclusive |
| No policy | −50% / −47%: better | −17% / −27%: inconclusive | +20% / +34%: worse | −10% / −2%: tie |

- Without a policy it is now inconclusive against `nice 19` (it was better) and worse than `SCHED_FIFO` (it was inconclusive).
- The review fixes made no difference to p99 without a policy. With one it is inconclusive: a tie with 3 vCPUs and better with 4.

## Medians

Helper and batch work are relative to EEVDF with weights.

3 vCPUs, QEMU TCG emulated:

| | p50 | p99 | p99.9 | helper work | batch work |
|---|---:|---:|---:|---:|---:|
| EEVDF, Kubernetes weights | 20.0 ms | 40.7 ms | 59.2 ms | 100% | 100% |
| EEVDF, batch at `nice 19` | 12.0 ms | 24.3 ms | 32.3 ms | 84% | 141% |
| EEVDF, `SCHED_FIFO` | 10.1 ms | 16.8 ms | 22.6 ms | 109% | 123% |
| **this PR, policy** | 11.7 ms | 20.0 ms | 26.9 ms | 107% | 90% |
| **this PR, no policy** | 11.9 ms | 20.2 ms | 27.6 ms | 116% | 102% |
| reviewed code (`db1ba78`), policy | 11.5 ms | 19.4 ms | 23.3 ms | 107% | 90% |
| reviewed code (`db1ba78`), no policy | 12.1 ms | 22.4 ms | 26.1 ms | 115% | 98% |
| #33 without `cpu.weight`, policy | 11.1 ms | 18.3 ms | 24.3 ms | 51% | 184% |
| #33 without `cpu.weight`, no policy | 17.9 ms | 29.5 ms | 34.1 ms | 77% | 145% |

4 vCPUs, QEMU TCG emulated:

| | p50 | p99 | p99.9 | helper work | batch work |
|---|---:|---:|---:|---:|---:|
| EEVDF, Kubernetes weights | 19.7 ms | 47.1 ms | 66.2 ms | 100% | 100% |
| EEVDF, batch at `nice 19` | 16.0 ms | 34.6 ms | 47.2 ms | 83% | 132% |
| EEVDF, `SCHED_FIFO` | 10.5 ms | 18.8 ms | 24.0 ms | 110% | 113% |
| **this PR, policy** | 11.5 ms | 19.1 ms | 25.9 ms | 114% | 103% |
| **this PR, no policy** | 13.3 ms | 25.2 ms | 32.8 ms | 111% | 87% |
| reviewed code (`db1ba78`), policy | 12.5 ms | 24.2 ms | 31.8 ms | 110% | 92% |
| reviewed code (`db1ba78`), no policy | 12.7 ms | 25.7 ms | 34.3 ms | 114% | 92% |
| #33 without `cpu.weight`, policy | 11.4 ms | 20.0 ms | 27.8 ms | 61% | 158% |
| #33 without `cpu.weight`, no policy | 17.8 ms | 29.0 ms | 36.1 ms | 85% | 126% |

Every comparison, with repetition counts, is in [comparison.txt](comparison.txt) (all four cases). The kernel logs are `dmesg.txt` in each directory.
