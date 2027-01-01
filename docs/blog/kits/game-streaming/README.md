# Kit: software encoding for game streaming

```bash
sudo apt-get install -y libx264-dev && make -C ../common bin/frameenc
sudo python3 run.py --gthulhu ../../../../main
```

Six arms, 5 repetitions of 60 s: about 45 minutes. See [the shared rules](../README.md).

## Question

A streaming host must encode each frame before the next one is due, while other threads
of the same process and other jobs use the CPU. Does naming the encoder threads help?

## Design

```text
gthulhu-bench/latency   frameenc    2 "frame-enc" threads: one frame per 1/fps, x264 slice threads
                                    nproc "helper" threads: 20 ms of CPU, 20 ms pause
gthulhu-bench/batch     batchburn   2 x nproc processes that never sleep
```

- **Real:** x264, `ultrafast` and `zerolatency`, encoding generated moving frames.
- **Simulated:** capture and the helper threads. No game, GPU, network or input path.
- **Scope:** *software* encoding only. Cloud gaming services normally encode in the GPU,
  where this kit says nothing.

The arms are those of the [game server kit](../game-server), with the encoder threads as
the critical ones.

| Metric | Meaning |
|---|---|
| `frame_p50/p99/p999_us` | frame due → last byte encoded |
| `late_pct` | frames not done when the next one is due |
| `helper_units_per_s`, `batch_units_per_s`, `batch_rel_pct` | as in the game server kit |

## Emulated sessions

Labeled reference data: [before `cpu.weight` support](emulated-20261228), and with it
([Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34), not merged) in a
[first](emulated-20261228-cpu-weight) and a [second round](emulated-20261228-cpu-weight-2). The second
is the one for that pull request. A [third](emulated-20261230-cpu-weight-3) tests
further rules and user mode ([results](../third-round.md)). After review, all three
pull requests were measured again in a [fourth round](../fourth-round.md), which replaces the earlier ones for them. The [plan](../weight-plan.txt) was committed before each round. Parameters:
`--width 480 --height 270 --fps 30 --enc-threads 2 --reps 5 --warmup 10 --duration 60`.
