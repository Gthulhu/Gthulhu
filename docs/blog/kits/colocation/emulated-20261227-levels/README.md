# Emulated co-location session across priority levels, 27 December 2026

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

Does the inverted priority direction in the runtime controller
([#206](https://github.com/Gthulhu/Gthulhu/issues/206)) explain why the policy made p99
worse? **No.** Raw output of 40 runs, all valid, no ejections. QEMU 8.2.2 (TCG), 4 vCPUs
on a 4-CPU container, 3 GB, guest kernel `7.0.0-56-generic`; same load, seed and
repetitions as [the session with the fix](../emulated-20261227-fix).

The levels are **fixed by the kit**. The controller is not part of these runs, nor of any
other session here: `strategy_server.py` replaces the Decision Maker and always sends
the same level. In qumun, lower is stronger, and 1-9 preempt.

| Arm | Build | Level | Stands for | p50 ms | p99 ms | p99.9 ms | Batch units/s |
|---|---|---:|---|---:|---:|---:|---:|
| `eevdf-weighted` | – | – | baseline | 3.52 [3.18, 3.93] | 10.1 [9.14, 11.0] | 15.3 [11.6, 73.7] | 2,514 [2,334, 2,790] |
| `gthulhu-kernel` | fixed | none | policy off | 5.25 [4.84, 5.84] | 13.7 [12.1, 17.3] | 18.0 [16.5, 29.8] | 2,410 [1,977, 2,551] |
| `before-p1` | unmodified | 1 | the policy of all other sessions | 4.26 [3.70, 4.71] | 40.0 [25.3, 503] | 58.5 [49.2, 574] | 2,320 [1,916, 2,451] |
| `before-p9` | unmodified | 9 | direction-corrected controller stepping up from 10 | 3.63 [2.98, 7.12] | 20.6 [15.7, 55.2] | 79.2 [51.0, 113] | 2,455 [1,885, 2,760] |
| `before-p10` | unmodified | 10 | the same, not allowed to cross 9/10 | 5.22 [4.66, 5.89] | 12.3 [11.0, 15.7] | 17.3 [14.8, 20.8] | 2,161 [1,695, 2,549] |
| `before-p12` | unmodified | 12 | the inverted controller under pressure, bounds 9..12 | 5.16 [4.60, 5.55] | 13.0 [11.1, 14.8] | 17.0 [15.7, 18.7] | 2,146 [1,931, 2,599] |
| `before-p20` | unmodified | 20 | the strongest level, if higher were stronger | 5.03 [4.74, 5.27] | 12.8 [11.1, 13.2] | 16.6 [15.8, 19.0] | 2,228 [2,080, 2,530] |
| `gthulhu-kernel-boost` | fixed | 1 | the policy, with the qumun fix | 3.95 [3.23, 4.20] | 10.0 [8.49, 10.7] | 12.2 [10.8, 15.8] | 2,195 [2,009, 2,804] |

*Median of 5 repetitions, [min, max].*

- Levels 10, 12 and 20 have a better p99 than level 1 on the unmodified build, but only
  because they do nothing: their ranges overlap those of no policy at every percentile.
- Levels 1 and 9 are the strong ones, as their lower p50 shows. They are also the ones
  that reach the two qumun defects.
- At the same level 1, the fixed build brings p99 to that of EEVDF.
