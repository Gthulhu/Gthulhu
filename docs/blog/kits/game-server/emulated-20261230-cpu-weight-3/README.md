# Game server tick loop: third round, 30 December 2026

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

> **Superseded.** The code changed after review. The current results are in [emulated-20261231-review-fixes-35](../emulated-20261231-review-fixes-35/)
> and [fourth-round.md](../../fourth-round.md).

QEMU 8.2.2 (TCG), guest kernel `7.0.0-56-generic`, one guest with 3 and one with 4 vCPUs on a 4-CPU container.
100 runs of 60 s, 5 repetitions per arm and guest, all valid, no ejections. The builds, arms, seeds and criteria are in the
[plan](../../weight-plan.txt); **[the results of all cases and what they mean are here](../../third-round.md).**

`before*` is qumun `db1ba78` ([Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34)), `gthulhu-*` is `1ae960b`, and `equal-only` is the
latter without gate A. Every comparison is in [`comparison.txt`](comparison.txt).

**Without a policy, two of five runs with 4 vCPUs had a p99 of 221 and 254 ms.** The build before had 14 to 35 ms.
[`diagnosis/`](diagnosis) has 18 more runs, traced; they reproduce it and show the cause, which is
[a flaw of the new rules](../../third-round.md#the-regression-threads-that-fall-behind).

Median of the repetitions, [min, max].

## 3 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | runs | tick_p50_us | tick_p99_us | tick_p999_us | overrun_pct | helper_units_per_s | batch_units_per_s | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 6,972 [6,468, 7,200] | 48,900 [17,383, 87,673] | 119,883 [34,218, 145,184] | 4.41 [1.67, 9.84] | 1,363 [1,319, 1,390] | 1,235 [1,157, 1,319] | - |
| before | 5 | 5,218 [4,951, 5,440] | 11,084 [10,310, 14,258] | 17,281 [17,091, 24,226] | 0.26 [0.21, 0.57] | 1,556 [1,506, 1,599] | 1,155 [1,080, 1,317] | 0.37 [0.33, 0.40] |
| equal-only | 5 | 5,094 [4,953, 5,452] | 11,597 [10,299, 17,862] | 21,787 [16,585, 29,107] | 0.40 [0.12, 1.98] | 1,471 [1,383, 1,493] | 1,245 [1,051, 1,270] | 0.42 [0.38, 0.47] |
| gthulhu-kernel | 5 | 5,135 [4,982, 5,315] | 12,549 [10,359, 18,166] | 20,881 [19,557, 41,215] | 0.33 [0.26, 1.58] | 1,404 [1,357, 1,427] | 1,263 [1,156, 1,343] | 0.43 [0.38, 0.48] |
| before-boost | 5 | 4,818 [4,606, 5,522] | 10,233 [8,821, 17,308] | 15,725 [12,449, 23,297] | 0.10 [0.04, 2.66] | 1,511 [1,317, 1,544] | 1,147 [781.0, 1,219] | 2.18 [2.05, 3.42] |
| gthulhu-kernel-boost | 5 | 4,849 [4,751, 4,959] | 12,851 [9,211, 15,185] | 17,087 [13,151, 18,316] | 0.18 [0.03, 0.90] | 1,318 [1,297, 1,353] | 1,279 [1,211, 1,415] | 2.47 [2.17, 2.52] |
| before-user | 5 | 13,049 [11,172, 14,934] | 62,864 [29,268, 105,631] | 102,387 [44,808, 204,086] | 35.2 [20.8, 46.2] | 977.6 [972.0, 985.5] | 1,214 [1,113, 1,343] | 24.8 [24.0, 26.1] |
| gthulhu-user | 5 | 7,188 [7,064, 7,702] | 20,580 [17,850, 60,312] | 49,379 [28,758, 113,011] | 2.96 [2.10, 9.61] | 1,213 [1,170, 1,234] | 1,042 [882.9, 1,094] | 22.5 [22.1, 24.4] |
| before-user-boost | 5 | 8,744 [8,424, 8,991] | 19,144 [18,797, 21,872] | 25,793 [24,993, 29,457] | 4.34 [3.96, 6.38] | 939.2 [902.5, 976.0] | 1,224 [1,150, 1,398] | 25.7 [24.0, 26.0] |
| gthulhu-user-boost | 5 | 7,105 [6,893, 7,669] | 14,045 [13,494, 19,082] | 17,838 [17,141, 33,378] | 0.34 [0.29, 3.33] | 1,240 [1,158, 1,265] | 988.8 [829.3, 1,083] | 24.5 [23.9, 26.5] |

## 4 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | runs | tick_p50_us | tick_p99_us | tick_p999_us | overrun_pct | helper_units_per_s | batch_units_per_s | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 7,144 [6,231, 8,589] | 64,597 [27,924, 97,048] | 97,979 [50,246, 140,536] | 11.7 [6.39, 24.0] | 1,735 [1,553, 1,777] | 1,649 [1,330, 1,879] | - |
| before | 5 | 6,978 [5,273, 8,709] | 23,163 [13,681, 35,287] | 42,323 [32,295, 64,848] | 7.02 [0.47, 12.7] | 1,749 [1,598, 2,075] | 1,040 [697.1, 1,706] | 0.53 [0.45, 0.57] |
| equal-only | 5 | 6,542 [5,161, 10,032] | 36,132 [13,438, 148,672] | 56,718 [19,711, 190,092] | 5.95 [0.47, 26.1] | 1,710 [1,409, 2,006] | 1,151 [575.2, 1,812] | 0.57 [0.47, 0.60] |
| gthulhu-kernel | 5 | 5,833 [5,537, 8,617] | 39,957 [19,736, 253,798] | 72,184 [29,273, 291,110] | 5.69 [3.22, 18.8] | 1,763 [1,477, 1,820] | 1,446 [832.8, 1,578] | 0.57 [0.50, 0.60] |
| before-boost | 5 | 5,750 [5,422, 7,951] | 17,477 [16,256, 20,649] | 22,538 [21,725, 26,490] | 2.31 [1.28, 5.82] | 1,886 [1,560, 1,972] | 1,279 [687.2, 1,509] | 2.73 [2.33, 3.47] |
| gthulhu-kernel-boost | 5 | 6,092 [5,804, 8,638] | 18,237 [17,403, 20,789] | 24,479 [21,146, 27,471] | 3.00 [2.20, 7.83] | 1,629 [1,375, 1,674] | 1,336 [705.7, 1,447] | 3.07 [2.82, 3.28] |
| before-user | 5 | 252,167 [19,897, 19,057,753] | 8,181,153 [494,126, 26,465,902] | 8,462,590 [619,282, 26,770,148] | 85.4 [63.0, 100.0] | 1,163 [1,154, 1,270] | 1,499 [1,195, 1,586] | 33.6 [31.6, 34.3] |
| gthulhu-user | 5 | 8,070 [7,520, 78,284] | 43,414 [36,361, 658,051] | 135,353 [73,463, 843,910] | 11.4 [6.85, 73.7] | 1,565 [1,160, 1,642] | 1,219 [441.7, 1,369] | 30.6 [28.2, 32.7] |
| before-user-boost | 5 | 10,341 [9,399, 12,919] | 29,913 [27,567, 34,243] | 42,826 [36,250, 50,800] | 18.9 [12.8, 34.0] | 1,082 [868.5, 1,187] | 1,324 [820.5, 1,508] | 35.0 [33.8, 37.6] |
| gthulhu-user-boost | 5 | 7,501 [7,032, 9,729] | 20,141 [16,183, 28,438] | 27,758 [23,932, 37,938] | 3.69 [1.22, 17.1] | 1,616 [1,324, 1,706] | 1,291 [793.7, 1,494] | 32.0 [30.9, 39.2] |

Compare arms only within one guest and one session: the host was slower than in the second round, and its speed varied.
