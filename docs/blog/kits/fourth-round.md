# Fourth round: all three pull requests with their review fixes

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**
>
> QEMU 8.2.2 (TCG), guest kernel 7.0.0-56-generic, one guest with 3 and one with 4 vCPUs on a 4-CPU container.
> No bare-metal measurement exists.

31 December 2026 and 1 January 2027. 1,015 runs and 16 traced runs, all valid, no ejections. The reviews of Gthulhu/qumun#33 and #34 found
defects in every build measured before. This round measures the fixed code with the same criteria, workloads and number of repetitions. Builds, arms and
seeds were committed in the [plan](weight-plan.txt) before the first run, and no code or parameter changed after that. Results for 3 / 4 vCPUs.

| Pull request | Code | Runs | Against its criteria |
|---|---|---:|---|
| [Gthulhu/qumun#33](https://github.com/Gthulhu/qumun/pull/33) | `72b2da1` | 175 | **Missed** in all three sessions: p99.9 is not 10% below EEVDF in both guests. [Results](colocation/emulated-20261231-review-fixes-33) |
| [Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34) | `9516db2` | 340 | **Questions 1 to 3: yes.** Results: [game server](game-server/emulated-20261231-review-fixes-34), [encoder](game-streaming/emulated-20261231-review-fixes-34), [RocksDB](rocksdb/emulated-20261231-review-fixes-34), [co-location](colocation/emulated-20261231-review-fixes-34) |
| [Gthulhu/qumun#35](https://github.com/Gthulhu/qumun/pull/35) | `9e64f93` | 500 | **5 of 9 met, 4 missed.** Below |

**The review fixes themselves changed little that we can measure.** #33 and #34 ran next to the code that was reviewed, and no p99 or p99.9 comparison
shows a difference in both guests. For #35 there is no such arm.

# #35: equal weights, batch protection, user mode

"#34" is the fixed #34 in the same sessions. What the rules are is in the [third round](third-round.md#the-rules-under-test), which this one replaces.
The superseded column comes from sessions of another day, so small differences to it mean nothing.

## Criteria, kernel mode

| # | Criterion, against EEVDF with weights unless noted | Now (`9e64f93`) | | Superseded (`1ae960b`) |
|---:|---|---|---|---|
| 1 | RocksDB p99.9 without a policy at most +10% | −47% / −32% | met | −33% / −16%, met |
| 2 | The same at least 10% below #34, in 8 of 10 repetitions, 3 vCPUs | 6 of 10, median −16% | **missed** | 8 of 10, −23%, met |
| 3 | At most 3 waits for a CPU of 10 ms or more in 12 traces without a policy | 2, both in one run | met | 1, met |
| 4 | Batch work at least 90% | game server −17% (4 vCPUs, no policy) and −10.6% (3, policy); the other 10 values pass | **missed** | 4 of 12 values too low, missed |
| 5 | Batch work in co-location at least 97% | −2% / +2%, with a policy −2.5% / +2% | met | down to −5%, missed |
| 6 | Helper work at least 95% | encoder −5.5% (4, policy); the other 7 pass | **missed** | 2 of 8 too low, missed |
| 7 | p99 with a policy at most 10% above #34 | game server +10.5% (3); the other 7 pass | **missed** | +26% there, missed |
| 8 | No game-server run without a policy with 50% late ticks | at most 1.7% | met | at most 19%, met |
| 9 | At most 1 wait of 10 ms or more per traced run with a policy | 1 in one run, 0 in three | met | 0 in 4 runs, met |

The script's output is in [fourth-round-criteria.txt](fourth-round-criteria.txt).

## What the burst rules bring

- **p99 against #34 is a tie in seven of eight comparisons.** The eighth, the game server with a policy, is 11% worse with 3 vCPUs and a tie with 4. None is better.
- **RocksDB's p99.9 without a policy, the reason for the rules,** is 16% / 11% below #34, which misses criterion 2. The traces again show few long waits: 2 in 12 runs. The 27 waits we compare with are from #34 before its review fixes; the fixed #34 was not traced.
- **Helper threads get 5% to 14% less work than with #34** in all eight comparisons. They still have at least 94% of what EEVDF gives them.
- **Gate A again shows no reliable gain for batch jobs.** Against the same build without it, batch work changed by +17% / −12% (game server), +9% / +4% (encoder), +3% / 0% (RocksDB) and 0% / +2% (co-location), and p99 is a tie in all four cases.

## Kernel mode: the comparisons

Change of the median. "Better": at least 10% lower *and* at least 80% of the repetitions lower, in *both* guests. "Worse" is the mirror image.

| | | p99 against EEVDF with weights | p99.9 | p99 against #34 | p99.9 |
|---|---|---:|---:|---:|---:|
| Game server | policy | −56% / −52%: **better** | −72% / −65% | +11% / +4%: inconclusive, worse with 3 | −11% / +20% |
|  | no policy | −57% / −46%: **better** | −70% / −64% | −9% / +1%: tie | −9% / +3% |
| Encoder | policy | −57% / −49%: **better** | −69% / −44% | +6% / −4%: tie | +4% / −16% |
|  | no policy | −52% / −40%: **better** | −61% / −29% | +8% / 0%: tie | +9% / +14% |
| RocksDB | policy | −50% / −19%: **better** | −54% / −30% | −10% / −1%: tie | −4% / +3% |
|  | no policy | −34% / −20%: **better** | −47% / −32% | −3% / −4%: tie | −16% / −11% |
| Co-location | policy | +12% / −3%: tie | −9% / 0% | −8% / −9%: tie | −14% / −11% |
|  | no policy | +19% / +2%: inconclusive, worse with 3 | +16% / +5% | +8% / −7%: tie | +11% / −8% |

## Threads that fall behind

The superseded sessions had two game-server runs with a tick p99 of 221 and 254 ms (no policy, 4 vCPUs). **This time there was none:** the highest of the 10 runs was 17 ms. That does not show that the problem is gone. It starts when the machine is so slow that a tick thread misses its period, and the guest was probably faster in these sessions: EEVDF's median p99 with 4 vCPUs was 28 ms and not 65 ms. The review fixes do not change the two rules.

## Open review finding

The [review of #35](https://github.com/Gthulhu/qumun/pull/35#pullrequestreview-6576438811) found that the equal-weight rule can end a slice for a task that may not run on that CPU. `nextDSQ` returns the first task of the shared queue without a look at its CPU affinity. The tick then clears the slice of the running task, and the CPU only switches to another long-running one. The reviewer measured about 3 times as many switches in a VM. **This is not fixed in the measured code.** Without the equal-weight rule nothing clears a slice in the middle. From reading the code, #34 has a smaller form of it: at the end of a slice, such a task can keep the running one from being extended. That has not been tested.

## User mode

There were no criteria for it.

| | | p99 against #34 | p99.9 | p99 against EEVDF with weights | Batch work against EEVDF |
|---|---|---:|---:|---:|---:|
| Game server | policy | −8% / −6%: tie | −17% / −16% | −31% / −27%: **better** | −44% / −34% |
|  | no policy | −99.9% / −71%: **better** | −99.8% / −68% | +20% / −18%: tie | −38% / −29% |
| Encoder | policy | −36% / −24%: inconclusive, better with 4 | −39% / −19% | +17% / +10%: inconclusive, worse with 3 | −42% / −36% |
|  | no policy | −69% / −64%: **better** | −71% / −60% | −9% / +4%: tie | −23% / −32% |
| RocksDB | policy | −22% / −34%: **better** | −73% / −83% | +42% / +29%: **worse** | −49% / −34% |
|  | no policy | −52% / −48%: **better** | −86% / −87% | +17% / +22%: **worse** | −41% / −36% |
| Co-location | policy | −93% / −90%: **better** | −94% / −94% | +142% / +54%: **worse** | −29% / −21% |
|  | no policy | −98% / −93%: **better** | −97% / −92% | +133% / +41%: **worse** | −26% / −18% |

- **Against #34 it is better in six of eight comparisons** and worse in none. It was better in all eight before.
- **Against EEVDF it is further behind than in the superseded sessions,** above all in co-location: p99 was +33% / +27% with a policy and +11% / +43% without. Batch jobs pay 18% to 49%, before 13% to 47%.
- **We do not know why.** The review fixes changed user mode: a priority task again only preempts what runs on its previous CPU, as on `main`. That cannot be all, because runs without a policy got worse too. The scheduler process also used more CPU, 30% to 50% of one, in the new build and in #34 alike. The reviewed build was not an arm, so the fixes and the slower or faster days cannot be told apart.

## Not verified

- **Bare metal:** nothing has been measured there.
- **#35 without the two burst rules** has not been measured. In kernel mode #34 is close to it; the deadline fix is the difference.
- **Why user mode fell back** against EEVDF.
- One of the boosted RocksDB user-mode runs has a p99.9 of 138 ms. Unexplained.
- 15 ms, the limit of gate A, is fitted to the helper bursts of these kits. Other programs will differ.

## Files

[Game server](game-server/emulated-20261231-review-fixes-35), [encoder](game-streaming/emulated-20261231-review-fixes-35),
[RocksDB with the traces](rocksdb/emulated-20261231-review-fixes-35), [co-location](colocation/emulated-20261231-review-fixes-35).
