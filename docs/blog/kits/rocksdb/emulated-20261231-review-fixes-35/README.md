# RocksDB requests next to compaction: qumun#35 with the review fixes, fourth round

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

QEMU 8.2.2 (TCG), guest kernel `7.0.0-56-generic`, one guest with 3 and one with 4 vCPUs on a 4-CPU container.
200 runs of 120 s, 10 repetitions per arm and guest, all valid, no ejections. The builds, arms, seeds and criteria are in the
[plan](../../weight-plan.txt), committed before the first run. **[The results of all cases and what they mean are here](../../fourth-round.md).**
They replace the [third round](../emulated-20261230-cpu-weight-3).

`before*` is [Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34) at `9516db2`, `gthulhu-*` is [Gthulhu/qumun#35](https://github.com/Gthulhu/qumun/pull/35) at
`9e64f93`, and `equal-only` is the latter without gate A. Neither is merged. Every comparison is in [`comparison.txt`](comparison.txt).

Three boots per guest (`boot-a` to `boot-c`, 4 + 3 + 3 repetitions). [`diagnosis/`](diagnosis) has the 16 traced runs of criteria 3 and 9:
2 waits for a CPU of 10 ms or more in the 12 runs without a policy, both in run 7, and 1 in the 4 runs with one.

Median of the repetitions, [min, max].

## 3 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | runs | get_p50_us | get_p99_us | get_p999_us | put_p99_us | l0_files | batch_units_per_s | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 10 | 2,633 [2,466, 3,124] | 7,901 [7,406, 11,275] | 14,941 [11,451, 41,954] | 11,203 [10,280, 47,952] | 4.5 [2, 7] | 1,268 [1,056, 1,355] | - |
| before | 10 | 2,670 [2,557, 3,028] | 5,378 [4,840, 8,095] | 9,361 [7,445, 16,591] | 7,174 [6,871, 9,399] | 5 [4, 8] | 1,250 [815.4, 1,420] | 0.425 [0.4, 0.73] |
| equal-only | 10 | 2,627 [2,519, 3,058] | 4,915 [4,601, 6,883] | 7,917 [7,044, 10,131] | 6,433 [5,728, 7,892] | 6 [3, 8] | 1,211 [895.4, 1,303] | 0.52 [0.47, 0.73] |
| gthulhu-kernel | 10 | 2,669 [2,423, 2,754] | 5,194 [4,210, 6,220] | 7,910 [6,300, 9,873] | 6,821 [5,448, 7,507] | 6.5 [4, 8] | 1,252 [964.5, 1,379] | 0.485 [0.45, 0.62] |
| before-boost | 10 | 2,303 [2,176, 2,455] | 4,401 [3,916, 5,502] | 7,198 [6,335, 8,450] | 5,494 [4,544, 7,332] | 4.5 [2, 9] | 1,204 [939.8, 1,340] | 3.125 [2.73, 3.86] |
| gthulhu-kernel-boost | 10 | 2,201 [2,117, 2,298] | 3,967 [3,763, 4,897] | 6,887 [6,312, 7,986] | 5,713 [4,520, 7,228] | 5.5 [2, 9] | 1,390 [1,128, 1,501] | 3.07 [2.9, 4.01] |
| before-user | 10 | 5,884 [5,484, 6,147] | 19,338 [15,711, 53,166] | 116,958 [25,531, 180,861] | 3,740,539 [582,831, 8,762,512] | 13 [9, 22] | 876.8 [699.5, 1,005] | 39.32 [37.81, 40.47] |
| gthulhu-user | 10 | 3,803 [3,426, 4,134] | 9,260 [8,592, 10,400] | 15,943 [13,242, 39,382] | 11,917 [10,852, 32,917] | 10.5 [5, 13] | 753.3 [572.1, 804.7] | 36.19 [34.34, 37.52] |
| before-user-boost | 10 | 4,802 [4,652, 5,189] | 14,441 [13,040, 20,106] | 66,742 [18,905, 196,388] | 1,203,896 [12,790, 10,245,282] | 18 [11, 22] | 959.7 [756.1, 1,061] | 38.53 [37.83, 40.52] |
| gthulhu-user-boost | 10 | 4,263 [3,854, 4,646] | 11,218 [9,763, 12,945] | 17,831 [14,221, 138,322] | 11,571 [9,979, 13,411] | 10 [6, 12] | 641.8 [457.6, 760] | 41.59 [38.63, 43.29] |

## 4 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | runs | get_p50_us | get_p99_us | get_p999_us | put_p99_us | l0_files | batch_units_per_s | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 10 | 2,838 [2,694, 3,127] | 10,148 [9,100, 12,278] | 15,113 [13,606, 24,782] | 9,556 [8,751, 13,249] | 6 [5, 8] | 2,147 [1,618, 2,275] | - |
| before | 10 | 2,905 [2,762, 3,068] | 8,450 [7,704, 9,089] | 11,414 [9,758, 14,485] | 8,368 [7,799, 9,821] | 5.5 [2, 7] | 2,040 [1,546, 2,268] | 0.58 [0.49, 1.26] |
| equal-only | 10 | 2,888 [2,669, 2,995] | 8,203 [7,342, 8,788] | 10,384 [9,473, 13,179] | 8,127 [7,417, 9,461] | 4 [3, 8] | 2,044 [1,713, 2,225] | 0.59 [0.53, 0.66] |
| gthulhu-kernel | 10 | 2,831 [2,595, 3,077] | 8,088 [7,501, 9,099] | 10,210 [9,218, 13,158] | 8,044 [7,453, 9,593] | 5 [3, 8] | 2,042 [1,665, 2,273] | 0.575 [0.53, 0.65] |
| before-boost | 10 | 2,856 [2,602, 3,098] | 8,352 [7,878, 9,063] | 10,308 [9,720, 13,428] | 7,868 [7,496, 10,148] | 5 [2, 8] | 1,948 [1,711, 2,294] | 3.11 [2.85, 3.5] |
| gthulhu-kernel-boost | 10 | 2,765 [2,709, 2,972] | 8,228 [7,987, 9,026] | 10,652 [9,672, 19,356] | 7,914 [7,491, 9,204] | 5 [3, 8] | 2,089 [1,726, 2,264] | 3.24 [2.98, 3.39] |
| before-user | 10 | 6,580 [6,002, 6,863] | 23,988 [19,042, 38,074] | 129,380 [29,073, 257,873] | 28,836 [22,312, 74,654] | 10.5 [6, 17] | 1,732 [1,461, 1,965] | 40.35 [38.03, 42.02] |
| gthulhu-user | 10 | 4,425 [4,216, 5,027] | 12,423 [11,060, 14,144] | 17,238 [14,677, 22,912] | 12,808 [10,990, 16,678] | 9 [4, 11] | 1,370 [1,217, 1,642] | 43.72 [41.13, 47] |
| before-user-boost | 10 | 5,322 [5,167, 5,634] | 19,840 [16,488, 36,681] | 119,346 [31,370, 196,081] | 18,875 [15,209, 34,969] | 11 [7, 16] | 1,768 [1,414, 1,835] | 42 [39.67, 43.96] |
| gthulhu-user-boost | 10 | 4,649 [4,501, 5,051] | 13,101 [12,507, 16,836] | 20,241 [17,369, 30,402] | 12,939 [12,467, 15,963] | 8.5 [7, 11] | 1,413 [1,097, 1,506] | 47.89 [45.04, 49.62] |
