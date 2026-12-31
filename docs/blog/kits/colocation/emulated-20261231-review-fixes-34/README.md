# Batch jobs next to a service: `cpu.weight` with the review fixes, fourth round

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

QEMU 8.2.2 (TCG), guest kernel `7.0.0-56-generic`, one guest with 3 and one with 4 vCPUs on a 4-CPU container.
[Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34) at `9516db2`, not merged, in kernel mode. 5 repetitions of 60 s in shuffled order.
70 of 70 runs are valid, with no ejections. Builds, arms, seeds and criteria were committed before the first run, in the
"Fourth round" part of [weight-plan.txt](../../weight-plan.txt).
These results replace the [second round](../emulated-20261228-cpu-weight-2) and the [first](../emulated-20261228-cpu-weight), which used code from before the review.

## Request p99 against EEVDF

"Better" is a median at least 10% lower and at least 4 of 5 repetitions lower, in both guests. Changes are for 3 / 4 vCPUs.

| | against weights | against the reviewed code |
|---|---:|---:|
| Policy | +21% / +12%: inconclusive | +24% / +6%: tie |
| No policy | −12% / +12%: tie | −26% / −7%: inconclusive |

- With a policy it is worse than EEVDF with 3 vCPUs and a tie with 4 (it was a tie in both). Against the reviewed code in the same session it is a tie, 24% and 6% higher.
- p50 is 6% / 28% higher than under EEVDF, with and without a policy.

## Medians

Helper and batch work are relative to EEVDF with weights.

3 vCPUs, QEMU TCG emulated:

| | p50 | p99 | p99.9 | batch work |
|---|---:|---:|---:|---:|
| EEVDF, Kubernetes weights | 2.4 ms | 4.4 ms | 6.0 ms | 100% |
| **this PR, policy** | 2.5 ms | 5.3 ms | 6.7 ms | 92% |
| **this PR, no policy** | 2.5 ms | 3.8 ms | 6.1 ms | 101% |
| reviewed code (`db1ba78`), policy | 2.5 ms | 4.3 ms | 5.5 ms | 96% |
| reviewed code (`db1ba78`), no policy | 2.6 ms | 5.2 ms | 6.1 ms | 95% |
| #33 without `cpu.weight`, policy | 2.5 ms | 4.5 ms | 6.6 ms | 101% |
| #33 without `cpu.weight`, no policy | 4.2 ms | 10.0 ms | 14.6 ms | 102% |

4 vCPUs, QEMU TCG emulated:

| | p50 | p99 | p99.9 | batch work |
|---|---:|---:|---:|---:|
| EEVDF, Kubernetes weights | 3.1 ms | 9.5 ms | 15.0 ms | 100% |
| **this PR, policy** | 3.9 ms | 10.6 ms | 13.8 ms | 86% |
| **this PR, no policy** | 3.9 ms | 10.6 ms | 19.8 ms | 90% |
| reviewed code (`db1ba78`), policy | 3.7 ms | 10.0 ms | 13.8 ms | 91% |
| reviewed code (`db1ba78`), no policy | 4.2 ms | 11.4 ms | 18.0 ms | 84% |
| #33 without `cpu.weight`, policy | 3.9 ms | 10.5 ms | 14.9 ms | 88% |
| #33 without `cpu.weight`, no policy | 5.4 ms | 15.1 ms | 19.7 ms | 86% |

Every comparison, with repetition counts, is in [comparison.txt](comparison.txt) (all four cases). The kernel logs are `dmesg.txt` in each directory.
