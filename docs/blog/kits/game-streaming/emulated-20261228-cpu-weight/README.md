# Software encoder: emulated sessions with `cpu.weight` support, 28 December 2026

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

> **Superseded.** The code of qumun#34 changed after review. The current results are in
> [emulated-20261231-review-fixes-34](../emulated-20261231-review-fixes-34/).

> **Measured with a defect that was fixed afterwards.** A heavy thread could take the CPU from a priority thread for a whole slice. The results for the final code are in the [second round](../emulated-20261228-cpu-weight-2).


QEMU 8.2.2 (TCG), guest kernel `7.0.0-56-generic`, one guest with 3 and one with 4 vCPUs on a
4-CPU container. Gthulhu `2dfd190` with qumun `bb5c623` ([Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34),
not merged), kernel mode, policy priority 1 with a 5 ms slice. Arms `old` (no policy) and `old-boost` are
the build before it, qumun `be1b396` ([Gthulhu/qumun#33](https://github.com/Gthulhu/qumun/pull/33)), in the same shuffled
sessions. Workload as in the [earlier sessions](../emulated-20261228).
5 repetitions of 60 s. 69 of 70 runs are valid, with no ejections. One run without a policy did not start in time (below).
The rule and the parameters were committed before the first run ([`weight-plan.txt`](../../weight-plan.txt)).

**Result, by frame p99:**

- **Without a policy, better than EEVDF with weights:** 62% (4 of 4 repetitions) and 71% (5 of 5) lower.
- **With a policy, better than weights** (71% and 75% lower) **and better than `nice 19`** (43% and 63% lower).
  **Against `SCHED_FIFO`: a tie by the rule**, 5% and 16% higher.
- **The helpers keep their share:** 103% and 108% of the work they get under EEVDF with weights, and 100% and 112%
  without a policy. With the old build and a policy it was 47% and 65%.
- **Batch jobs got 27% to 47% less work done** than under EEVDF with weights. Only part of that went to the
  helpers: the sum of both fell by 6% to 20%.
- **Against the old build with a policy: a tie**, with p99 unchanged and 11% higher.

**The run that is missing.** In repetition 3 with 3 vCPUs, Gthulhu had not attached after 30 seconds, the limit of the
kit. The same happened once in the co-location sessions. This is the slow guest, not a hang: reading
the binary and loading it took 23 to 25 s at the median and up to 29 s, with the old build as well. In both failed runs the
process took 20 s or more to print its first line. The kit now waits longer. The runs were not repeated.

## 3 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | frame_p50_us | frame_p99_us | frame_p999_us | late_pct | helper_units_per_s | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 22,675 [19,318, 30,431] | 90,337 [33,323, 222,426] | 165,757 [40,682, 242,562] | 9.39 [1.00, 42.2] | 1,195 [1,011, 1,368] | 833.9 [534.3, 1,053] | 100.0 [64.1, 126.3] | - |
| eevdf-nice | 5 | 18,803 [14,557, 19,996] | 45,158 [29,247, 61,616] | 70,585 [50,206, 111,323] | 2.61 [0.61, 6.39] | 887.8 [687.6, 1,063] | 819.8 [686.4, 1,134] | 98.3 [82.3, 136.0] | - |
| eevdf-fifo | 5 | 15,424 [11,408, 19,318] | 24,590 [19,934, 29,493] | 35,033 [25,882, 40,077] | 0.11 [0.00, 0.22] | 1,110 [833.0, 1,316] | 710.1 [367.0, 1,004] | 85.2 [44.0, 120.4] | - |
| gthulhu-kernel | 4 | 19,297 [14,231, 19,827] | 34,649 [27,171, 42,752] | 51,639 [39,215, 68,439] | 1.39 [0.28, 3.11] | 1,192 [1,176, 1,429] | 446.4 [425.9, 826.0] | 53.5 [51.1, 99.1] | 0.62 [0.47, 0.68] |
| gthulhu-kernel-boost | 5 | 16,366 [13,496, 19,704] | 25,881 [21,688, 30,246] | 33,256 [27,130, 46,566] | 0.06 [0.00, 0.33] | 1,229 [916.2, 1,363] | 588.1 [280.1, 785.1] | 70.5 [33.6, 94.2] | 4.10 [3.73, 5.98] |
| old | 5 | 25,001 [21,706, 27,668] | 212,247 [42,790, 439,716] | 276,813 [87,000, 502,552] | 16.1 [3.11, 30.0] | 776.1 [700.3, 978.7] | 805.4 [728.8, 1,153] | 96.6 [87.4, 138.2] | 0.63 [0.48, 0.82] |
| old-boost | 5 | 17,304 [12,983, 20,444] | 25,983 [20,378, 31,902] | 41,499 [32,431, 52,089] | 0.33 [0.06, 0.72] | 565.2 [419.5, 726.2] | 1,102 [705.8, 1,570] | 132.2 [84.6, 188.3] | 4.05 [2.95, 5.45] |

Median of per-repetition values, [min, max].

INVALID, excluded, report it next to the table: gthulhu-kernel rep 3: Gthulhu did not attach (exit code None); see rep3-gthulhu-kernel.gthulhu.log and dmesg

## 4 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | frame_p50_us | frame_p99_us | frame_p999_us | late_pct | helper_units_per_s | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 29,822 [25,512, 35,350] | 184,563 [160,610, 1,844,379] | 256,345 [240,971, 1,905,990] | 40.4 [30.0, 53.3] | 1,658 [1,625, 1,779] | 1,370 [1,291, 1,587] | 100.0 [94.2, 115.8] | - |
| eevdf-nice | 5 | 22,828 [22,025, 27,021] | 121,499 [65,159, 764,182] | 145,656 [98,666, 936,551] | 19.8 [11.4, 33.2] | 1,275 [1,173, 1,368] | 1,658 [1,493, 1,816] | 121.0 [108.9, 132.5] | - |
| eevdf-fifo | 5 | 17,321 [16,287, 18,840] | 39,339 [26,717, 60,915] | 52,691 [30,140, 100,148] | 2.33 [0.00, 5.67] | 1,645 [1,540, 1,772] | 1,447 [1,235, 1,579] | 105.6 [90.1, 115.2] | - |
| gthulhu-kernel | 5 | 20,364 [18,990, 21,906] | 52,647 [33,711, 55,706] | 73,553 [42,983, 97,897] | 3.83 [1.06, 15.7] | 1,862 [1,827, 1,941] | 988.0 [937.1, 1,168] | 72.1 [68.4, 85.2] | 0.80 [0.77, 0.83] |
| gthulhu-kernel-boost | 5 | 20,342 [19,531, 22,590] | 45,499 [35,195, 55,053] | 66,709 [50,132, 109,868] | 5.00 [1.61, 13.8] | 1,795 [1,739, 1,913] | 997.1 [880.7, 1,166] | 72.8 [64.3, 85.1] | 5.18 [5.08, 5.82] |
| old | 5 | 26,029 [22,585, 41,840] | 177,836 [37,361, 278,061] | 213,701 [42,401, 304,856] | 18.7 [3.56, 62.9] | 1,419 [1,292, 1,623] | 1,477 [1,282, 1,924] | 107.8 [93.5, 140.4] | 0.72 [0.60, 0.88] |
| old-boost | 5 | 18,553 [17,719, 20,202] | 40,922 [28,604, 47,468] | 51,275 [42,970, 79,740] | 3.50 [0.44, 5.67] | 1,080 [942.8, 1,176] | 2,084 [1,879, 2,176] | 152.0 [137.1, 158.8] | 4.75 [4.32, 5.17] |

Median of per-repetition values, [min, max].

## Limits

- Compare arms only within a session. The host was slower than in the earlier sessions of the same day.
- With 4 vCPUs the emulator is itself short of CPU time, which adds late timers to every arm.

## Files

`3cpu/` and `4cpu/`: one JSON file per run, `session.json`, and the scheduler lines of the guest's
kernel log. [`comparison.txt`](comparison.txt) has all comparisons.
