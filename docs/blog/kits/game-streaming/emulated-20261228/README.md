# Software encoding for game streaming: emulated sessions, 28 December 2026

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

QEMU 8.2.2 (TCG), guest kernel `7.0.0-56-generic`, one guest with 3 and one with 4 vCPUs on a
4-CPU container. Gthulhu `2dfd190` with qumun `be1b396` ([Gthulhu/qumun#33](https://github.com/Gthulhu/qumun/pull/33),
not merged), kernel mode, policy priority 1 with a 5 ms slice. x264 at 480x270 and 30 frames
per second with two slice threads, one helper thread per vCPU, two batch processes per vCPU;
5 repetitions of 60 s in shuffled order. 60 of 60 runs are valid, with no ejections. The rule and the
parameters were fixed beforehand ([`plan.txt`](plan.txt)).

**Result, by frame p99 ([`comparison.txt`](comparison.txt)):**

- **Against EEVDF with Kubernetes weights: better.** p99 is 55% and 48% lower, in 5 of 5
  repetitions in both guests. Late frames fell from 6.3% and 10.6% to 0.0% and 0.1%.
- **Against `nice 19` on the helpers: better.** p99 is 20% and 29% lower, in 5 of 5
  repetitions in both guests.
- **Against `SCHED_FIFO` on the encoder threads: not better.** p99 is 11% and 20% *higher*.
  By the rule this is inconclusive with 3 vCPUs and worse with 4.
- **The price is paid by the helpers.** They got 46% and 42% less CPU work done than with
  weights, and 38% and 26% less than at `nice 19`. The batch jobs got 71% and 36% more than with
  weights, because Gthulhu ignores `cpu.weight`. `SCHED_FIFO` took next to nothing from either.

## 3 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | frame_p50_us | frame_p99_us | frame_p999_us | late_pct | helper_units_per_s | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-solo | 5 | 15,273 [13,095, 20,247] | 26,225 [21,701, 38,463] | 31,760 [26,423, 45,573] | 0.00 [0.00, 2.94] | 1,399 [1,159, 1,479] | - | - | - |
| eevdf-weighted | 5 | 20,498 [18,580, 21,035] | 44,898 [29,602, 84,900] | 65,058 [34,926, 158,745] | 6.28 [0.11, 7.83] | 1,216 [1,173, 1,341] | 855.9 [809.4, 1,061] | 100.0 [94.6, 124.0] | - |
| eevdf-nice | 5 | 12,825 [11,488, 15,799] | 25,434 [25,087, 29,555] | 37,650 [29,376, 59,242] | 0.17 [0.00, 0.67] | 1,069 [889.8, 1,108] | 1,194 [935.9, 1,353] | 139.5 [109.3, 158.0] | - |
| eevdf-fifo | 5 | 11,184 [10,626, 12,426] | 18,281 [15,179, 22,996] | 25,641 [17,859, 28,707] | 0.00 [0.00, 0.00] | 1,274 [1,152, 1,359] | 901.8 [758.8, 1,029] | 105.4 [88.7, 120.2] | - |
| gthulhu-kernel | 5 | 20,133 [17,935, 21,352] | 31,114 [28,007, 37,019] | 36,105 [33,830, 56,158] | 0.56 [0.11, 2.39] | 938.8 [871.8, 1,038] | 1,124 [988.7, 1,328] | 131.3 [115.5, 155.2] | 0.47 [0.33, 0.60] |
| gthulhu-kernel-boost | 5 | 12,063 [10,711, 12,978] | 20,311 [15,426, 23,653] | 26,278 [16,325, 33,912] | 0.00 [0.00, 0.11] | 660.7 [614.9, 711.7] | 1,468 [1,336, 1,682] | 171.5 [156.0, 196.5] | 2.78 [2.43, 3.22] |

Median of per-repetition values, [min, max].

## 4 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | frame_p50_us | frame_p99_us | frame_p999_us | late_pct | helper_units_per_s | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-solo | 5 | 16,130 [14,272, 18,504] | 30,368 [25,336, 32,561] | 35,771 [35,061, 42,637] | 0.39 [0.17, 0.89] | 1,898 [1,794, 2,020] | - | - | - |
| eevdf-weighted | 5 | 20,242 [18,205, 22,281] | 51,343 [37,477, 62,899] | 66,681 [53,443, 82,460] | 10.6 [3.11, 13.7] | 1,780 [1,670, 1,903] | 1,589 [1,332, 1,819] | 100.0 [83.8, 114.4] | - |
| eevdf-nice | 5 | 16,563 [15,056, 17,378] | 38,048 [32,137, 57,112] | 55,264 [39,320, 81,776] | 2.61 [0.89, 5.33] | 1,400 [1,362, 1,555] | 1,867 [1,762, 2,068] | 117.5 [110.8, 130.1] | - |
| eevdf-fifo | 5 | 11,759 [10,966, 12,376] | 22,447 [19,339, 26,946] | 30,038 [24,746, 35,163] | 0.00 [0.00, 0.11] | 1,853 [1,810, 1,971] | 1,598 [1,522, 1,810] | 100.6 [95.8, 113.9] | - |
| gthulhu-kernel | 5 | 19,508 [17,674, 22,612] | 31,062 [28,301, 43,788] | 39,032 [34,018, 50,662] | 0.33 [0.22, 7.00] | 1,461 [1,335, 1,614] | 1,727 [1,499, 2,084] | 108.7 [94.4, 131.2] | 0.53 [0.42, 0.60] |
| gthulhu-kernel-boost | 5 | 13,928 [12,032, 16,103] | 26,905 [22,433, 32,546] | 34,132 [26,358, 62,725] | 0.11 [0.00, 0.83] | 1,040 [920.9, 1,196] | 2,162 [1,892, 2,388] | 136.0 [119.1, 150.3] | 3.10 [2.77, 5.03] |

Median of per-repetition values, [min, max].

## Limits

- The helper threads are an assumption: they decide how much there is to gain.
- Small frames and a low rate, because the emulator is slow. A real 1080p60 encoder uses more
  threads and most of its CPU budget.
- p99 rests on 18 frames per repetition and p99.9 on about 2.

## Files

`3cpu/` and `4cpu/`: one JSON file per run, `session.json`, and the scheduler lines of the
guest's kernel log. Logs of the Gthulhu process are left out.
