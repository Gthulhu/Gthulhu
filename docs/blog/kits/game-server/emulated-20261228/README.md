# Game server tick loop: emulated sessions, 28 December 2026

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

QEMU 8.2.2 (TCG), guest kernel `7.0.0-56-generic`, one guest with 3 and one with 4 vCPUs on a
4-CPU container. Gthulhu `2dfd190` with qumun `be1b396` ([Gthulhu/qumun#33](https://github.com/Gthulhu/qumun/pull/33),
not merged), kernel mode, policy priority 1 with a 5 ms slice. Two tick threads at 64 Hz and
4 ms, one helper thread per vCPU, two batch processes per vCPU; 5 repetitions of 60 s in
shuffled order. 60 of 60 runs are valid, with no ejections. The rule and the parameters were
fixed beforehand ([`plan.txt`](plan.txt)).

**Result, by tick p99 ([`comparison.txt`](comparison.txt)):**

- **Against EEVDF with Kubernetes weights: better.** p99 is 44% and 55% lower, in 5 of 5
  repetitions in both guests.
- **Against `nice 19` on the helpers and against `SCHED_FIFO` on the tick threads: a tie.**
  What Linux offers per thread does as well.
- **The price is paid by the helpers.** They got 24% and 35% less CPU work done than with
  weights. The batch jobs, which should matter least, got 27% and 34% *more*, because Gthulhu
  ignores `cpu.weight`.
- **Without a policy, Gthulhu failed with 4 vCPUs.** The tick loop fell further and further
  behind, by about 20 seconds, in 5 of 5 repetitions. Each tick thread needs about 0.26 of a
  calibrated CPU. From the number of completed ticks it got at most 0.24, close to the 0.21 of
  a batch process: a thread with a backlog never sleeps, and without weights nothing sets it
  apart from batch work. (Inferred from the counts, not traced.) With 3 vCPUs it kept up, with
  about the p99 of EEVDF.

## 3 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | tick_p50_us | tick_p99_us | tick_p999_us | overrun_pct | start_p99_us | helper_units_per_s | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-solo | 5 | 5,538 [5,441, 5,760] | 12,168 [11,676, 13,805] | 17,349 [16,933, 21,311] | 0.22 [0.18, 0.56] | 1,871 [1,782, 2,119] | 1,562 [1,528, 1,573] | - | - | - |
| eevdf-weighted | 5 | 6,373 [6,087, 6,515] | 15,429 [13,909, 18,905] | 19,225 [17,756, 70,586] | 0.89 [0.52, 2.45] | 2,229 [1,851, 4,254] | 1,412 [1,359, 1,438] | 1,279 [1,156, 1,327] | 100.0 [90.4, 103.7] | - |
| eevdf-nice | 5 | 4,474 [4,455, 4,610] | 8,552 [8,493, 11,031] | 9,449 [9,068, 16,276] | 0.00 [0.00, 0.12] | 832.4 [566.8, 1,338] | 993.7 [926.3, 1,019] | 1,696 [1,602, 1,781] | 132.6 [125.2, 139.2] | - |
| eevdf-fifo | 5 | 4,403 [4,316, 4,489] | 8,523 [8,349, 9,007] | 9,740 [9,296, 20,749] | 0.00 [0.00, 0.20] | 633.3 [541.5, 829.3] | 1,423 [1,376, 1,444] | 1,310 [1,278, 1,348] | 102.4 [99.9, 105.4] | - |
| gthulhu-kernel | 5 | 6,667 [6,562, 6,804] | 14,814 [14,209, 15,422] | 19,145 [18,149, 20,762] | 0.68 [0.44, 0.91] | 6,668 [6,125, 6,873] | 1,164 [1,135, 1,170] | 1,560 [1,525, 1,588] | 122.0 [119.2, 124.2] | 0.37 [0.35, 0.45] |
| gthulhu-kernel-boost | 5 | 4,499 [4,464, 4,621] | 8,583 [8,531, 8,756] | 9,896 [9,027, 10,321] | 0.00 [0.00, 0.03] | 737.3 [712.5, 822.3] | 1,075 [1,052, 1,083] | 1,622 [1,569, 1,643] | 126.8 [122.6, 128.4] | 2.57 [2.48, 2.68] |

Median of per-repetition values, [min, max].

## 4 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | tick_p50_us | tick_p99_us | tick_p999_us | overrun_pct | start_p99_us | helper_units_per_s | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-solo | 5 | 6,105 [5,692, 7,105] | 14,712 [13,304, 20,723] | 21,633 [18,106, 26,191] | 0.65 [0.34, 3.66] | 4,791 [4,456, 6,286] | 2,009 [1,852, 2,071] | - | - | - |
| eevdf-weighted | 5 | 7,550 [7,180, 7,935] | 33,007 [32,330, 38,942] | 49,795 [44,972, 57,357] | 11.7 [9.60, 14.8] | 17,385 [16,857, 23,322] | 1,686 [1,668, 1,731] | 1,439 [1,419, 1,496] | 100.0 [98.6, 104.0] | - |
| eevdf-nice | 5 | 6,043 [5,750, 6,992] | 16,067 [15,248, 23,709] | 31,866 [23,681, 37,276] | 1.17 [0.82, 6.37] | 5,752 [5,463, 8,136] | 1,390 [1,187, 1,411] | 1,710 [1,345, 1,771] | 118.9 [93.5, 123.1] | - |
| eevdf-fifo | 5 | 5,749 [5,517, 5,903] | 14,934 [13,965, 16,416] | 20,966 [20,149, 22,694] | 0.74 [0.56, 1.59] | 5,445 [5,324, 5,513] | 1,636 [1,536, 1,689] | 1,442 [1,311, 1,491] | 100.2 [91.1, 103.7] | - |
| gthulhu-kernel | 5 | 13,899,189 [11,851,404, 16,580,298] | 21,219,708 [19,440,846, 24,710,623] | 21,554,811 [19,627,752, 24,948,554] | 100.0 [100.0, 100.0] | 21,204,085 [19,425,224, 24,695,000] | 1,463 [1,398, 1,503] | 1,670 [1,584, 1,738] | 116.1 [110.1, 120.8] | 0.65 [0.53, 0.78] |
| gthulhu-kernel-boost | 5 | 5,802 [5,610, 6,242] | 14,823 [14,112, 18,699] | 21,850 [18,614, 28,380] | 0.73 [0.48, 2.67] | 5,453 [5,402, 6,144] | 1,091 [956.5, 1,136] | 1,929 [1,783, 2,016] | 134.1 [123.9, 140.1] | 3.65 [3.23, 4.08] |

Median of per-repetition values, [min, max].

OVERLOADED, included; percentiles are lower bounds: gthulhu-kernel rep 0: server overloaded: 6877 of 7680 ticks ran

OVERLOADED, included; percentiles are lower bounds: gthulhu-kernel rep 1: server overloaded: 7161 of 7680 ticks ran

OVERLOADED, included; percentiles are lower bounds: gthulhu-kernel rep 2: server overloaded: 7184 of 7680 ticks ran

OVERLOADED, included; percentiles are lower bounds: gthulhu-kernel rep 3: server overloaded: 7495 of 7680 ticks ran

OVERLOADED, included; percentiles are lower bounds: gthulhu-kernel rep 4: server overloaded: 6719 of 7680 ticks ran

## Limits

- The helper threads are an assumption: they decide how much there is to gain.
- With 4 vCPUs the emulator is itself short of CPU time, which adds late timers to every arm.
- p99.9 rests on about 8 ticks per repetition.

## Files

`3cpu/` and `4cpu/`: one JSON file per run, `session.json`, and the scheduler lines of the
guest's kernel log. Logs of the Gthulhu process are left out.
