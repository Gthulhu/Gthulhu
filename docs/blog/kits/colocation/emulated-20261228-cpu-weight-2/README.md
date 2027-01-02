# Batch jobs next to a service: `cpu.weight` support, second round, 28-29 December 2026

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

> **Superseded.** The code of qumun#34 changed after review. The current results are in
> [emulated-20261231-review-fixes-34](../emulated-20261231-review-fixes-34/).

**These were the results for the final code before the review.** The [first round](../emulated-20261228-cpu-weight) was measured with a
defect that this build fixes; it is published as well, and it is the one that has the build without `cpu.weight` support.

QEMU 8.2.2 (TCG), guest kernel `7.0.0-56-generic`, one guest with 3 and one with 4 vCPUs on a
4-CPU container. Gthulhu `2dfd190` with qumun `db1ba78` ([Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34),
not merged), kernel mode, policy priority 1 with a 5 ms slice. Arm `before-fix` is the build of the first round with
the policy. Requests of 2 ms every 10 ms, as in the [earlier sessions](../emulated-20261227-improvements).
5 repetitions of 60 s in shuffled order. 40 of 40 runs are valid, with no ejections.
The rule and the parameters were committed before the first run ([`weight-plan.txt`](../../weight-plan.txt)).

**Result, by request p99, 3 vCPUs / 4 vCPUs, against EEVDF with weights:**

- **With a policy: a tie** (+5% / +6%). No win, and the p99 was higher in 9 of 10 repetitions.
- **Without a policy: inconclusive** (+12%, worse by the rule, and +7%, a tie). In the first round it was a tie
  in both guests (+4% / 0%).
- **p50 is worse:** +10% / +7% with a policy, +9% / +15% without.
- p99.9 is 22% lower and 3% higher with a policy, which is a tie. Batch throughput is 96% to 99%.
- **The fix makes no measurable difference here** (+2% / −2%, a tie).

## 3 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | resp_p50_us | resp_p99_us | resp_p999_us | wake_p99_us | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 2,514 [2,477, 2,550] | 3,800 [3,241, 4,743] | 7,102 [4,407, 29,201] | 663.9 [547.5, 717.5] | 2,512 [2,433, 2,603] | 100.0 [96.9, 103.6] | - |
| gthulhu-kernel | 5 | 2,751 [2,685, 2,789] | 4,239 [3,319, 5,239] | 5,639 [4,309, 6,862] | 1,024 [881.7, 1,139] | 2,478 [2,389, 2,548] | 98.6 [95.1, 101.4] | 0.58 [0.53, 0.65] |
| gthulhu-kernel-boost | 5 | 2,755 [2,697, 2,855] | 3,983 [3,619, 5,180] | 5,508 [4,734, 6,189] | 993.0 [987.8, 1,089] | 2,473 [2,409, 2,550] | 98.4 [95.9, 101.5] | 3.52 [3.15, 3.75] |
| before-fix | 5 | 2,805 [2,728, 2,877] | 3,909 [3,417, 5,985] | 5,557 [4,652, 13,457] | 983.2 [857.3, 1,248] | 2,472 [2,297, 2,514] | 98.4 [91.5, 100.1] | 3.57 [3.27, 5.18] |

Median of per-repetition values, [min, max].

## 4 vCPUs

*QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements*

| arm | valid reps | resp_p50_us | resp_p99_us | resp_p999_us | wake_p99_us | batch_units_per_s | batch_rel_pct | gthulhu_cpu_pct |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| eevdf-weighted | 5 | 2,511 [2,415, 2,813] | 7,471 [6,885, 8,246] | 8,623 [8,079, 13,503] | 4,987 [4,377, 5,970] | 3,540 [3,077, 3,590] | 100.0 [86.9, 101.4] | - |
| gthulhu-kernel | 5 | 2,899 [2,828, 2,944] | 8,000 [7,555, 8,667] | 8,723 [8,506, 10,271] | 5,694 [5,135, 6,293] | 3,406 [3,150, 3,506] | 96.2 [89.0, 99.0] | 0.60 [0.57, 0.63] |
| gthulhu-kernel-boost | 5 | 2,692 [2,623, 2,870] | 7,891 [7,531, 8,330] | 8,859 [8,615, 10,859] | 5,553 [5,161, 5,951] | 3,450 [3,094, 3,565] | 97.5 [87.4, 100.7] | 3.17 [3.13, 3.58] |
| before-fix | 5 | 2,719 [2,674, 2,834] | 8,059 [7,359, 8,332] | 9,075 [8,194, 10,142] | 5,583 [5,058, 6,167] | 3,478 [3,256, 3,526] | 98.3 [92.0, 99.6] | 3.38 [3.00, 3.45] |

Median of per-repetition values, [min, max].

## Limits

- Compare arms only within a session. The host was faster than in the first round.
- With 4 vCPUs the emulator is itself short of CPU time, which adds late timers to every arm.

## Files

`3cpu/` and `4cpu/`: one JSON file per run, `session.json`, and the scheduler lines of the guest's
kernel log. [`comparison.txt`](comparison.txt) has all comparisons.
