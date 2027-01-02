# Batch jobs next to a service: emulated sessions with `cpu.weight` support, 28 December 2026

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

> **Superseded.** The code of qumun#34 changed after review. The current results are in
> [emulated-20261231-review-fixes-34](../emulated-20261231-review-fixes-34/).

> **Measured with a defect that was fixed afterwards.** A heavy thread could take the CPU from a priority thread for a whole slice. The results for the final code are in the [second round](../emulated-20261228-cpu-weight-2).


QEMU 8.2.2 (TCG), guest kernel `7.0.0-56-generic`, one guest with 3 and one with 4 vCPUs on a
4-CPU container. Gthulhu `2dfd190` with qumun `bb5c623` ([Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34),
not merged), kernel mode, policy priority 1 with a 5 ms slice. Arms `old` (no policy) and `old-boost` are
the build before it, qumun `be1b396` ([Gthulhu/qumun#33](https://github.com/Gthulhu/qumun/pull/33)), in the same shuffled
sessions. Requests of 2 ms every 10 ms, as in the [earlier sessions](../emulated-20261227-improvements).
5 repetitions of 60 s. 49 of 50 runs are valid, with no ejections. One run without a policy did not start within the 30 s that the kit allowed ([explanation](../../game-streaming/emulated-20261228-cpu-weight)).
The rule and the parameters were committed before the first run ([`weight-plan.txt`](../../weight-plan.txt)).

**Result, by request p99:**

- **Without a policy, a tie with EEVDF with weights** (+4% and 0%). The old build had 2.1 and 1.3 times the p99
  of EEVDF: 50% and 25% of that p99 are gone.
- **With a policy, a tie as well** (+1% and −4%), and a tie with the old build (−1% and +4%). There is no win here.
- **p50 is still worse than under EEVDF:** 18% to 20% with 3 vCPUs, 3% to 7% with 4. The old build with a policy
  had 12% and −3%.
- p99.9 with a policy is 15% lower (3 of 5 repetitions) and 52% lower (5 of 5). That is a tie by the rule.
- Batch throughput is 94% to 100% of that under EEVDF.

## 3 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | resp_p50_us | resp_p99_us | resp_p999_us | wake_p99_us | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 2,414 [2,231, 2,539] | 5,059 [4,587, 5,613] | 7,340 [6,442, 12,693] | 1,028 [872.7, 1,169] | 2,619 [2,476, 2,902] | 100.0 [94.6, 110.8] | - |
| gthulhu-kernel | 4 | 2,844 [2,689, 2,997] | 5,237 [5,107, 6,658] | 7,539 [6,121, 12,590] | 1,496 [1,403, 1,991] | 2,556 [2,360, 2,753] | 97.6 [90.1, 105.1] | 0.78 [0.75, 0.85] |
| gthulhu-kernel-boost | 5 | 2,888 [2,697, 3,194] | 5,086 [4,543, 5,822] | 6,273 [6,133, 7,005] | 1,427 [1,301, 1,771] | 2,458 [2,166, 2,569] | 93.9 [82.7, 98.1] | 4.78 [4.63, 5.65] |
| old | 5 | 4,570 [4,187, 4,675] | 10,468 [10,338, 10,738] | 15,893 [14,660, 18,664] | 8,108 [7,914, 8,300] | 2,469 [2,339, 3,094] | 94.3 [89.3, 118.2] | 0.63 [0.53, 0.73] |
| old-boost | 5 | 2,708 [2,398, 3,014] | 5,117 [4,440, 5,894] | 6,658 [5,563, 7,899] | 1,336 [1,136, 1,446] | 2,476 [2,364, 2,937] | 94.6 [90.3, 112.2] | 4.07 [3.57, 4.38] |

Median of per-repetition values, [min, max].

INVALID, excluded, report it next to the table: gthulhu-kernel rep 0: Gthulhu did not attach (exit code None); see rep0-gthulhu-kernel.gthulhu.log and dmesg

## 4 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | resp_p50_us | resp_p99_us | resp_p999_us | wake_p99_us | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 3,547 [3,059, 4,472] | 9,987 [9,389, 12,346] | 24,901 [13,360, 65,761] | 5,890 [4,833, 6,164] | 2,727 [2,095, 2,942] | 100.0 [76.8, 107.9] | - |
| gthulhu-kernel | 5 | 3,797 [3,604, 4,011] | 9,975 [9,592, 10,220] | 14,381 [11,965, 84,839] | 6,256 [5,745, 6,707] | 2,681 [2,565, 2,746] | 98.3 [94.1, 100.7] | 0.80 [0.75, 0.85] |
| gthulhu-kernel-boost | 5 | 3,637 [3,334, 4,344] | 9,586 [9,194, 11,148] | 12,030 [11,194, 15,447] | 5,952 [5,641, 6,093] | 2,716 [2,199, 2,810] | 99.6 [80.6, 103.1] | 4.48 [4.23, 6.02] |
| old | 5 | 5,144 [4,546, 6,073] | 13,250 [10,673, 15,474] | 17,925 [14,891, 19,710] | 7,462 [7,384, 8,304] | 2,562 [2,130, 3,159] | 94.0 [78.1, 115.9] | 0.63 [0.52, 0.82] |
| old-boost | 5 | 3,441 [2,962, 4,256] | 9,239 [8,227, 10,714] | 12,423 [10,123, 14,644] | 5,532 [5,348, 6,032] | 2,907 [2,207, 3,149] | 106.6 [80.9, 115.5] | 3.75 [3.07, 5.32] |

Median of per-repetition values, [min, max].

## Limits

- Compare arms only within a session. The host was slower than in the earlier sessions of the same day.
- With 4 vCPUs the emulator is itself short of CPU time, which adds late timers to every arm.

## Files

`3cpu/` and `4cpu/`: one JSON file per run, `session.json`, and the scheduler lines of the guest's
kernel log. [`comparison.txt`](comparison.txt) has all comparisons.
