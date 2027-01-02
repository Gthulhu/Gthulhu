# Co-location: qumun#35 with the review fixes, fourth round

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

QEMU 8.2.2 (TCG), guest kernel `7.0.0-56-generic`, one guest with 3 and one with 4 vCPUs on a 4-CPU container.
100 runs of 60 s, 5 repetitions per arm and guest, all valid, no ejections. The builds, arms, seeds and criteria are in the
[plan](../../weight-plan.txt), committed before the first run. **[The results of all cases and what they mean are here](../../fourth-round.md).**
They replace the [third round](../emulated-20261230-cpu-weight-3).

`before*` is [Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34) at `9516db2`, `gthulhu-*` is [Gthulhu/qumun#35](https://github.com/Gthulhu/qumun/pull/35) at
`9e64f93`, and `equal-only` is the latter without gate A. Neither is merged. Every comparison is in [`comparison.txt`](comparison.txt).

Median of the repetitions, [min, max].

## 3 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | runs | resp_p50_us | resp_p99_us | resp_p999_us | batch_units_per_s | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 3,172 [3,130, 3,242] | 4,132 [3,943, 5,614] | 6,701 [5,998, 6,949] | 2,057 [1,908, 2,112] | - |
| before | 5 | 3,355 [3,297, 3,389] | 4,570 [3,985, 7,883] | 6,956 [6,500, 9,045] | 2,041 [1,903, 2,089] | 0.5 [0.47, 0.5] |
| equal-only | 5 | 3,345 [3,297, 3,430] | 5,153 [3,961, 7,578] | 7,425 [5,791, 10,283] | 2,014 [1,683, 2,079] | 0.5 [0.48, 0.6] |
| gthulhu-kernel | 5 | 3,329 [3,240, 3,379] | 4,924 [3,992, 7,919] | 7,742 [6,141, 8,777] | 2,017 [1,932, 2,143] | 0.48 [0.45, 0.52] |
| before-boost | 5 | 3,293 [3,248, 3,323] | 5,050 [3,885, 6,145] | 7,117 [5,435, 8,004] | 1,971 [1,871, 2,145] | 2.95 [2.48, 4] |
| gthulhu-kernel-boost | 5 | 3,269 [3,244, 3,307] | 4,623 [3,943, 6,101] | 6,087 [5,586, 9,424] | 2,005 [1,964, 2,067] | 3.03 [2.78, 3.32] |
| before-user | 5 | 10,125 [8,899, 4,331,330] | 542,265 [291,775, 6,514,930] | 612,483 [436,866, 6,645,700] | 1,474 [1,354, 1,575] | 29.02 [25.95, 31.65] |
| gthulhu-user | 5 | 4,321 [4,239, 4,342] | 9,644 [7,629, 11,435] | 15,858 [11,149, 32,637] | 1,528 [1,414, 1,649] | 31.87 [29.6, 32.25] |
| before-user-boost | 5 | 5,749 [5,485, 5,896] | 152,116 [139,078, 170,567] | 299,135 [227,275, 364,554] | 1,474 [1,377, 1,562] | 32.05 [30.97, 33.63] |
| gthulhu-user-boost | 5 | 5,029 [4,846, 5,261] | 9,994 [9,022, 10,890] | 17,404 [14,157, 50,309] | 1,456 [1,324, 1,536] | 37.4 [34.12, 39.38] |

## 4 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | runs | resp_p50_us | resp_p99_us | resp_p999_us | batch_units_per_s | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 2,512 [2,344, 2,693] | 7,283 [6,741, 7,932] | 8,401 [7,446, 16,331] | 4,000 [3,654, 4,124] | - |
| before | 5 | 2,874 [2,739, 3,231] | 8,029 [7,684, 9,630] | 9,542 [8,996, 28,156] | 4,003 [3,336, 4,185] | 0.52 [0.45, 0.62] |
| equal-only | 5 | 2,802 [2,631, 3,038] | 7,965 [7,069, 8,432] | 8,982 [8,337, 11,606] | 3,996 [3,520, 4,249] | 0.57 [0.5, 0.63] |
| gthulhu-kernel | 5 | 2,755 [2,660, 2,942] | 7,428 [7,214, 7,814] | 8,784 [8,366, 10,094] | 4,090 [3,718, 4,223] | 0.52 [0.48, 0.55] |
| before-boost | 5 | 2,652 [2,505, 2,943] | 7,771 [7,265, 7,916] | 9,367 [8,067, 10,206] | 3,954 [3,692, 4,256] | 2.98 [2.77, 3.28] |
| gthulhu-kernel-boost | 5 | 2,530 [2,486, 2,713] | 7,064 [6,905, 7,758] | 8,362 [7,942, 9,172] | 4,071 [3,929, 4,197] | 3.45 [3.17, 3.55] |
| before-user | 5 | 6,554 [6,313, 7,070] | 141,398 [136,016, 165,416] | 189,442 [178,533, 326,930] | 3,158 [2,955, 3,279] | 36.55 [35.3, 38.7] |
| gthulhu-user | 5 | 3,836 [3,711, 4,247] | 10,269 [9,979, 12,071] | 14,685 [13,750, 21,648] | 3,290 [2,935, 3,404] | 36.47 [35.8, 40.03] |
| before-user-boost | 5 | 5,174 [5,082, 5,617] | 115,921 [100,196, 159,381] | 272,656 [162,721, 367,400] | 3,206 [2,932, 3,274] | 38.22 [37.7, 40.23] |
| gthulhu-user-boost | 5 | 4,102 [4,059, 4,249] | 11,217 [11,095, 11,400] | 15,569 [15,545, 17,528] | 3,174 [3,116, 3,250] | 41.5 [40.28, 41.6] |
