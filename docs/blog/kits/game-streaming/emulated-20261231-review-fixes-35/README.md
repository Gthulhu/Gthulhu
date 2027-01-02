# Software encoder: qumun#35 with the review fixes, fourth round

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

| arm | runs | frame_p50_us | frame_p99_us | frame_p999_us | helper_units_per_s | batch_units_per_s | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 19,500 [19,187, 19,888] | 49,825 [47,761, 58,590] | 84,041 [74,131, 145,062] | 1,131 [1,106, 1,148] | 722.2 [710.4, 760.7] | - |
| before | 5 | 12,352 [11,192, 13,840] | 21,975 [18,563, 30,624] | 30,262 [22,218, 49,091] | 1,307 [1,186, 1,329] | 740.9 [568.9, 791.5] | 0.4 [0.37, 0.5] |
| equal-only | 5 | 12,861 [11,310, 14,195] | 23,893 [19,549, 25,571] | 30,401 [22,940, 34,280] | 1,211 [1,129, 1,299] | 682.3 [573.5, 843.1] | 0.48 [0.45, 0.58] |
| gthulhu-kernel | 5 | 11,919 [11,852, 13,705] | 23,715 [20,133, 26,790] | 32,988 [23,057, 39,770] | 1,162 [1,084, 1,204] | 746.9 [615.1, 832.4] | 0.48 [0.4, 0.53] |
| before-boost | 5 | 11,050 [10,950, 11,572] | 20,473 [16,758, 21,999] | 24,745 [22,353, 29,079] | 1,234 [1,207, 1,268] | 703.4 [660.1, 776.5] | 3 [2.85, 3.12] |
| gthulhu-kernel-boost | 5 | 11,591 [10,722, 12,222] | 21,672 [15,813, 21,750] | 25,685 [18,335, 27,880] | 1,119 [1,068, 1,163] | 774.4 [633, 900.9] | 3.23 [2.75, 3.68] |
| before-user | 5 | 32,055 [30,837, 39,229] | 146,586 [110,642, 178,905] | 209,624 [132,353, 231,010] | 644.2 [633, 660.4] | 751.4 [684.8, 767.5] | 36.23 [35.87, 37.65] |
| gthulhu-user | 5 | 20,383 [19,807, 23,581] | 45,129 [37,690, 50,792] | 61,019 [47,656, 102,633] | 947.7 [868.9, 963.4] | 554.4 [412.5, 586.1] | 32.17 [30.87, 35] |
| before-user-boost | 5 | 29,044 [26,900, 30,940] | 91,483 [47,878, 277,519] | 158,413 [63,061, 320,082] | 1,043 [994.8, 1,093] | 495.6 [447, 621.7] | 29.5 [27.58, 32.3] |
| gthulhu-user-boost | 5 | 24,930 [23,619, 25,155] | 58,466 [50,965, 116,744] | 96,129 [63,682, 182,762] | 1,102 [1,083, 1,123] | 418.8 [398.6, 468.5] | 33.02 [32.08, 34.55] |

## 4 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | runs | frame_p50_us | frame_p99_us | frame_p999_us | helper_units_per_s | batch_units_per_s | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 17,560 [17,260, 18,469] | 33,808 [32,314, 41,018] | 40,846 [39,147, 59,751] | 1,840 [1,763, 1,851] | 1,716 [1,574, 1,745] | - |
| before | 5 | 12,383 [11,623, 12,793] | 20,338 [19,346, 30,940] | 25,290 [22,772, 52,845] | 2,005 [1,927, 2,022] | 1,496 [1,330, 1,564] | 0.5 [0.47, 0.5] |
| equal-only | 5 | 11,626 [11,493, 14,567] | 20,094 [19,627, 28,233] | 26,352 [21,901, 35,667] | 1,954 [1,747, 1,959] | 1,567 [1,109, 1,597] | 0.55 [0.53, 0.68] |
| gthulhu-kernel | 5 | 11,862 [11,468, 12,049] | 20,369 [18,912, 21,510] | 28,855 [24,014, 32,890] | 1,834 [1,822, 1,859] | 1,632 [1,598, 1,680] | 0.52 [0.5, 0.53] |
| before-boost | 5 | 10,942 [10,793, 12,544] | 18,044 [17,359, 22,382] | 27,403 [23,124, 36,680] | 1,968 [1,868, 1,978] | 1,569 [1,267, 1,609] | 3.28 [2.88, 4.52] |
| gthulhu-kernel-boost | 5 | 11,136 [10,534, 11,352] | 17,302 [16,744, 17,717] | 22,913 [20,935, 24,710] | 1,739 [1,724, 1,812] | 1,730 [1,664, 1,842] | 3.38 [3.27, 4.37] |
| before-user | 5 | 32,569 [29,660, 38,872] | 96,395 [57,340, 901,837] | 160,098 [73,970, 994,734] | 1,208 [1,110, 1,225] | 1,520 [1,289, 1,568] | 39.1 [37.6, 42.93] |
| gthulhu-user | 5 | 18,904 [17,448, 20,507] | 35,079 [31,946, 40,013] | 64,718 [40,699, 71,761] | 1,571 [1,511, 1,629] | 1,175 [1,030, 1,302] | 37.73 [35.58, 39.32] |
| before-user-boost | 5 | 26,803 [25,712, 29,134] | 48,568 [46,431, 77,753] | 62,942 [56,724, 168,734] | 1,634 [1,556, 1,653] | 1,342 [1,178, 1,390] | 34.42 [33.13, 35.35] |
| gthulhu-user-boost | 5 | 21,440 [21,009, 23,248] | 37,153 [34,989, 43,528] | 50,737 [45,070, 54,245] | 1,701 [1,646, 1,705] | 1,091 [958.2, 1,129] | 40.32 [39.23, 40.67] |
