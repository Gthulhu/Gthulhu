# RocksDB requests next to compaction: emulated sessions, 28 December 2026

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

QEMU 8.2.2 (TCG), guest kernel `7.0.0-56-generic`, one guest with 3 and one with 4 vCPUs on a
4-CPU container. Gthulhu `2dfd190` with qumun `be1b396` ([Gthulhu/qumun#33](https://github.com/Gthulhu/qumun/pull/33),
not merged), kernel mode, policy priority 1 with a 5 ms slice for the readers and the writer.
RocksDB 8.9.1; two readers with a request of 4 lookups every 10 ms, 1500 updates per second, one
compaction thread per vCPU, two batch processes per vCPU; 5 repetitions of 60 s in shuffled order.
90 of 90 runs are valid, with no ejections. The rule and the parameters were fixed beforehand
([`plan.txt`](plan.txt)).

**One session was repeated.** Unit tests ran on the host during the first minutes of the 3-vCPU
session. This was noticed and the repeat decided before any result was seen ([`repeat.txt`](repeat.txt)).
The repeat counts; the disturbed session is below as well.

**Result, by get p99 ([`comparison.txt`](comparison.txt)):**

- **Against EEVDF with Kubernetes weights: better.** p99 is 38% and 28% lower, in 5 of 5
  repetitions in both guests; write p99 is 58% and 42% lower.
- **Against `nice 19` on compaction, RocksDB's own remedy: inconclusive.** p99 is 31% lower with
  3 vCPUs (better by the rule) and 9% lower with 4 (a tie).
- **Against `SCHED_FIFO` on the request threads: not better.** A tie with 3 vCPUs (+1%), worse with 4
  (+14%). With the disturbed session instead of its repeat, worse in both.
- **p99.9 is bad.** About 28 ms in both guests: 2.2 and 1.4 times that of `nice 19`, 3.8 and 2.4 times
  that of `SCHED_FIFO`. The cause is below.
- **Part of the latency is borrowed from compaction.** At the end of a run, 18 and 17 files were
  waiting in level 0, against 3 and 5 with weights and 8 and 9 with `nice 19`. RocksDB slows
  writes down at 20. Batch jobs got 53% and 38% more work done than with weights.

## Why p99.9 is bad: the lock holder waits for a CPU

Separate traced runs, three per arm of 30 s with 3 vCPUs ([`diagnosis/`](diagnosis)); not used as
measurements. They record why a reader stops in the middle of a request:

| | Gthulhu, boosted | EEVDF, `SCHED_FIFO` |
|---|---:|---:|
| Blocked for 10 ms or more until another thread woke it, per run | 27, 21, 24 | 1, 1, 2 |

A run has about 8,000 requests with warm-up, so this is about 0.3% of them, enough to set p99.9. In most of
these the thread that finally woke the reader belonged to RocksDB (flush or compaction) and had
itself been *waiting for a CPU* for 11 to 25 ms on average. This is priority inversion: the boosted
reader needs something, presumably a lock, that is held by a thread without a boost, and that thread queues
behind batch jobs. In most other cases a reader waited for the other reader, which was itself blocked.

Kubernetes weights avoid this, because under EEVDF the whole Pod outweighs the batch jobs, lock holder included.
Under Gthulhu a thread without a policy competes with batch jobs as an equal. Two remedies are
**untested**: a second policy that also boosts the flush and compaction threads, at a weaker
level; and support for `cpu.weight` in Gthulhu.

## 3 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | get_p50_us | get_p99_us | get_p999_us | put_p99_us | l0_files | pending_compaction_bytes | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-solo | 5 | 3,068 [2,729, 4,028] | 7,671 [7,107, 10,693] | 15,444 [10,708, 20,343] | 10,173 [8,070, 11,089] | 3.00 [3.00, 7.00] | 5,425,478 [2,525,356, 27,806,725] | - | - | - |
| eevdf-weighted | 5 | 2,948 [2,832, 2,999] | 8,302 [7,338, 11,913] | 23,205 [10,927, 61,058] | 13,173 [9,390, 27,213] | 3.00 [3.00, 8.00] | 11,014,755 [4,286,850, 32,204,079] | 1,096 [1,041, 1,152] | 100.0 [94.9, 105.1] | - |
| eevdf-nice | 5 | 2,500 [2,213, 2,740] | 7,416 [6,472, 8,806] | 12,944 [10,853, 19,092] | 8,767 [7,894, 11,360] | 8.00 [5.00, 10.0] | 56,537,509 [50,025,752, 63,151,796] | 1,304 [1,155, 1,399] | 119.0 [105.3, 127.5] | - |
| eevdf-fifo | 5 | 2,264 [2,117, 2,349] | 5,079 [3,849, 5,400] | 7,406 [6,667, 8,763] | 6,371 [3,819, 7,696] | 7.00 [3.00, 8.00] | 38,545,049 [16,859,307, 48,109,514] | 1,164 [1,147, 1,417] | 106.2 [104.6, 129.2] | - |
| gthulhu-kernel | 5 | 3,327 [3,300, 3,465] | 8,524 [7,784, 9,557] | 17,714 [14,449, 18,178] | 9,289 [8,574, 9,576] | 16.0 [11.0, 18.0] | 89,003,549 [83,138,401, 93,759,945] | 1,741 [1,695, 1,761] | 158.7 [154.6, 160.6] | 0.40 [0.40, 0.45] |
| gthulhu-kernel-boost | 5 | 2,334 [2,240, 2,555] | 5,118 [4,632, 10,595] | 27,923 [24,890, 28,982] | 5,523 [2,974, 8,014] | 18.0 [11.0, 18.0] | 93,243,671 [86,985,518, 94,883,102] | 1,676 [1,428, 1,769] | 152.9 [130.2, 161.4] | 2.63 [2.45, 3.05] |

Median of per-repetition values, [min, max].

## 4 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | get_p50_us | get_p99_us | get_p999_us | put_p99_us | l0_files | pending_compaction_bytes | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-solo | 5 | 3,318 [2,806, 3,667] | 9,065 [6,780, 10,206] | 15,038 [9,594, 20,243] | 9,264 [6,937, 10,529] | 4.00 [2.00, 6.00] | 25,278,027 [12,926,405, 32,663,745] | - | - | - |
| eevdf-weighted | 5 | 3,174 [2,930, 3,748] | 13,415 [10,400, 16,056] | 29,210 [13,483, 46,030] | 14,579 [9,238, 24,173] | 5.00 [4.00, 7.00] | 28,198,795 [21,311,475, 30,420,910] | 1,466 [1,402, 1,644] | 100.0 [95.6, 112.1] | - |
| eevdf-nice | 5 | 3,014 [2,562, 3,383] | 10,516 [9,361, 12,480] | 19,563 [15,718, 24,895] | 12,344 [8,910, 13,988] | 9.00 [7.00, 11.0] | 64,158,344 [55,522,450, 72,210,050] | 1,644 [1,462, 1,767] | 112.1 [99.7, 120.5] | - |
| eevdf-fifo | 5 | 2,589 [2,507, 3,102] | 8,471 [7,997, 9,599] | 11,436 [9,678, 14,161] | 8,674 [7,888, 10,161] | 5.00 [2.00, 7.00] | 34,658,195 [17,559,400, 47,302,239] | 1,561 [1,325, 1,747] | 106.5 [90.4, 119.2] | - |
| gthulhu-kernel | 5 | 3,883 [3,608, 4,057] | 12,740 [11,200, 13,007] | 18,449 [16,535, 20,830] | 12,491 [10,723, 13,260] | 15.0 [11.0, 16.0] | 91,469,302 [82,710,800, 92,057,374] | 1,809 [1,672, 2,014] | 123.4 [114.1, 137.4] | 0.52 [0.45, 0.58] |
| gthulhu-kernel-boost | 5 | 2,732 [2,567, 3,293] | 9,614 [8,412, 10,220] | 27,510 [18,787, 29,223] | 8,417 [8,010, 9,470] | 17.0 [15.0, 17.0] | 92,640,875 [86,749,020, 92,662,899] | 2,026 [1,768, 2,119] | 138.2 [120.6, 144.5] | 2.85 [2.62, 5.52] |

Median of per-repetition values, [min, max].

## 3 vCPUs, disturbed session

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | get_p50_us | get_p99_us | get_p999_us | put_p99_us | l0_files | pending_compaction_bytes | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-solo | 5 | 3,255 [2,796, 4,491] | 8,307 [7,204, 12,168] | 13,047 [10,421, 22,090] | 8,857 [8,015, 15,472] | 4.00 [2.00, 4.00] | 18,092,545 [6,859,372, 25,633,054] | - | - | - |
| eevdf-weighted | 5 | 3,071 [2,813, 3,409] | 9,629 [7,869, 41,441] | 17,800 [11,603, 132,778] | 13,504 [11,019, 49,461] | 5.00 [3.00, 7.00] | 24,443,216 [15,384,079, 30,604,452] | 1,094 [906.0, 1,165] | 100.0 [82.9, 106.5] | - |
| eevdf-nice | 5 | 2,541 [2,434, 2,668] | 7,300 [6,987, 8,809] | 15,595 [11,595, 19,139] | 9,296 [7,643, 13,664] | 9.00 [7.00, 10.0] | 55,906,073 [50,254,141, 59,742,951] | 1,324 [1,192, 1,395] | 121.1 [109.0, 127.5] | - |
| eevdf-fifo | 5 | 2,220 [2,105, 2,271] | 4,281 [4,085, 4,751] | 7,378 [5,241, 8,781] | 5,212 [4,203, 7,893] | 7.00 [5.00, 9.00] | 37,754,997 [33,769,302, 52,424,058] | 1,358 [1,211, 1,458] | 124.2 [110.7, 133.4] | - |
| gthulhu-kernel | 5 | 3,595 [3,593, 4,784] | 10,073 [9,259, 1,959,548] | 17,849 [16,972, 2,192,151] | 11,026 [9,776, 7,222,725] | 21.0 [13.0, 21.0] | 99,343,439 [86,410,350, 99,356,399] | 1,527 [1,319, 1,739] | 139.6 [120.6, 159.0] | 0.45 [0.38, 0.58] |
| gthulhu-kernel-boost | 5 | 2,289 [2,191, 2,527] | 6,207 [4,584, 8,325] | 27,010 [24,412, 28,013] | 5,414 [3,757, 7,732] | 16.0 [15.0, 20.0] | 92,064,556 [85,759,423, 98,844,663] | 1,779 [1,550, 1,826] | 162.6 [141.7, 167.0] | 2.77 [2.28, 2.87] |

Median of per-repetition values, [min, max].

In the first repetition of this session Gthulhu without a policy reached a get p99 of 2.0 s and a write
p99 of 7.2 s. That run was one of the disturbed ones.

## Limits

- Buffers and levels are far smaller than in production, to force constant compaction.
- Files are in memory. With a disk, part of the interference is I/O, which Gthulhu does not schedule.
- p99.9 rests on 12 requests per repetition.

## Files

`3cpu/`, `4cpu/`, `3cpu-disturbed/`: one JSON file per run, `session.json`, and the scheduler lines
of the guest's kernel log. `diagnosis/`: the tracing script, the analysis and its output. The
traces (13 MB) and the logs of the Gthulhu process are left out.
