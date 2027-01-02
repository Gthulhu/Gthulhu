# RocksDB requests next to compaction: `cpu.weight` with the review fixes, fourth round

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

QEMU 8.2.2 (TCG), guest kernel `7.0.0-56-generic`, one guest with 3 and one with 4 vCPUs on a 4-CPU container.
[Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34) at `9516db2`, not merged, in kernel mode. 5 repetitions of 60 s in shuffled order.
90 of 90 runs are valid, with no ejections. Builds, arms, seeds and criteria were committed before the first run, in the
"Fourth round" part of [weight-plan.txt](../../weight-plan.txt).
These results replace the [second round](../emulated-20261228-cpu-weight-2) and the [first](../emulated-20261228-cpu-weight), which used code from before the review.

## Get p99 against EEVDF

"Better" is a median at least 10% lower and at least 4 of 5 repetitions lower, in both guests. Changes are for 3 / 4 vCPUs.

| | against weights | against `nice 19` | against `SCHED_FIFO` | against the reviewed code |
|---|---:|---:|---:|---:|
| Policy | −50% / −34%: better | −32% / −5%: inconclusive | +28% / +10%: worse | +14% / +1%: inconclusive |
| No policy | −49% / −35%: better | −30% / −7%: inconclusive | +31% / +8%: inconclusive | −23% / −2%: tie |

- Without a policy it is now better than EEVDF with weights on p99 (it was inconclusive). The review fixes are not the proven cause: against the reviewed code in the same session it is a tie.
- p99.9 without a policy is lower in 3 of 5 repetitions with 3 vCPUs and in 5 of 5 with 4. In the second round it was 87% higher with 3 vCPUs. It still varies much from run to run: 10 to 42 ms with 3 vCPUs. The reviewed code had one run at 150 ms.
- With a policy it is worse than `SCHED_FIFO` (it was inconclusive).

## Medians

Helper and batch work are relative to EEVDF with weights.

3 vCPUs, QEMU TCG emulated:

| | p50 | p99 | p99.9 | batch work | L0 files at the end |
|---|---:|---:|---:|---:|---:|
| EEVDF, Kubernetes weights | 3.2 ms | 12.8 ms | 23.1 ms | 100% | 5 |
| EEVDF, batch at `nice 19` | 2.6 ms | 9.4 ms | 16.7 ms | 135% | 9 |
| EEVDF, `SCHED_FIFO` | 2.3 ms | 5.0 ms | 8.3 ms | 140% | 7 |
| **this PR, policy** | 2.7 ms | 6.4 ms | 9.7 ms | 87% | 9 |
| **this PR, no policy** | 2.9 ms | 6.6 ms | 15.3 ms | 111% | 5 |
| reviewed code (`db1ba78`), policy | 2.5 ms | 5.7 ms | 8.8 ms | 111% | 7 |
| reviewed code (`db1ba78`), no policy | 3.2 ms | 8.6 ms | 14.5 ms | 85% | 4 |
| #33 without `cpu.weight`, policy | 2.4 ms | 6.5 ms | 27.1 ms | 179% | 17 |
| #33 without `cpu.weight`, no policy | 3.5 ms | 10.0 ms | 16.8 ms | 169% | 17 |

4 vCPUs, QEMU TCG emulated:

| | p50 | p99 | p99.9 | batch work | L0 files at the end |
|---|---:|---:|---:|---:|---:|
| EEVDF, Kubernetes weights | 3.2 ms | 13.9 ms | 22.6 ms | 100% | 5 |
| EEVDF, batch at `nice 19` | 2.9 ms | 9.7 ms | 15.9 ms | 117% | 8 |
| EEVDF, `SCHED_FIFO` | 2.8 ms | 8.4 ms | 12.0 ms | 110% | 7 |
| **this PR, policy** | 3.1 ms | 9.2 ms | 16.7 ms | 92% | 6 |
| **this PR, no policy** | 3.2 ms | 9.0 ms | 12.1 ms | 100% | 6 |
| reviewed code (`db1ba78`), policy | 3.2 ms | 9.1 ms | 13.2 ms | 95% | 4 |
| reviewed code (`db1ba78`), no policy | 3.2 ms | 9.3 ms | 12.6 ms | 99% | 5 |
| #33 without `cpu.weight`, policy | 2.9 ms | 9.4 ms | 29.4 ms | 132% | 17 |
| #33 without `cpu.weight`, no policy | 3.6 ms | 12.2 ms | 18.2 ms | 127% | 16 |

Every comparison, with repetition counts, is in [comparison.txt](comparison.txt) (all four cases). The kernel logs are `dmesg.txt` in each directory.
