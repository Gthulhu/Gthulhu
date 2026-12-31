# RocksDB requests next to compaction: emulated sessions with `cpu.weight` support, 28 December 2026

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

> **Superseded.** The code of qumun#34 changed after review. The current results are in
> [emulated-20261231-review-fixes-34](../emulated-20261231-review-fixes-34/).

> **Measured with a defect that was fixed afterwards.** A heavy thread could take the CPU from a priority thread for a whole slice. The results for the final code are in the [second round](../emulated-20261228-cpu-weight-2).

QEMU 8.2.2 (TCG), guest kernel `7.0.0-56-generic`, one guest with 3 and one with 4 vCPUs on a
4-CPU container. Gthulhu `2dfd190` with qumun `bb5c623` ([Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34),
not merged), kernel mode, policy priority 1 with a 5 ms slice. Arms `old` (no policy) and `old-boost` are
the build before it, qumun `be1b396` ([Gthulhu/qumun#33](https://github.com/Gthulhu/qumun/pull/33)), in the same shuffled
sessions. Workload as in the [earlier sessions](../emulated-20261228).
5 repetitions of 60 s. 70 of 70 runs are valid, with no ejections.
The rule and the parameters were committed before the first run ([`weight-plan.txt`](../../weight-plan.txt)).

**Result, by get p99, 3 vCPUs / 4 vCPUs:**

- **Without a policy: better than EEVDF with weights** (−25% / −23%), a tie with `nice 19`, worse than `SCHED_FIFO`.
- **With a policy: better than weights** (−56% / −29%) **and than `nice 19`** (−47% / −12%), inconclusive
  against `SCHED_FIFO` (+2%, a tie, and +10%, worse).
- **The bad p99.9 is gone.** With a policy it is 75% and 61% lower than with the old build, 61% and 53% lower than
  under EEVDF with weights, and a tie with `SCHED_FIFO` (+17% / +3%).
- **Compaction keeps up better:** 9 and 6 files in level 0 at the end, against 20 and 19 with the old build
  and 5 and 4 with weights.
- **Without a policy, two runs had a p99.9 of 70 and 100 ms.** No run of EEVDF with weights had that in this round.
- Batch throughput against weights: +6% / −7% with a policy, −24% / −5% without.

## Traces: the inversion is gone, and a new defect

Separate traced runs of this build with a policy, three of 30 s with 3 vCPUs ([`diagnosis/`](diagnosis)); not used as measurements.
Boosted readers were off the CPU in the middle of a request for 10 ms or more, per run:

| | [Before](../emulated-20261228#why-p999-is-bad-the-lock-holder-waits-for-a-cpu) `cpu.weight` | This build |
|---|---:|---:|
| Blocked until another thread woke them | 27, 21, 24 | 0, 0, 2 |
| Preempted by another thread | 0, 0, 0 | 3, 1, 6 |

The second row is a defect: a compaction thread, heavy because of its Pod's weight, took the CPU from a priority thread
for a whole slice. It is fixed in qumun `db1ba78`, and the second round has the fixed build.

## 3 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | get_p50_us | get_p99_us | get_p999_us | put_p99_us | l0_files | pending_compaction_bytes | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 3,690 [3,451, 4,280] | 13,540 [12,454, 19,923] | 30,612 [24,003, 40,930] | 52,608 [21,825, 55,880] | 5.00 [2.00, 9.00] | 31,862,456 [16,537,074, 38,394,017] | 826.5 [719.6, 892.3] | 100.0 [87.1, 108.0] | - |
| eevdf-nice | 5 | 3,128 [2,645, 4,039] | 11,124 [8,125, 27,076] | 20,116 [16,430, 60,642] | 19,241 [11,965, 45,058] | 8.00 [5.00, 12.0] | 69,854,856 [56,745,790, 74,872,636] | 965.6 [611.5, 1,256] | 116.8 [74.0, 151.9] | - |
| eevdf-fifo | 5 | 2,650 [2,484, 3,320] | 5,809 [5,272, 7,287] | 10,291 [6,725, 11,964] | 7,993 [7,649, 10,095] | 8.00 [5.00, 10.0] | 56,794,353 [53,122,896, 64,086,323] | 933.5 [504.7, 1,048] | 112.9 [61.1, 126.8] | - |
| gthulhu-kernel | 5 | 3,638 [3,168, 3,884] | 10,199 [9,020, 17,503] | 26,069 [20,757, 70,218] | 13,631 [12,848, 27,037] | 4.00 [3.00, 8.00] | 27,626,211 [17,667,130, 34,357,857] | 632.2 [541.3, 842.7] | 76.5 [65.5, 102.0] | 0.52 [0.45, 0.72] |
| gthulhu-kernel-boost | 5 | 2,694 [2,640, 3,190] | 5,905 [5,546, 7,438] | 11,989 [8,027, 23,830] | 17,058 [12,239, 21,564] | 9.00 [7.00, 11.0] | 57,579,305 [54,211,979, 68,168,412] | 879.3 [593.4, 895.9] | 106.4 [71.8, 108.4] | 3.65 [3.52, 4.47] |
| old | 5 | 3,881 [3,668, 4,760] | 12,071 [10,890, 839,186] | 21,347 [18,192, 934,329] | 853,658 [13,084, 9,754,689] | 21.0 [18.0, 22.0] | 97,649,071 [91,990,693, 102,118,067] | 1,437 [1,269, 1,527] | 173.9 [153.5, 184.7] | 0.57 [0.45, 0.68] |
| old-boost | 5 | 2,858 [2,778, 3,629] | 18,256 [11,529, 30,267] | 46,992 [30,061, 51,846] | 883,734 [8,577, 8,461,792] | 20.0 [11.0, 28.0] | 97,651,808 [83,116,419, 105,082,477] | 1,250 [1,052, 1,418] | 151.2 [127.2, 171.5] | 3.77 [3.15, 4.48] |

Median of per-repetition values, [min, max].

OVERLOADED, included; percentiles are lower bounds: old rep 3: writer overloaded: 8020 of 9000 write batches ran

OVERLOADED, included; percentiles are lower bounds: old rep 4: writer overloaded: 7979 of 9000 write batches ran

OVERLOADED, included; percentiles are lower bounds: old-boost rep 4: writer overloaded: 8028 of 9000 write batches ran

## 4 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | get_p50_us | get_p99_us | get_p999_us | put_p99_us | l0_files | pending_compaction_bytes | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 3,988 [3,700, 4,452] | 13,622 [12,726, 21,421] | 32,006 [20,612, 56,895] | 16,841 [12,959, 25,075] | 4.00 [3.00, 7.00] | 28,868,529 [14,175,659, 32,991,901] | 1,677 [1,366, 1,796] | 100.0 [81.4, 107.1] | - |
| eevdf-nice | 5 | 3,306 [3,113, 3,638] | 10,990 [10,215, 13,605] | 20,520 [14,554, 30,229] | 14,399 [10,465, 14,673] | 9.00 [6.00, 10.0] | 63,906,096 [62,157,755, 66,677,975] | 1,896 [1,805, 2,061] | 113.1 [107.6, 122.9] | - |
| eevdf-fifo | 5 | 3,192 [2,924, 3,826] | 8,777 [8,606, 11,455] | 14,473 [11,083, 23,265] | 9,414 [8,557, 11,066] | 8.00 [3.00, 9.00] | 40,726,971 [15,749,046, 45,761,319] | 1,923 [1,466, 2,000] | 114.7 [87.4, 119.3] | - |
| gthulhu-kernel | 5 | 3,657 [3,316, 4,148] | 10,435 [9,636, 14,010] | 16,642 [12,812, 99,559] | 9,785 [9,281, 15,304] | 5.00 [3.00, 8.00] | 23,238,562 [11,657,345, 33,347,958] | 1,587 [1,270, 1,736] | 94.7 [75.7, 103.5] | 0.62 [0.55, 0.73] |
| gthulhu-kernel-boost | 5 | 3,574 [3,302, 3,978] | 9,692 [9,182, 11,030] | 14,910 [12,443, 37,982] | 9,553 [8,945, 12,009] | 6.00 [3.00, 8.00] | 27,429,854 [13,013,811, 34,592,646] | 1,565 [1,258, 1,782] | 93.4 [75.0, 106.3] | 3.90 [3.55, 4.20] |
| old | 5 | 4,430 [4,232, 4,753] | 13,542 [13,362, 18,618] | 20,935 [19,095, 75,670] | 14,772 [12,676, 79,442] | 18.0 [14.0, 19.0] | 93,748,114 [90,796,833, 96,880,504] | 2,151 [1,989, 2,214] | 128.3 [118.6, 132.0] | 0.53 [0.50, 0.58] |
| old-boost | 5 | 3,386 [3,207, 4,055] | 11,325 [10,576, 15,091] | 38,295 [30,696, 41,715] | 10,184 [9,142, 23,844] | 19.0 [13.0, 24.0] | 96,869,804 [86,410,350, 104,506,799] | 2,236 [1,790, 2,442] | 133.3 [106.7, 145.6] | 3.45 [3.18, 4.50] |

Median of per-repetition values, [min, max].

## Limits

- Compare arms only within a session. The host was slower than in the earlier sessions of the same day.
- p99.9 rests on 12 requests per repetition.
- With 4 vCPUs the emulator is itself short of CPU time, which adds late timers to every arm.

## Files

`3cpu/` and `4cpu/`: one JSON file per run, `session.json`, and the scheduler lines of the guest's
kernel log. [`comparison.txt`](comparison.txt) has all comparisons.
