# Kit: game server tick loop

```bash
sudo python3 run.py --gthulhu ../../../../main
```

Six arms, 5 repetitions of 60 s: about 45 minutes. See [the shared rules](../README.md).

## Question

A game server has threads with a deadline (the tick) and threads without one (saves,
compression, logging) **in the same process**, and batch jobs next to it. A cgroup weight
covers the whole Pod, so it cannot say which thread of it matters. Does naming the tick
threads in a Gthulhu policy help, and does it help more than what Linux offers per thread?

## Design

```text
gthulhu-bench/latency   gameserver  2 "game-tick" threads: every 15.6 ms (64 Hz), 4 ms of CPU
                                    nproc "helper" threads: 20 ms of CPU, 20 ms pause
gthulhu-bench/batch     batchburn   2 x nproc processes that never sleep
```

- **Simulated:** the tick is a fixed, repeatable sequence of CPU work, from half to
  one and a half times the mean, and double on every 64th tick. No game engine, network
  or players.
- **An assumption, not a finding:** the number and duty cycle of the helpers. We found no
  published profile of helper threads in game servers. Use `--bg-threads 0` for a server
  without them; then the case is the same as [co-location](../colocation).

| Arm | Tick threads | Helpers |
|---|---|---|
| `eevdf-solo` | default, no batch | default |
| `eevdf-weighted` | default | default |
| `eevdf-nice` | default | nice 19 |
| `eevdf-fifo` | `SCHED_FIFO` | default |
| `gthulhu-kernel` | no policy | default |
| `gthulhu-kernel-boost` | priority 1 | default |

`eevdf-nice` and `eevdf-fifo` count as much as `eevdf-weighted`. The first needs a
change in the server but no privilege; the second needs `CAP_SYS_NICE`.

| Metric | Meaning |
|---|---|
| `tick_p50/p99/p999_us` | tick due → tick finished |
| `overrun_pct` | ticks not finished when the next one is due |
| `start_p99_us` | tick due → tick begins |
| `helper_units_per_s` | 1 ms work units done by the helpers |
| `batch_units_per_s`, `batch_rel_pct` | as in the other kits |

Always read the last two rows with the first ones: a boost moves CPU time, it does not
create any.

## Emulated sessions

Labeled reference data: [before `cpu.weight` support](emulated-20261228), and with it
([Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34), not merged) in a
[first](emulated-20261228-cpu-weight) and a [second round](emulated-20261228-cpu-weight-2). The second
is the one for that pull request. A [third](emulated-20261230-cpu-weight-3) tests
further rules and user mode ([results](../third-round.md)). After review, all three
pull requests were measured again in a [fourth round](../fourth-round.md), which replaces the earlier ones for them. The [plan](../weight-plan.txt) was committed before each round. Parameters:
`--hz 64 --tick-us 4000 --matches 2 --reps 5 --warmup 10 --duration 60`.
