# Kit: RocksDB requests next to compaction

```bash
sudo apt-get install -y librocksdb-dev && make -C ../common bin/kvstore
sudo python3 run.py --gthulhu ../../../../main
```

Six arms, 5 repetitions of 60 s: about 45 minutes. See [the shared rules](../README.md).

## Question

RocksDB compacts in threads of the process that serves requests, so Pod-level settings
cannot separate the two. RocksDB has its own answer, a lower CPU priority for the
compaction threads (`LowerThreadPoolCPUPriority`, which is nice 19). Does boosting the
request threads with Gthulhu do as well, without changing the application?

## Design

```text
gthulhu-bench/latency   kvstore     2 "kv-read" threads: a request of --gets lookups every --interval-us
                                    1 "kv-write" thread: --writes-per-s updates
                                    nproc "rocksdb:low" threads: compaction, owned by RocksDB
gthulhu-bench/batch     batchburn   2 x nproc processes that never sleep
```

- **Real:** the RocksDB library, its compaction and its threads.
- **Simulated:** the clients, which call the library directly at a fixed rate, without a network.
- **Forced:** buffers and levels are very small, so that compaction runs all the time
  with a 60,000-key database. A default configuration compacts in bursts.
- The files are in `/dev/shm`: threads compete for CPU, never for a disk. On real
  storage a CPU scheduler can only affect the CPU part.
- Every run starts from a copy of the same filled database.

The arms are those of the [game server kit](../game-server), with the readers and the
writer as the critical threads and compaction as the helpers.

| Metric | Meaning |
|---|---|
| `get_p50/p99/p999_us` | request due → all its lookups done |
| `put_p99_us` | write due → written |
| `l0_files`, `pending_compaction_bytes` | compaction debt at the end of the run |
| `batch_units_per_s`, `batch_rel_pct` | as in the other kits |

A lower latency with a growing compaction debt is borrowed, not won: RocksDB slows
writes down later.

## Emulated sessions

Labeled reference data: [before `cpu.weight` support](emulated-20261228), and with it
([Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34), not merged) in a
[first](emulated-20261228-cpu-weight) and a [second round](emulated-20261228-cpu-weight-2). The second
is the one for that pull request. A [third](emulated-20261230-cpu-weight-3) tests
further rules and user mode ([results](../third-round.md)). After review, all three
pull requests were measured again in a [fourth round](../fourth-round.md), which replaces the earlier ones for them. The [plan](../weight-plan.txt) was committed before each round. Parameters:
`--interval-us 10000 --gets 4 --writes-per-s 1500 --reps 5 --warmup 10 --duration 60`.
