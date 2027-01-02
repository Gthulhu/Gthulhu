# Game server tick loop: emulated sessions with `cpu.weight` support, 28 December 2026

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

**Result, by tick p99:**

- **The collapse without a policy is gone.** 0.3% and 9.5% of the ticks were late, against 8.4% and 33.9%
  under EEVDF with weights. The old build missed every tick with 4 vCPUs in 5 of 5 repetitions, and this time it
  also fell behind with 3 (median 76%).
- **Without a policy, better than EEVDF with weights:** p99 59% lower in both guests, 5 of 5 repetitions.
- **With a policy, better than weights** (63% and 64% lower). **Against `SCHED_FIFO`: a tie. Against `nice 19`:
  inconclusive** (6% lower, a tie, and 29% lower).
- **The helpers keep their share:** 108% and 116% of the work they get under EEVDF with weights. With the old
  build it was 73% and 56%.
- **Batch jobs pay for it:** 26% and 30% less work than under EEVDF with weights, 15% and 22% less without a
  policy. That CPU time went to the helpers: both count units of 1 ms of work, and their sum is 0.92 to 1.05 times that
  of EEVDF. The helpers belong to a Pod with 79 times the weight.
- **Against the old build with a policy: a tie at p99.** With 4 vCPUs p99.9 was 32% higher (1 of 5
  repetitions lower).

## 3 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | tick_p50_us | tick_p99_us | tick_p999_us | overrun_pct | start_p99_us | helper_units_per_s | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 7,140 [6,735, 7,881] | 32,003 [24,701, 61,337] | 82,210 [63,428, 128,393] | 8.44 [3.61, 12.1] | 16,383 [9,080, 45,716] | 1,230 [1,196, 1,341] | 978.3 [830.7, 1,105] | 100.0 [84.9, 113.0] | - |
| eevdf-nice | 5 | 5,100 [4,966, 5,513] | 12,439 [11,251, 12,947] | 17,287 [14,896, 24,235] | 0.21 [0.07, 0.40] | 1,108 [960.8, 1,475] | 853.5 [733.4, 906.6] | 1,386 [1,231, 1,499] | 141.6 [125.9, 153.2] | - |
| eevdf-fifo | 5 | 4,895 [4,764, 5,281] | 12,353 [9,696, 13,375] | 15,663 [13,875, 18,580] | 0.10 [0.05, 0.25] | 778.4 [751.1, 952.7] | 1,291 [1,185, 1,305] | 1,054 [880.9, 1,091] | 107.7 [90.0, 111.5] | - |
| gthulhu-kernel | 5 | 5,869 [5,398, 6,026] | 12,965 [12,376, 14,847] | 19,523 [15,992, 23,236] | 0.34 [0.16, 0.69] | 4,601 [4,377, 5,069] | 1,400 [1,378, 1,492] | 832.0 [771.7, 972.4] | 85.0 [78.9, 99.4] | 0.62 [0.58, 0.62] |
| gthulhu-kernel-boost | 5 | 5,425 [5,004, 6,052] | 11,739 [10,982, 14,109] | 15,769 [14,417, 18,543] | 0.10 [0.03, 0.26] | 1,238 [1,097, 1,591] | 1,327 [1,192, 1,432] | 725.3 [529.9, 934.2] | 74.1 [54.2, 95.5] | 3.75 [3.40, 4.28] |
| old | 5 | 5,473,428 [7,836, 15,712,736] | 18,269,416 [1,617,532, 23,867,299] | 18,489,698 [1,886,307, 24,228,660] | 76.4 [10.8, 100.0] | 18,253,793 [1,601,911, 23,851,680] | 1,042 [977.8, 1,193] | 1,246 [1,113, 1,498] | 127.3 [113.8, 153.1] | 0.52 [0.45, 0.62] |
| old-boost | 5 | 5,115 [4,726, 5,825] | 12,051 [9,073, 13,951] | 15,082 [14,093, 17,718] | 0.08 [0.05, 0.27] | 957.5 [922.3, 1,344] | 903.0 [732.1, 1,025] | 1,332 [1,111, 1,498] | 136.2 [113.6, 153.1] | 3.07 [2.88, 3.83] |

Median of per-repetition values, [min, max].

OVERLOADED, included; percentiles are lower bounds: old rep 0: server overloaded: 7136 of 7680 ticks ran

OVERLOADED, included; percentiles are lower bounds: old rep 3: server overloaded: 7594 of 7680 ticks ran

OVERLOADED, included; percentiles are lower bounds: old rep 4: server overloaded: 6578 of 7680 ticks ran

## 4 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | tick_p50_us | tick_p99_us | tick_p999_us | overrun_pct | start_p99_us | helper_units_per_s | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 11,666 [9,233, 13,239] | 65,596 [43,442, 113,839] | 109,061 [65,419, 172,482] | 33.9 [20.6, 41.3] | 49,975 [27,819, 98,222] | 1,274 [1,166, 1,440] | 720.4 [568.0, 941.2] | 100.0 [78.8, 130.6] | - |
| eevdf-nice | 5 | 8,235 [8,004, 8,581] | 33,102 [27,722, 40,630] | 60,695 [57,186, 79,042] | 11.3 [8.31, 11.9] | 17,483 [12,101, 25,471] | 994.5 [976.1, 1,059] | 940.2 [915.4, 1,063] | 130.5 [127.1, 147.6] | - |
| eevdf-fifo | 5 | 8,087 [7,687, 8,267] | 24,954 [21,973, 25,708] | 37,344 [29,795, 38,101] | 7.02 [5.77, 7.84] | 9,359 [6,675, 10,101] | 1,254 [1,229, 1,314] | 778.2 [743.9, 866.1] | 108.0 [103.3, 120.2] | - |
| gthulhu-kernel | 5 | 8,695 [8,131, 9,038] | 26,963 [22,762, 31,281] | 43,687 [34,361, 49,848] | 9.51 [6.50, 12.5] | 12,075 [8,570, 15,661] | 1,524 [1,471, 1,600] | 563.7 [499.0, 656.2] | 78.2 [69.3, 91.1] | 0.63 [0.60, 0.72] |
| gthulhu-kernel-boost | 5 | 8,066 [7,652, 8,447] | 23,472 [22,210, 27,392] | 39,407 [30,234, 47,971] | 6.98 [5.59, 9.32] | 7,889 [7,136, 11,888] | 1,479 [1,418, 1,516] | 501.7 [440.3, 568.4] | 69.6 [61.1, 78.9] | 4.65 [4.15, 4.98] |
| old | 5 | 26,731,670 [25,420,030, 32,094,678] | 33,867,069 [32,774,097, 38,249,727] | 34,043,380 [33,048,675, 38,448,645] | 100.0 [100.0, 100.0] | 33,851,447 [32,758,477, 38,234,114] | 1,121 [957.8, 1,160] | 1,230 [1,081, 1,269] | 170.7 [150.1, 176.1] | 0.62 [0.60, 0.90] |
| old-boost | 5 | 7,679 [7,000, 8,237] | 23,162 [17,626, 25,881] | 29,856 [25,202, 41,534] | 5.31 [2.34, 9.23] | 7,824 [6,102, 10,265] | 713.3 [637.9, 813.2] | 1,343 [1,228, 1,563] | 186.5 [170.4, 217.0] | 4.18 [3.22, 4.48] |

Median of per-repetition values, [min, max].

OVERLOADED, included; percentiles are lower bounds: old rep 0: server overloaded: 4268 of 7680 ticks ran

OVERLOADED, included; percentiles are lower bounds: old rep 1: server overloaded: 4990 of 7680 ticks ran

OVERLOADED, included; percentiles are lower bounds: old rep 2: server overloaded: 4902 of 7680 ticks ran

OVERLOADED, included; percentiles are lower bounds: old rep 3: server overloaded: 4839 of 7680 ticks ran

OVERLOADED, included; percentiles are lower bounds: old rep 4: server overloaded: 4996 of 7680 ticks ran

## Limits

- Compare arms only within a session. The host was slower than in the earlier sessions of the same day.
- With 4 vCPUs the emulator is itself short of CPU time, which adds late timers to every arm.

## Files

`3cpu/` and `4cpu/`: one JSON file per run, `session.json`, and the scheduler lines of the guest's
kernel log. [`comparison.txt`](comparison.txt) has all comparisons.
