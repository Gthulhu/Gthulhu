# RocksDB requests next to compaction: `cpu.weight` support, second round, 28-29 December 2026

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

> **Superseded.** The code of qumun#34 changed after review. The current results are in
> [emulated-20261231-review-fixes-34](../emulated-20261231-review-fixes-34/).

**These were the results for the final code before the review.** The [first round](../emulated-20261228-cpu-weight) was measured with a
defect that this build fixes; it is published as well, and it is the one that has the build without `cpu.weight` support.

QEMU 8.2.2 (TCG), guest kernel `7.0.0-56-generic`, one guest with 3 and one with 4 vCPUs on a
4-CPU container. Gthulhu `2dfd190` with qumun `db1ba78` ([Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34),
not merged), kernel mode, policy priority 1 with a 5 ms slice. Arm `before-fix` is the build of the first round with
the policy. Workload as in the [earlier sessions](../emulated-20261228).
5 repetitions of 60 s in shuffled order. 60 of 60 runs are valid, with no ejections.
The rule and the parameters were committed before the first run ([`weight-plan.txt`](../../weight-plan.txt)).

**Result, by get p99, 3 vCPUs / 4 vCPUs:**

- **With a policy: better than EEVDF with weights** (−35% / −23%), inconclusive against `nice 19` (−31%, better, and
  +1%) and against `SCHED_FIFO` (+20%, worse, and +8%).
- **p99.9 with a policy: better than weights** (−24% / −47%) **and than `nice 19`** (−37% / −31%), a tie with
  `SCHED_FIFO` by the rule (+53% / +8%; 2 and 1 of 5 repetitions lower).
- **Without a policy: inconclusive against weights** (+2%, a tie, and −26%, better), a tie with `nice 19`.
- **Without a policy, p99.9 is a regression with 3 vCPUs: 87% higher than under EEVDF with weights,** higher in 5 of 5
  repetitions, and 139 ms in one of them. With 4 vCPUs it is 33% lower. [More below](#the-p999-without-a-policy).
- **Batch jobs pay:** −16% / −22% against weights with a policy, −22% / −4% without.
- **Compaction debt:** 9 and 4 files in level 0 at the end with a policy, 7 and 6 with weights, 9 and 10 with `nice 19`.
- **The fix makes no measurable difference** (p99.9 −11% / −1%, a tie), although the traces show its effect.

## Traces with a policy: no inversion, no long preemption

Separate traced runs, three of 30 s with 3 vCPUs ([`diagnosis/`](diagnosis)); not used as measurements.
Boosted readers were off the CPU in the middle of a request for 10 ms or more, per run:

| | [Before](../emulated-20261228#why-p999-is-bad-the-lock-holder-waits-for-a-cpu) `cpu.weight` | [First round](../emulated-20261228-cpu-weight) | This build |
|---|---:|---:|---:|
| Blocked until another thread woke them | 27, 21, 24 | 0, 0, 2 | 0, 0, 1 |
| Preempted by another thread | 0, 0, 0 | 3, 1, 6 | 0, 0, 0 |

## The p99.9 without a policy

We traced 12 more runs of 60 s without a policy, with 3 vCPUs ([`diagnosis/no-policy/`](diagnosis/no-policy)). Eleven had a
p99.9 of 8 to 19 ms, and run 5 had 32 ms, about the median of the measured session (30 ms). All 35 waits of a reader of 10 ms
or more are in [`spikes.txt`](diagnosis/no-policy/spikes.txt):

- **Mostly the Pod competes with itself.** In 20 of the 35, no batch process ran at all: flush and compaction held
  two CPUs, and both readers and the writer shared the third. So it was in the longest wait of run 5, 47 ms. All
  these threads belong to one Pod and have the same weight, so weight preemption does not apply between them, and a reader waits
  for its turn. `cpu.weight` cannot express that readers matter more than compaction. A policy can: its three traces have a single wait of 10 ms.
- **Gthulhu's own process adds to it.** In run 5, during those 47 ms, it woke up every 0.1 to 0.5 ms, took the CPU from
  the readers and the writer each time, and used 12 ms. Its thread is in another cgroup, with a larger effective weight.
  It looks like the monitor thread of the Go runtime; we have not confirmed that.
- **One spike came from the emulator.** In run 8 a reader waited 176 ms. For 109 ms of it, nothing at all was recorded on
  any CPU, not even timers that were due.

**Not explained:** the 139 ms run, and the runs of 70 and 100 ms in the first round. None of the traced runs had
a p99.9 like that. It may have been a stall like that of run 8, but nothing shows it. EEVDF was not traced
this way, so we do not know how often the same waits happen there.

## 3 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | get_p50_us | get_p99_us | get_p999_us | put_p99_us | l0_files | pending_compaction_bytes | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 3,481 [3,414, 3,945] | 9,870 [9,791, 15,485] | 15,950 [13,083, 28,882] | 18,738 [17,566, 53,943] | 7.00 [3.00, 9.00] | 32,107,844 [13,597,895, 35,485,543] | 942.8 [844.9, 1,021] | 100.0 [89.6, 108.3] | - |
| eevdf-nice | 5 | 2,995 [2,740, 3,291] | 9,370 [7,882, 14,198] | 19,358 [13,084, 28,675] | 12,103 [10,068, 28,726] | 9.00 [5.00, 12.0] | 63,550,730 [60,234,692, 75,250,090] | 1,119 [902.0, 1,167] | 118.7 [95.7, 123.8] | - |
| eevdf-fifo | 5 | 2,527 [2,477, 2,807] | 5,407 [5,064, 6,092] | 7,956 [7,138, 9,773] | 7,887 [5,176, 8,612] | 7.00 [4.00, 9.00] | 55,242,873 [46,815,827, 60,022,836] | 1,124 [897.0, 1,184] | 119.2 [95.1, 125.6] | - |
| gthulhu-kernel | 5 | 3,486 [3,263, 3,931] | 10,075 [6,863, 10,970] | 29,782 [16,014, 139,315] | 11,731 [9,931, 12,279] | 5.00 [5.00, 9.00] | 29,815,286 [25,672,185, 36,379,479] | 737.0 [541.0, 885.6] | 78.2 [57.4, 93.9] | 0.50 [0.47, 0.55] |
| gthulhu-kernel-boost | 5 | 2,839 [2,689, 3,089] | 6,463 [4,781, 7,264] | 12,164 [6,949, 14,688] | 9,382 [5,589, 10,285] | 9.00 [6.00, 9.00] | 62,205,535 [51,554,168, 65,291,670] | 796.0 [685.5, 967.5] | 84.4 [72.7, 102.6] | 3.92 [3.60, 4.38] |
| before-fix | 5 | 3,001 [2,602, 3,067] | 6,580 [4,742, 6,822] | 13,705 [6,927, 20,132] | 11,670 [7,631, 20,086] | 9.00 [8.00, 11.0] | 66,293,750 [51,500,497, 70,581,650] | 694.1 [607.2, 1,014] | 73.6 [64.4, 107.6] | 4.12 [3.28, 4.57] |

Median of per-repetition values, [min, max].

## 4 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | get_p50_us | get_p99_us | get_p999_us | put_p99_us | l0_files | pending_compaction_bytes | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 3,676 [3,190, 4,564] | 13,423 [10,978, 16,711] | 24,707 [19,869, 32,766] | 17,203 [12,920, 42,157] | 6.00 [3.00, 8.00] | 30,838,518 [17,869,419, 41,739,067] | 1,393 [1,018, 1,443] | 100.0 [73.1, 103.6] | - |
| eevdf-nice | 5 | 3,163 [2,993, 3,598] | 10,228 [9,132, 13,995] | 19,050 [13,268, 30,895] | 12,917 [8,895, 20,743] | 10.0 [5.00, 12.0] | 67,022,585 [52,473,898, 77,349,175] | 1,585 [1,276, 1,691] | 113.7 [91.6, 121.4] | - |
| eevdf-fifo | 5 | 3,166 [2,715, 3,458] | 9,605 [7,687, 10,153] | 12,114 [9,229, 16,919] | 9,085 [8,049, 9,867] | 4.00 [2.00, 7.00] | 38,504,291 [16,001,264, 44,589,947] | 1,352 [1,260, 1,636] | 97.0 [90.4, 117.4] | - |
| gthulhu-kernel | 5 | 3,409 [3,158, 4,235] | 9,961 [9,057, 12,820] | 16,449 [11,436, 32,702] | 11,473 [8,630, 12,999] | 6.00 [2.00, 8.00] | 27,112,597 [11,420,345, 32,691,055] | 1,336 [999.5, 1,437] | 95.9 [71.7, 103.1] | 0.52 [0.50, 0.77] |
| gthulhu-kernel-boost | 5 | 3,827 [3,387, 4,615] | 10,371 [8,695, 13,426] | 13,100 [11,337, 28,106] | 11,481 [9,223, 17,659] | 4.00 [3.00, 7.00] | 28,242,331 [18,461,507, 52,761,564] | 1,088 [726.6, 1,288] | 78.1 [52.2, 92.4] | 3.82 [3.53, 4.35] |
| before-fix | 5 | 3,725 [2,979, 3,840] | 10,198 [8,037, 10,724] | 13,288 [10,448, 17,546] | 10,570 [8,627, 11,260] | 7.00 [4.00, 8.00] | 30,916,437 [21,245,233, 38,816,150] | 1,191 [1,062, 1,416] | 85.5 [76.2, 101.6] | 3.87 [3.42, 4.02] |

Median of per-repetition values, [min, max].

## Limits

- Compare arms only within a session. The host was faster than in the first round.
- p99.9 rests on 12 requests per repetition.
- With 4 vCPUs the emulator is itself short of CPU time, which adds late timers to every arm.

## Files

`3cpu/` and `4cpu/`: one JSON file per run, `session.json`, and the scheduler lines of the guest's
kernel log. [`comparison.txt`](comparison.txt) has all comparisons.
