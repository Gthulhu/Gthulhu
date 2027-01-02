# Co-location: third round, 30 December 2026

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

> **Superseded.** The code changed after review. The current results are in [emulated-20261231-review-fixes-35](../emulated-20261231-review-fixes-35/)
> and [fourth-round.md](../../fourth-round.md).

QEMU 8.2.2 (TCG), guest kernel `7.0.0-56-generic`, one guest with 3 and one with 4 vCPUs on a 4-CPU container.
100 runs of 60 s, 5 repetitions per arm and guest, all valid, no ejections. The builds, arms, seeds and criteria are in the
[plan](../../weight-plan.txt); **[the results of all cases and what they mean are here](../../third-round.md).**

`before*` is qumun `db1ba78` ([Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34)), `gthulhu-*` is `1ae960b`, and `equal-only` is the
latter without gate A. Every comparison is in [`comparison.txt`](comparison.txt).

Median of the repetitions, [min, max].

## 3 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | runs | resp_p50_us | resp_p99_us | resp_p999_us | batch_units_per_s | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 2,365 [2,347, 2,409] | 5,196 [3,101, 5,870] | 6,166 [5,727, 6,580] | 2,728 [2,603, 2,784] | - |
| before | 5 | 2,526 [2,445, 2,619] | 5,579 [3,078, 6,465] | 6,149 [5,318, 6,908] | 2,705 [2,302, 2,833] | 0.42 [0.38, 0.43] |
| equal-only | 5 | 2,517 [2,488, 2,576] | 5,783 [4,047, 6,455] | 6,592 [6,507, 6,830] | 2,703 [2,526, 2,768] | 0.42 [0.40, 0.45] |
| gthulhu-kernel | 5 | 2,500 [2,465, 2,639] | 4,320 [3,266, 6,512] | 6,550 [5,731, 7,468] | 2,738 [2,499, 2,810] | 0.40 [0.32, 0.48] |
| before-boost | 5 | 2,550 [2,476, 2,553] | 5,489 [4,339, 5,848] | 6,205 [5,989, 6,736] | 2,641 [2,553, 2,736] | 2.02 [1.95, 2.10] |
| gthulhu-kernel-boost | 5 | 2,478 [2,463, 2,500] | 5,299 [3,246, 5,878] | 5,974 [5,410, 6,498] | 2,701 [2,591, 2,771] | 2.30 [2.25, 2.48] |
| before-user | 5 | 5,815 [5,520, 7,131] | 215,560 [135,714, 305,296] | 323,560 [170,459, 378,749] | 2,175 [1,865, 2,237] | 23.0 [20.9, 23.6] |
| gthulhu-user | 5 | 3,041 [2,954, 3,305] | 5,780 [5,491, 9,115] | 9,374 [8,435, 15,689] | 2,263 [2,015, 2,441] | 22.5 [19.6, 24.0] |
| before-user-boost | 5 | 4,755 [4,292, 5,055] | 159,218 [126,766, 211,358] | 272,917 [255,526, 354,219] | 2,065 [1,999, 2,259] | 23.2 [22.6, 23.8] |
| gthulhu-user-boost | 5 | 3,431 [3,111, 3,682] | 6,929 [6,480, 7,950] | 10,806 [9,632, 12,336] | 2,239 [2,194, 2,323] | 24.3 [23.2, 25.6] |

## 4 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | runs | resp_p50_us | resp_p99_us | resp_p999_us | batch_units_per_s | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 2,477 [2,407, 3,679] | 9,499 [7,234, 31,220] | 17,937 [11,539, 79,953] | 3,595 [2,867, 4,081] | - |
| before | 5 | 3,172 [2,924, 5,170] | 11,830 [10,221, 14,073] | 15,218 [13,046, 21,694] | 3,218 [2,394, 3,422] | 0.52 [0.45, 0.57] |
| equal-only | 5 | 2,919 [2,719, 4,851] | 10,453 [8,006, 10,501] | 13,021 [10,519, 14,653] | 3,234 [2,702, 3,879] | 0.52 [0.50, 0.55] |
| gthulhu-kernel | 5 | 2,899 [2,774, 4,873] | 9,986 [8,713, 11,148] | 12,531 [11,108, 15,719] | 3,446 [2,612, 3,791] | 0.50 [0.38, 0.58] |
| before-boost | 5 | 2,778 [2,460, 5,097] | 9,185 [7,362, 10,716] | 10,897 [10,121, 12,423] | 3,348 [2,284, 3,932] | 2.63 [2.27, 3.55] |
| gthulhu-kernel-boost | 5 | 2,668 [2,326, 4,844] | 8,776 [7,147, 10,343] | 10,933 [10,161, 17,792] | 3,415 [2,198, 4,002] | 3.00 [2.95, 3.78] |
| before-user | 5 | 6,797 [6,329, 10,645] | 153,606 [133,048, 364,750] | 323,330 [173,737, 674,450] | 3,057 [2,090, 3,204] | 30.2 [30.1, 35.7] |
| gthulhu-user | 5 | 4,928 [3,561, 6,113] | 13,601 [10,081, 14,416] | 18,954 [13,203, 38,238] | 2,507 [1,962, 3,418] | 36.4 [29.4, 37.3] |
| before-user-boost | 5 | 5,851 [4,849, 7,933] | 104,068 [100,985, 158,564] | 186,077 [177,238, 213,728] | 2,715 [1,855, 3,253] | 32.9 [30.7, 34.5] |
| gthulhu-user-boost | 5 | 4,380 [3,539, 5,108] | 12,099 [10,505, 13,173] | 16,307 [14,458, 23,950] | 2,852 [2,532, 3,326] | 36.5 [32.5, 37.6] |

Compare arms only within one guest and one session: the host was slower than in the second round, and its speed varied.
