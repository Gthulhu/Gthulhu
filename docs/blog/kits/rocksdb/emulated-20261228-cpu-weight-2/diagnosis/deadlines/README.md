# Why extended threads win every deadline comparison

**QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements.**
QEMU 8.2.2, 3 vCPUs, guest kernel 7.0.0-56-generic. These are diagnostic runs with a build that logs deadlines
(`logging.patch` on qumun `db1ba78`), not measurements: logging adds work. RocksDB case, no policy, 8 runs of 60 s.
All 8 are in `runs.txt`, whose columns are those of the kit's summary.

`step0-criteria.txt` was written before the first run. The hypothesis was that credit at wakeup puts background threads
so far ahead that they are extended past waiting readers. **It is wrong:** both criteria hold in 10 of the 113 waits of
10 ms or more, not in 80%.

What the log shows instead: the global vruntime advances 53 to 82 s per second, because it follows the very light batch
tasks. A thread is brought up to it when it is queued. A running thread whose slice is extended is not queued, so its
deadline stays where it was and looks ever earlier: up to 48 s of vruntime in `step0.txt`.

`what_if.txt` has, for each wait, when each rule would first have found a CPU (ms after the wait began; null: never).
These are single decisions replayed on the log, not simulations. Within 3 ms:

| Rule | Runs 1-7 (28 waits) | Run 8 (85 waits) | All (113) |
|---|---:|---:|---:|
| Literal: preempt if the deadline is earlier | 1 | 0 | 1 |
| Same, with the runner brought up to the global vruntime | 4 | 22 | 26 |
| Waiter's burst under 5 ms, and runner's burst 5 ms longer | 20 | 25 | 45 |
| Runner's burst 5 ms longer, bursts counted up to 40 ms | 28 | 62 | 90 |

In run 8 the readers fell behind and p99 rose to 75 ms. Their bursts grew to as much as 157 ms, so a fixed limit of 5 ms
shuts them out when they need the CPU most.

The traces (about 60 MB) are not in the repository. `kvtrace.sh` in `../no-policy` made them.
