# Software encoder: `cpu.weight` support, second round, 28-29 December 2026

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

> **Superseded.** The code of qumun#34 changed after review. The current results are in
> [emulated-20261231-review-fixes-34](../emulated-20261231-review-fixes-34/).

**These were the results for the final code before the review.** The [first round](../emulated-20261228-cpu-weight) was measured with a
defect that this build fixes; it is published as well, and it is the one that has the build without `cpu.weight` support.

QEMU 8.2.2 (TCG), guest kernel `7.0.0-56-generic`, one guest with 3 and one with 4 vCPUs on a
4-CPU container. Gthulhu `2dfd190` with qumun `db1ba78` ([Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34),
not merged), kernel mode, policy priority 1 with a 5 ms slice. Arm `before-fix` is the build of the first round with
the policy. Workload as in the [earlier sessions](../emulated-20261228).
5 repetitions of 60 s in shuffled order. 60 of 60 runs are valid, with no ejections.
The rule and the parameters were committed before the first run ([`weight-plan.txt`](../../weight-plan.txt)).

**Result, by frame p99, 3 vCPUs / 4 vCPUs:**

- **Without a policy: better than EEVDF with weights** (−34% / −59%) **and than `nice 19`** (−23% / −38%),
  inconclusive against `SCHED_FIFO` (+21%, worse, and +7%).
- **With a policy: better than weights** (−44% / −60%) **and than `nice 19`** (−34% / −40%), a tie with
  `SCHED_FIFO` (+3% / +4%).
- **The helpers keep their share:** 102% and 111% of the work they get under EEVDF with weights, and 107% and
  115% without a policy.
- **Batch jobs pay for it:** −16% / −15% against weights with a policy, −16% / −11% without. Helpers and batch
  together did 0.94 to 1.03 times the work.
- **The fix makes no measurable difference here** (−9% / −7%, a tie).

## 3 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | frame_p50_us | frame_p99_us | frame_p999_us | late_pct | helper_units_per_s | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 20,034 [19,542, 20,332] | 33,920 [33,251, 40,394] | 41,295 [39,769, 53,155] | 1.17 [1.00, 4.06] | 1,364 [1,330, 1,395] | 1,046 [975.0, 1,074] | 100.0 [93.2, 102.7] | - |
| eevdf-nice | 5 | 13,620 [13,329, 16,285] | 29,144 [28,233, 33,696] | 45,547 [33,801, 53,723] | 0.39 [0.11, 1.06] | 1,092 [962.4, 1,147] | 1,261 [1,050, 1,327] | 120.5 [100.3, 126.8] | - |
| eevdf-fifo | 5 | 11,176 [10,941, 11,587] | 18,552 [16,291, 20,010] | 23,116 [22,149, 24,525] | 0.00 [0.00, 0.00] | 1,351 [1,337, 1,390] | 1,054 [1,018, 1,096] | 100.7 [97.3, 104.7] | - |
| gthulhu-kernel | 5 | 13,461 [13,023, 15,112] | 22,366 [20,843, 27,367] | 31,637 [27,188, 32,880] | 0.06 [0.00, 0.06] | 1,462 [1,380, 1,476] | 875.0 [746.5, 921.2] | 83.6 [71.4, 88.1] | 0.52 [0.45, 0.60] |
| gthulhu-kernel-boost | 5 | 12,915 [12,732, 16,399] | 19,162 [18,827, 27,525] | 23,845 [21,792, 38,646] | 0.00 [0.00, 0.22] | 1,390 [1,210, 1,426] | 882.2 [569.3, 917.5] | 84.3 [54.4, 87.7] | 3.37 [3.08, 4.17] |
| before-fix | 5 | 12,970 [12,137, 13,887] | 21,066 [19,417, 22,374] | 29,337 [23,505, 77,560] | 0.00 [0.00, 0.28] | 1,355 [1,332, 1,393] | 804.8 [745.1, 871.1] | 76.9 [71.2, 83.3] | 3.58 [3.57, 3.62] |

Median of per-repetition values, [min, max].

## 4 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | frame_p50_us | frame_p99_us | frame_p999_us | late_pct | helper_units_per_s | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 21,359 [19,877, 28,251] | 64,519 [41,494, 199,281] | 86,496 [70,173, 240,556] | 11.7 [4.61, 40.4] | 1,702 [1,492, 1,823] | 1,396 [1,093, 1,561] | 100.0 [78.3, 111.8] | - |
| eevdf-nice | 5 | 17,940 [17,415, 19,478] | 43,304 [33,463, 58,784] | 80,149 [59,879, 103,928] | 2.94 [1.11, 9.50] | 1,366 [1,208, 1,535] | 1,776 [1,581, 1,952] | 127.3 [113.3, 139.8] | - |
| eevdf-fifo | 5 | 13,135 [12,797, 15,010] | 24,880 [21,836, 31,707] | 31,422 [24,853, 39,849] | 0.00 [0.00, 0.67] | 1,750 [1,569, 1,836] | 1,405 [1,205, 1,532] | 100.7 [86.3, 109.8] | - |
| gthulhu-kernel | 5 | 14,559 [13,906, 16,536] | 26,692 [23,604, 43,942] | 34,831 [29,207, 57,750] | 0.22 [0.00, 3.61] | 1,957 [1,802, 2,009] | 1,240 [979.3, 1,374] | 88.8 [70.2, 98.4] | 0.58 [0.57, 0.68] |
| gthulhu-kernel-boost | 5 | 14,512 [13,008, 19,284] | 25,832 [22,453, 41,495] | 34,569 [28,478, 54,577] | 0.17 [0.00, 4.56] | 1,882 [1,654, 1,945] | 1,187 [768.0, 1,364] | 85.1 [55.0, 97.7] | 3.80 [3.67, 4.80] |
| before-fix | 5 | 15,646 [12,796, 16,554] | 27,702 [21,963, 32,192] | 35,075 [27,355, 43,431] | 0.28 [0.00, 0.78] | 1,783 [1,744, 1,963] | 1,002 [951.8, 1,399] | 71.8 [68.2, 100.2] | 4.55 [3.53, 7.33] |

Median of per-repetition values, [min, max].

## Limits

- Compare arms only within a session. The host was faster than in the first round.
- With 4 vCPUs the emulator is itself short of CPU time, which adds late timers to every arm.

## Files

`3cpu/` and `4cpu/`: one JSON file per run, `session.json`, and the scheduler lines of the guest's
kernel log. [`comparison.txt`](comparison.txt) has all comparisons.
