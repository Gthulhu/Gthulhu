# Third round: preemption between equal weights, batch protection, user mode

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**
>
> QEMU 8.2.2 (TCG), guest kernel 7.0.0-56-generic, one guest with 3 and one with 4 vCPUs on a 4-CPU container.
> No bare-metal measurement exists.
>
> **Superseded.** The code changed after review. The current results are in [fourth-round.md](fourth-round.md).

30 December 2026. 500 runs, all valid, no ejections. The builds, arms, seeds and criteria were committed in the
[plan](weight-plan.txt) before the first run, and no code or parameter changed after that. "New" is qumun `1ae960b`,
"before" is `db1ba78` ([Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34)).

**Five of nine criteria are met, four are not, and there is a regression that we can explain:** threads that fall
behind lose their right to preempt. The long waits of RocksDB are gone, as intended. User mode is much better than before,
but still behind kernel mode and, in most cases, behind EEVDF.

## The rules under test

1. **Equal weights.** A task preempts one of similar weight whose burst is at least 5 ms longer (counted to 40 ms), once
   that one has had the CPU for 5 ms.
2. **Stale deadlines.** A running task whose slice is extended is brought up to the global vruntime.
3. **Gate A.** A task whose previous burst took 15 ms or more, or whose current one has reached 40 ms, preempts nothing.

A burst is the CPU time a task uses between two sleeps. User mode now uses `cpu.weight` and the same rules.

## Criteria, kernel mode

Medians against EEVDF with weights unless noted, 3 / 4 vCPUs. **Bold** misses the criterion.

| # | Criterion | | Result | |
|---:|---|---|---:|---|
| 1 | RocksDB p99.9 without a policy at most 10% above EEVDF | | −33% / −16% | met |
| 2 | The same at least 10% below "before", 8 of 10 repetitions, 3 vCPUs | | 8 of 10, median −23% | met |
| 3 | At most 3 waits for a CPU of 10 ms or more in 12 traces (before: 27) | | 1 | met |
| 4 | Batch work at least 90% | game server, no policy | +2% / **−12%** | **missed** |
| | | game server, policy | +4% / **−19%** | |
| | | encoder, no policy | +4% / **−29%** | |
| | | encoder, policy | +5% / +14% | |
| | | RocksDB, no policy | −4% / −7% | |
| | | RocksDB, policy | **−12%** / +2% | |
| 5 | Batch work in co-location at least 97% | no policy | 0% / **−4%** | **missed** |
| | | policy | −1% / **−5%** | |
| 6 | Helper work at least 95% | game server, no policy | +3% / +2% | **missed** |
| | | game server, policy | −3% / **−6%** | |
| | | encoder, no policy | +1% / **−6%** | |
| | | encoder, policy | −5% (−4.9%) / +4% | |
| 7 | p99 with a policy at most 10% above "before" | game server | **+26%** / +4% | **missed** |
| | | encoder, RocksDB, co-location | −3% to +2% | |
| 8 | No game-server run without a policy with 50% late ticks | | at most 19% | met |
| 9 | At most 1 wait of 10 ms or more per traced run with a policy | | 0 in 4 runs | met |

**How far to trust the misses.** With 4 vCPUs, batch work in the game server and encoder cases differs by a factor of 1.3 to 3.2 between runs of the *same* arm, and
helper work moves with it (correlation 0.99 or more at the median arm). So the whole guest was slower in some runs.
In the RocksDB traces, one and the same build did between 831 and 1,333 units of batch work per CPU second. Medians of five such runs are weak,
in both directions: the +14% is no more reliable than the −29%. The +26% of criterion 7 is a median too; the ranges
overlap (8.8 to 17.3 ms before, 9.2 to 15.2 ms now) and 2 of 5 repetitions were lower. This was only seen afterwards. The
criteria stay missed.

## Kernel mode: the comparisons

Change of p99 and p99.9, 3 / 4 vCPUs. "Better": median at least 10% lower *and* at least 80% of the repetitions lower, in *both* guests.

| | | p99 against EEVDF with weights | p99.9 | p99 against "before" | p99.9 |
|---|---|---:|---:|---:|---:|
| Game server | policy | −74% / −72%: **better** | −86% / −75% | +26% / +4%: tie | +9% / +9% |
| | no policy | −74% / −38%: inconclusive | −83% / −26% | +13% / **+73%**: inconclusive, worse with 4 | +21% / +71% |
| Encoder | policy | −48% / −46%: **better** | −47% / −56% | 0% / +1%: tie | −6% / −7% |
| | no policy | −38% / −40%: **better** | −37% / −49% | −5% / +2%: tie | −11% / +2% |
| RocksDB | policy | −39% / −4%: inconclusive | −35% / −17% | −1% / +2%: tie | −7% / +1% |
| | no policy | −34% / −7%: inconclusive | −33% / −16% | −19% / −2%: inconclusive | −23% / +1% |
| Co-location | policy | +2% / −8%: tie | −3% / −39% | −4% / −4%: tie | −4% / 0% |
| | no policy | −17% / +5%: tie | +6% / −30% | −23% / −16%: inconclusive, better with 4 | +7% / −18% |

**What each rule contributes.** Without gate A (`equal-only`), RocksDB's p99.9 is already 19% below "before" with 3 vCPUs.
Gate A was meant to protect batch jobs. Against `equal-only`, batch work changed by +2% / +26% (game server), +11% / −10% (encoder),
+9% / −6% (RocksDB) and +1% / +7% (co-location). With the noise above, that shows no reliable gain.

## The regression: threads that fall behind

Without a policy and with 4 vCPUs, two of five game-server runs had a p99 of 221 and 254 ms. "Before" had 14 to 35 ms in all
five. The build without gate A also had one of 149 ms, so gate A is not the only cause.

We ran 18 more, traced and outside the plan ([`diagnosis/`](game-server/emulated-20261230-cpu-weight-3/diagnosis)):
6 seeds, each with the new build, "before" and EEVDF. Two of the six new ones are again at 242 and 243 ms. "Before"
has 28 to 126 ms, EEVDF 69 to 143 ms.

**The cause.** A tick normally takes 4 ms of CPU. When the guest slows down, a tick thread misses its period and works off the
backlog without sleeping. Its burst grows past 15 ms, and to the rules it now looks like a batch job:

- gate A no longer lets it preempt anything, so it waits for whole slices;
- the equal-weight rule lets the helper threads of its own Pod, whose bursts are shorter by then, take the CPU from it.

Both make it later still. Three runs at about the same guest speed (a tick thread needs the same CPU time) as the slow run show it:

| Traced run | Tick p99 | Waiting time of tick threads in a long burst | CPU lost to helpers in a long burst |
|---|---:|---:|---:|
| New, seed 2 | 243 ms | 5.7 s | 866 times |
| Before, seed 1 | 43 ms | 0.8 s | 54 times |
| Before, seed 4 | 34 ms | 0.8 s | 42 times |
| Before, seed 6 | 38 ms | 0.6 s | 35 times |

Tick threads in a *short* burst wait less than before (mean 0.31 to 0.41 ms, before 0.49 to 0.75 ms). So the rules
do what they should until a thread falls behind. **A policy prevents it:** p99 with one is 18 ms.

This is a flaw of the idea and not of the emulator: the length of a burst cannot tell a late thread from a batch job.
A slow guest only triggers it. A busy real machine could as well.

## User mode

There were no criteria for it. The same numbers, medians, 3 / 4 vCPUs:

| | | p99 against "before" | p99.9 | p99 against EEVDF with weights | Batch work against EEVDF |
|---|---|---:|---:|---:|---:|
| Game server | policy | −27% / −33%: **better** | −31% / −35% | −71% / −69%: **better** | −20% / −22% |
| | no policy | −67% / −99%: **better** | −52% / −98% | −58% / −33%: tie | −16% / −26% |
| Encoder | policy | −19% / −18%: **better** | −21% / +13% | +23% / +13%: **worse** | −31% / −30% |
| | no policy | −33% / −34%: **better** | −76% / −43% | +9% / +4%: tie | −13% / −37% |
| RocksDB | policy | −25% / −34%: **better** | −76% / −84% | +56% / +31%: **worse** | −47% / −28% |
| | no policy | −48% / −46%: **better** | −81% / −88% | +18% / +24%: **worse** | −35% / −25% |
| Co-location | policy | −96% / −88%: **better** | −96% / −91% | +33% / +27%: inconclusive, worse with 3 | −18% / −21% |
| | no policy | −97% / −91%: **better** | −97% / −94% | +11% / +43%: inconclusive, worse with 3 | −17% / −30% |

- **Better than before in all eight comparisons.** "Before" ignored `cpu.weight` in user mode.
- **Batch jobs pay 13% to 47%** against EEVDF. The scheduler process alone uses 22% to 39% of a CPU in the game-server runs.
- **p99 is higher than in kernel mode in every case,** by 9% to 154%.
- One game-server run without a policy with 4 vCPUs had 74% late ticks, so it would miss criterion 8.

## Checked on the final build

`common/vng-check.sh` (attach, detach, ejection, both modes): 30 of 30 checks pass.

## Not verified

- **Review findings.** The reviews of Gthulhu/qumun#33 and #34 found defects that every Gthulhu build measured here contains, among them
  a race in the cgroup totals, an inverted weight for very light nested cgroups, and a gap in the starvation check. They are fixed since, and
  the [fourth round](fourth-round.md) measured the fixed code.
- **Bare metal:** nothing has been measured there.
- `SCHED_FIFO` and `nice 19` were not arms in this round.
- 15 ms is fitted to the helper bursts of these kits (17 to 22 ms). Other programs will differ.
- Boosted RocksDB trace 2 has a get p99.9 of 51 ms without a wait for a CPU or for another thread of 10 ms or more. Unexplained.
- An earlier user-mode build was ejected once, 5 s after it attached. The cause is unknown. It did not recur in 200 user-mode
  runs of the new and the #34 build here, nor in 46 attaches and 14 kit runs before.
- With 4 vCPUs the guest uses every CPU of the host. A few short status checks and analyses ran next to those sessions.

## Correction to the plan

It says 41 attaches of later builds without an ejection. It was 46. The plan itself is unchanged.

## Files

Each case has its runs, tables and all comparisons: [game server](game-server/emulated-20261230-cpu-weight-3),
[encoder](game-streaming/emulated-20261230-cpu-weight-3), [RocksDB](rocksdb/emulated-20261230-cpu-weight-3),
[co-location](colocation/emulated-20261230-cpu-weight-3). [`common/r3crit.py`](common/r3crit.py) applies the criteria. It was
written before the results; criteria 3 and 9 come from the traces.
