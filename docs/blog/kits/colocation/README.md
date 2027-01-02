# Kit: co-location interference

```bash
sudo python3 run.py --gthulhu ../../../../main
```

Nine arms, 5 repetitions of 60 s: about an hour. See [the shared rules](../README.md).

## Design

```text
gthulhu-bench/latency   latprobe    2 threads, each: every 1 ms, 200 us of CPU
gthulhu-bench/batch     batchburn   2 x nproc processes that never sleep
outside both            Gthulhu, strategy server, harness
```

- **The probe** needs 0.4 CPU in total, 10% of a 4-CPU machine, so any queueing
  comes from scheduling and not from lack of capacity. It uses no network or disk.
- **The batch side** always has more runnable processes than CPUs.
- **Both sides are always reported together.** Latency alone can be bought by
  starving the batch jobs; `batch_units_per_s` shows the price.

| Metric | Meaning |
|---|---|
| `resp_p50/p99/p999_us` | request due → finished: what a client sees |
| `wake_p99_us` | request due → thread running: the scheduler's share |
| `batch_units_per_s` | fixed-size work units finished per second |
| `batch_rel_pct` | the same, relative to `eevdf-weighted` |

A repetition has 120,000 requests, so p99.9 rests on 120 samples. Do not quote
anything beyond p99.9 except the maximum.

## Reading the result

1. Compare `eevdf-solo` and `gthulhu-solo` first. A difference there is the cost
   of the scheduler itself, or of the platform.
2. `gthulhu-kernel` shows Gthulhu without a policy. A build without
   [Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34) ignores cgroup weights, so it
   may well be *worse* than `eevdf-weighted`.
3. Then the headline: `gthulhu-kernel-boost` against `eevdf-weighted` and
   `eevdf-idle`, latency and throughput. If the `[min, max]` ranges overlap, there
   is no demonstrated difference.
4. If `eevdf-weighted` is already as good as `eevdf-solo`, the batch jobs cost the
   service nothing under EEVDF, and no scheduler can improve its latency here. Say so.

## Variations

`--service-us 50` or `2000` for shorter or longer requests; `--threads $(nproc)
--service-us 600` for a loaded service; `--batch-ws-kb 4096` to add cache
pressure, which no CPU scheduler can remove; `--priority 10` for the
non-preemptive boost.

**Set `--slice-us` above the longest CPU burst of a boosted thread**, backlog included.
Without [Gthulhu/qumun#33](https://github.com/Gthulhu/qumun/pull/33), kernel mode makes a boosted
thread that outlives its slice wait for a whole slice of a batch job.

## Emulated sessions

Labeled reference data, not for the bare-metal tables:
[before the fix](emulated-20261227), [with it](emulated-20261227-fix),
[with a free host CPU](emulated-20261227-fix-3cpu),
[across priority levels](emulated-20261227-levels),
[the ported fix and further improvements](emulated-20261227-improvements),
`cpu.weight` support in a [first](emulated-20261228-cpu-weight) and a
[second round](emulated-20261228-cpu-weight-2) (the code of that pull request), a
[third round](emulated-20261230-cpu-weight-3) with further rules and user mode ([results](../third-round.md)), and the
[evidence for the cause](emulated-20261227-diagnosis).
After review, all three
pull requests were measured again in a [fourth round](../fourth-round.md), which replaces the earlier ones for them.
