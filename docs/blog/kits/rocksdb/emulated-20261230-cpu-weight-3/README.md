# RocksDB requests next to compaction: third round, 30 December 2026

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

> **Superseded.** The code changed after review. The current results are in [emulated-20261231-review-fixes-35](../emulated-20261231-review-fixes-35/)
> and [fourth-round.md](../../fourth-round.md).

QEMU 8.2.2 (TCG), guest kernel `7.0.0-56-generic`, one guest with 3 and one with 4 vCPUs on a 4-CPU container.
200 runs of 120 s, 10 repetitions per arm and guest, all valid, no ejections. The builds, arms, seeds and criteria are in the
[plan](../../weight-plan.txt); **[the results of all cases and what they mean are here](../../third-round.md).**

`before*` is qumun `db1ba78` ([Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34)), `gthulhu-*` is `1ae960b`, and `equal-only` is the
latter without gate A. Every comparison is in [`comparison.txt`](comparison.txt).

Three boots per guest (`boot-a` to `boot-c`, 4 + 3 + 3 repetitions of 120 s). [`diagnosis/`](diagnosis) has the 16 traced runs of
criteria 3 and 9: one wait for a CPU of 10 ms or more in the 12 runs without a policy, none in the 4 with one. Boosted run 2 still has a get p99.9 of 51 ms.
It is not a wait for a CPU, see [`boost-2-blocked.txt`](diagnosis/boost-2-blocked.txt).

Median of the repetitions, [min, max].

## 3 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | runs | get_p50_us | get_p99_us | get_p999_us | put_p99_us | l0_files | batch_units_per_s | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 10 | 1,778 [1,442, 2,243] | 5,689 [4,125, 6,793] | 8,928 [5,863, 13,483] | 7,541 [5,258, 12,231] | 3.00 [3.00, 6.00] | 1,399 [1,096, 1,636] | - |
| before | 10 | 1,946 [1,694, 2,404] | 4,582 [3,832, 6,119] | 7,824 [6,619, 15,538] | 6,194 [5,763, 8,255] | 3.00 [2.00, 6.00] | 1,194 [896.2, 1,593] | 0.41 [0.35, 0.72] |
| equal-only | 10 | 2,033 [1,638, 2,432] | 4,002 [2,699, 5,451] | 6,315 [5,298, 9,080] | 5,603 [2,973, 6,936] | 3.50 [2.00, 7.00] | 1,223 [884.2, 1,416] | 0.48 [0.40, 0.55] |
| gthulhu-kernel | 10 | 1,924 [1,673, 2,379] | 3,729 [2,927, 5,024] | 6,020 [4,863, 7,394] | 5,065 [3,452, 7,037] | 5.00 [2.00, 9.00] | 1,339 [910.0, 1,454] | 0.46 [0.38, 0.57] |
| before-boost | 10 | 1,837 [1,550, 2,276] | 3,532 [2,603, 5,720] | 6,200 [4,078, 8,510] | 4,984 [2,670, 6,352] | 5.00 [4.00, 8.00] | 1,196 [839.3, 1,372] | 2.60 [2.02, 3.38] |
| gthulhu-kernel-boost | 10 | 1,837 [1,451, 2,184] | 3,491 [2,560, 4,243] | 5,790 [4,089, 7,195] | 5,345 [2,504, 6,630] | 5.00 [2.00, 9.00] | 1,226 [925.6, 1,447] | 2.77 [2.10, 3.44] |
| before-user | 10 | 4,172 [3,342, 5,141] | 12,899 [9,878, 117,759] | 61,840 [15,784, 308,513] | 19,672 [13,724, 310,301] | 11.5 [7.00, 15.0] | 1,001 [784.2, 1,145] | 31.6 [29.1, 35.3] |
| gthulhu-user | 10 | 2,522 [1,995, 3,635] | 6,693 [4,622, 9,100] | 11,546 [6,959, 35,502] | 8,193 [5,284, 14,285] | 6.00 [3.00, 8.00] | 909.2 [548.2, 1,089] | 30.3 [25.9, 35.2] |
| before-user-boost | 10 | 3,844 [3,125, 4,779] | 11,830 [9,442, 25,734] | 55,550 [13,410, 274,158] | 11,823 [9,610, 28,868] | 12.0 [8.00, 20.0] | 1,031 [752.8, 1,159] | 33.1 [28.9, 38.4] |
| gthulhu-user-boost | 10 | 3,292 [2,237, 4,267] | 8,857 [6,161, 11,137] | 13,153 [9,652, 29,748] | 9,694 [6,966, 13,149] | 7.50 [3.00, 11.0] | 746.4 [464.4, 971.5] | 37.8 [30.3, 42.0] |

## 4 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | runs | get_p50_us | get_p99_us | get_p999_us | put_p99_us | l0_files | batch_units_per_s | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 10 | 2,054 [1,735, 2,322] | 7,927 [6,692, 8,821] | 11,436 [9,276, 15,658] | 7,995 [7,272, 10,559] | 3.00 [2.00, 6.00] | 2,199 [1,940, 2,775] | - |
| before | 10 | 2,142 [1,855, 2,718] | 7,548 [6,310, 8,190] | 9,512 [7,809, 10,503] | 7,416 [6,831, 8,483] | 3.50 [2.00, 7.00] | 2,170 [1,571, 2,754] | 0.46 [0.43, 0.62] |
| equal-only | 10 | 2,039 [1,887, 2,525] | 7,310 [6,864, 7,853] | 9,669 [8,094, 10,643] | 7,662 [6,661, 7,780] | 3.00 [2.00, 7.00] | 2,191 [1,433, 2,531] | 0.53 [0.46, 0.61] |
| gthulhu-kernel | 10 | 2,079 [1,905, 2,719] | 7,408 [6,757, 7,962] | 9,599 [8,703, 13,227] | 7,280 [6,519, 8,314] | 3.50 [2.00, 5.00] | 2,052 [1,435, 2,616] | 0.52 [0.46, 0.67] |
| before-boost | 10 | 2,233 [1,782, 2,612] | 7,511 [6,430, 8,259] | 9,451 [7,271, 11,417] | 7,581 [6,209, 8,122] | 3.00 [2.00, 7.00] | 2,089 [1,401, 2,857] | 2.81 [2.19, 3.36] |
| gthulhu-kernel-boost | 10 | 2,117 [1,684, 2,412] | 7,624 [6,060, 8,261] | 9,514 [6,790, 10,835] | 7,421 [6,881, 9,408] | 3.50 [2.00, 6.00] | 2,246 [1,530, 2,811] | 2.80 [2.41, 3.25] |
| before-user | 10 | 4,735 [4,265, 6,262] | 18,158 [15,056, 29,961] | 120,395 [49,311, 162,922] | 21,329 [17,491, 42,531] | 7.00 [4.00, 12.0] | 1,826 [1,431, 2,386] | 32.6 [29.3, 38.9] |
| gthulhu-user | 10 | 3,119 [2,695, 3,674] | 9,839 [8,407, 11,131] | 14,306 [10,863, 18,669] | 9,701 [8,174, 12,056] | 4.00 [3.00, 8.00] | 1,657 [1,446, 2,002] | 36.4 [34.4, 39.0] |
| before-user-boost | 10 | 4,335 [3,949, 4,591] | 15,848 [13,592, 19,322] | 92,141 [54,685, 158,755] | 15,925 [13,647, 22,468] | 8.50 [6.00, 12.0] | 1,874 [1,469, 2,324] | 34.1 [31.0, 37.4] |
| gthulhu-user-boost | 10 | 3,380 [3,009, 3,952] | 10,401 [9,447, 11,903] | 15,153 [12,140, 18,188] | 10,310 [9,186, 12,496] | 6.00 [3.00, 8.00] | 1,579 [1,290, 2,010] | 39.6 [36.9, 44.0] |

Compare arms only within one guest and one session: the host was slower than in the second round, and its speed varied.
