# Game server tick loop: `cpu.weight` support, second round, 28-29 December 2026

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

**Result, by tick p99, 3 vCPUs / 4 vCPUs:**

- **No collapse without a policy.** 0.03% and 0.08% of the ticks were late at the median and 0.5% in the worst
  run, against 1.8% and 6.4% under EEVDF with weights.
- **Without a policy: better than EEVDF with weights** (−40% / −51%), a tie with `nice 19` (+6% / −1%),
  inconclusive against `SCHED_FIFO` (+18%, worse, and +5%).
- **With a policy: better than weights** (−45% / −55%), a tie with `nice 19` (−1% / −9%) and with
  `SCHED_FIFO` (+9% / −4%). The p99.9 is 31% and 23% higher than that of `SCHED_FIFO`.
- **The helpers keep their share:** 105% and 113% of the work they get under EEVDF with weights, and 111% and
  114% without a policy.
- **Batch jobs pay for it:** −19% / −9% against weights with a policy, −14% / −7% without. Helpers and batch
  together did 0.94 to 1.05 times the work.
- **The fix makes no measurable difference here** (+4% / −7%, a tie).

## 3 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | tick_p50_us | tick_p99_us | tick_p999_us | overrun_pct | start_p99_us | helper_units_per_s | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 6,915 [6,602, 7,085] | 17,286 [16,600, 18,401] | 21,971 [19,556, 23,787] | 1.78 [1.24, 2.94] | 2,534 [2,331, 3,382] | 1,360 [1,333, 1,391] | 1,114 [992.7, 1,154] | 100.0 [89.1, 103.7] | - |
| eevdf-nice | 5 | 5,029 [4,817, 5,286] | 9,701 [8,965, 11,545] | 12,121 [9,904, 18,091] | 0.03 [0.00, 0.33] | 964.2 [649.4, 1,426] | 914.7 [896.7, 960.2] | 1,494 [1,404, 1,605] | 134.2 [126.1, 144.1] | - |
| eevdf-fifo | 5 | 4,691 [4,634, 4,800] | 8,772 [8,701, 9,139] | 9,755 [9,698, 10,889] | 0.00 [0.00, 0.01] | 650.1 [619.8, 703.1] | 1,365 [1,323, 1,369] | 1,146 [1,085, 1,175] | 102.9 [97.4, 105.6] | - |
| gthulhu-kernel | 5 | 5,431 [5,405, 5,824] | 10,304 [10,251, 12,750] | 13,576 [13,100, 19,474] | 0.03 [0.03, 0.35] | 4,244 [4,197, 4,606] | 1,512 [1,430, 1,514] | 960.7 [836.6, 961.5] | 86.3 [75.1, 86.3] | 0.50 [0.45, 0.57] |
| gthulhu-kernel-boost | 5 | 5,074 [4,936, 5,580] | 9,590 [9,125, 12,545] | 12,730 [10,021, 23,052] | 0.03 [0.00, 0.36] | 1,069 [994.1, 1,738] | 1,429 [1,322, 1,456] | 906.2 [711.2, 954.9] | 81.4 [63.9, 85.8] | 3.45 [3.25, 4.13] |
| before-fix | 5 | 4,998 [4,929, 5,052] | 9,217 [8,955, 9,631] | 11,893 [9,800, 14,637] | 0.01 [0.00, 0.08] | 1,047 [992.4, 1,120] | 1,434 [1,432, 1,453] | 929.9 [899.1, 962.7] | 83.5 [80.7, 86.5] | 3.37 [3.25, 3.55] |

Median of per-repetition values, [min, max].

## 4 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | tick_p50_us | tick_p99_us | tick_p999_us | overrun_pct | start_p99_us | helper_units_per_s | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 7,538 [6,960, 8,201] | 25,827 [20,268, 45,056] | 40,935 [28,663, 91,903] | 6.37 [4.25, 15.9] | 10,469 [6,622, 29,434] | 1,759 [1,596, 1,817] | 1,496 [1,284, 1,622] | 100.0 [85.9, 108.4] | - |
| eevdf-nice | 5 | 5,701 [5,443, 5,787] | 12,774 [12,216, 15,368] | 17,770 [16,080, 29,358] | 0.21 [0.13, 0.94] | 5,616 [5,247, 6,036] | 1,481 [1,422, 1,491] | 1,863 [1,838, 1,928] | 124.5 [122.8, 128.9] | - |
| eevdf-fifo | 5 | 5,565 [5,060, 6,262] | 12,029 [10,775, 16,534] | 15,231 [12,892, 22,428] | 0.05 [0.00, 1.48] | 5,307 [5,236, 5,595] | 1,816 [1,571, 1,876] | 1,620 [1,278, 1,734] | 108.3 [85.4, 115.9] | - |
| gthulhu-kernel | 5 | 5,890 [5,866, 6,213] | 12,645 [12,258, 14,267] | 15,519 [14,844, 19,689] | 0.08 [0.05, 0.52] | 5,998 [5,944, 6,581] | 2,007 [1,941, 2,010] | 1,397 [1,281, 1,420] | 93.4 [85.6, 94.9] | 0.57 [0.53, 0.63] |
| gthulhu-kernel-boost | 5 | 5,437 [5,384, 5,917] | 11,610 [11,382, 14,844] | 18,795 [13,988, 20,797] | 0.10 [0.04, 0.56] | 5,732 [5,526, 5,818] | 1,994 [1,850, 2,014] | 1,357 [1,130, 1,444] | 90.7 [75.5, 96.5] | 3.70 [3.27, 3.85] |
| before-fix | 5 | 5,537 [5,405, 6,079] | 12,457 [11,447, 16,063] | 16,630 [13,388, 23,081] | 0.16 [0.00, 1.25] | 5,726 [5,658, 6,026] | 1,967 [1,828, 2,003] | 1,330 [1,050, 1,405] | 88.9 [70.2, 93.9] | 3.75 [3.48, 6.67] |

Median of per-repetition values, [min, max].

## Limits

- Compare arms only within a session. The host was faster than in the first round.
- With 4 vCPUs the emulator is itself short of CPU time, which adds late timers to every arm.

## Files

`3cpu/` and `4cpu/`: one JSON file per run, `session.json`, and the scheduler lines of the guest's
kernel log. [`comparison.txt`](comparison.txt) has all comparisons.
