# Integration cases: ranked list

Candidates beyond the first three (co-location, LLM serving, telecom UPF), with the
evidence for each, how well Gthulhu fits, and what was measured. Written December 2026.

How to read the evidence:

- **Measured** means a kit in this directory was run. All of it is from an emulated machine.
- **Read** means the source itself was opened. **Excerpt** means only a search excerpt was
  seen; check the original before quoting it.
- **Speculation** is marked as such.

## What Gthulhu can add

Kubernetes sets CPU weights per Pod and container. They cannot tell apart two threads *of the
same process*. Gthulhu can: a policy selects threads by name and gives them a priority that
preempts (levels 0-9) and a time slice. So the promising cases have:

1. a few long-lived threads with a deadline, that sleep between short bursts of work;
2. CPU-heavy threads without a deadline in the same Pod;
3. shared CPUs, because with dedicated cores there is nothing to schedule.

Four things rule a case out or weaken it:

- **Linux has per-thread tools as well.** `nice` needs a change in the application but no
  privilege. `SCHED_FIFO` needs `CAP_SYS_NICE`. A case must be compared with these, not only with
  Pod weights. What Gthulhu can add to them is operation from outside: no change to the
  application, no privilege in the Pod, one policy per node. That advantage is not unique either: a
  privileged agent on the node could run `renice` or `chrt` on the same threads.
- **CPU requests lose their weight on a node with Gthulhu.** Every thread without a policy
  competes as an equal.
- **Policies arrive by polling, every 5 seconds by default,** and match thread IDs in kernel
  mode. A process that lives for a second never gets one.
- **Only the CPU is scheduled.** Disk, network, GPU, cache and memory bandwidth are not.

## Ranking

| # | Case | Evidence that the pain is real | Fit | Status |
|---:|---|---|---|---|
| 1 | [Game servers](#1-game-servers) | Good for noisy neighbours; none for helper threads | Good | Measured: beats weights, ties with `nice` and `SCHED_FIFO` |
| 2 | [Software encoding: live and game streaming](#2-software-encoding-live-and-game-streaming) | Fair: user guidance, vendor material | Good for software encoding, none for GPU encoding | Measured: beats weights and `nice`, not `SCHED_FIFO` |
| 3 | [Databases: requests against compaction](#3-databases-requests-against-compaction) | Strongest | Mixed: threads share locks | Measured: beats weights at p99, **bad p99.9** |
| 4 | [WebRTC media servers](#4-webrtc-media-servers) | Fair for latency, none for interference | Probably good | Not measured |
| 5 | [Inference at the edge](#5-inference-at-the-edge) | Fair | As LLM serving | Not measured |
| 6 | [Games on the desktop](#6-games-on-the-desktop) | Good, for another scheduler | Weak | Not measured |
| – | [CI, system Pods, trading, robotics, anti-cheat](#rejected) | Mostly real | Poor | Rejected |

The order weighs evidence, fit and the measured result. It is a judgement.

## Built and measured

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal
> measurements.** QEMU 8.2.2, guests with 3 and 4 vCPUs, guest kernel 7.0.0-56-generic, 5
> repetitions of 60 s per arm and guest.

The rule was fixed before measuring: "better" needs a median p99 at least 10% lower *and* at least
4 of 5 repetitions lower, in *both* guests; "worse" is the mirror image; anything else is a tie or
inconclusive. The Gthulhu build includes [Gthulhu/qumun#33](https://github.com/Gthulhu/qumun/pull/33), which is not merged.

Change of p99 with the critical threads boosted, 3 vCPUs / 4 vCPUs. Negative is better for Gthulhu.

| Case (p99 of) | against Kubernetes weights | against helpers at `nice 19` | against `SCHED_FIFO` |
|---|---:|---:|---:|
| [Game server](kits/game-server/emulated-20261228) (tick) | −44% / −55%: **better** | 0% / −8%: tie | +1% / −1%: tie |
| [Encoding](kits/game-streaming/emulated-20261228) (frame) | −55% / −48%: **better** | −20% / −29%: **better** | +11% / +20%: inconclusive, worse with 4 |
| [RocksDB](kits/rocksdb/emulated-20261228) (get) | −38% / −28%: **better** | −31% / −9%: inconclusive | +1% / +14%: inconclusive, worse with 4 |

The other side of the same runs, *also QEMU TCG emulated environment, relative comparison only*:

| Case | p99.9 against `nice 19` | Helper work against weights | Batch work against weights |
|---|---:|---:|---:|
| Game server | +5% / −31% | −24% / −35% | +27% / +34% |
| Encoding | −30% / −38% | −46% / −42% | +71% / +36% |
| RocksDB | **+116% / +41%** | more compaction debt | +53% / +38% |

What this shows:

- **Weights are not enough inside a Pod.** In all three cases, naming the threads that matter beats
  Pod weights, in both guests and in 5 of 5 repetitions. In the co-location case, where every
  thread of the service matters, the same build only reached parity.
- **It is the naming that helps, not Gthulhu's scheduler.** `SCHED_FIFO` on the same threads was as
  good or better everywhere, and it cost the helpers and the batch jobs next to nothing (in
  RocksDB, some compaction debt). The case for Gthulhu is operational: from outside, without privileges in the Pod.
- **The wrong work is slowed down.** The helpers belong to the important Pod, yet they lose to batch
  jobs, because Gthulhu ignores `cpu.weight`.
- **Locks turn this into a latency problem.** In RocksDB, boosted readers waited 10 to 48 ms for threads
  without a boost that were queued behind batch jobs. A [trace](kits/rocksdb/emulated-20261228#why-p999-is-bad-the-lock-holder-waits-for-a-cpu) shows it.
- **Without a policy it can break a service.** The game server fell about 20 seconds behind in 5 of 5
  repetitions with 4 vCPUs.

### 1. Game servers

**Workload.** A dedicated server simulates a match in a loop with a fixed rate, 20 to 128 times a
second. Studios and hosting companies run many per machine, often on Kubernetes with
[Agones](https://agones.dev). A tick that ends late is lag for every player.

**Evidence.** The problem is documented:

- [Meterstick](https://www.arxiv.org/abs/2112.06963) (excerpt) measured Minecraft-like servers with a 50 ms tick: cloud
  deployment is a significant source of variability, with peak latency 20.7 times the mean in the
  worst case.
- [Agones](https://1-42-0.agones.dev/site/docs/advanced/limiting-resources/) (excerpt) documents CPU requests and limits for game servers. The usual advice is a
  dedicated node pool, that is, no sharing.
- Hosting companies describe noisy neighbours ([Gameye](https://gameye.com/glossary/noisy-neighbour/), [Supercraft](https://supercraft.host/wiki/hosting/noisy-neighbor-effect-lag/); excerpts). This is
  marketing, without data.

**Speculation:** that helper threads in the server process are a common cause. We found no
published profile. The kit assumes them.

**Fit: good.** Few long-lived named threads that sleep between ticks.

### 2. Software encoding: live and game streaming

**Workload.** A frame must be encoded before the next one is due: a player who streams with OBS, a
cloud gaming host, a live transcoder.

**Evidence.** [OBS](https://obsproject.com/forum/threads/high-cpu-usage-high-encoding-taking-too-long-to-encode-read-this-first.23334) (excerpt) tells users that a game can starve its encoder, and offers a process
priority setting. Papers on cloud gaming report interference between games on one server
([GAugur](https://nbjl.nankai.edu.cn/_upload/article/files/b8/df/788a01c9442a8597ae8379cb37f1/2051df30-080f-4224-bdde-ceef114596e4.pdf), [CoCG](https://www.cs.sjtu.edu.cn/~lichao/publications/CoCG_Fine-grained_IPDPS-2024-Wang.pdf); excerpts), much of it on the GPU. Vendors of
transcoders recommend [CPU pinning](https://blog.mainconcept.com/tuning-a-kubernetes-cluster-for-running-video-encoders) (excerpt).

**Fit: good for *software* encoding only.** Cloud gaming normally encodes on the GPU, and
there the case is unproven.

### 3. Databases: requests against compaction

**Workload.** RocksDB, and the systems built on it, merge files in background threads of the
process that answers requests.

**Evidence.** The strongest of all cases, because the cause is known to be CPU scheduling between
threads. [RocksDB PR #3763](https://github.com/facebook/rocksdb/pull/3763) (read) says that "background activities like compaction can negatively
affect latency of higher-priority tasks like request processing". Its own CPU-bound benchmark
shows p99 about 93% lower after lowering the CPU priority of the compaction threads, and p50 18 to
22% *higher*. It reports the best of 10 runs. [SILK](https://www.usenix.org/conference/atc19/presentation/balmau) (USENIX ATC '19, excerpt) describes the same interference,
mostly for I/O. ScyllaDB built [its own CPU scheduler](https://www.scylladb.com/2017/09/18/scylla-2-0-workload-conditioning/) for it (excerpt).

**Fit: mixed.** Two things speak against it. RocksDB already has an answer, one API call (`nice 19`).
And the request threads share locks with the threads that would not be boosted, which ruined
p99.9 in our runs. *Untested:* also boosting flush and compaction at a weaker level.

## Promising, not measured

### 4. WebRTC media servers

An SFU forwards every packet of a call through a few worker threads. A [paper at NSDI '26](https://www.usenix.org/system/files/nsdi26-tran.pdf) (excerpt)
calls its processing latency the dominant barrier to scale. We found nothing on noisy neighbours.
The mechanism fits, and the UPF kit already covers packet forwarding by timer and socket.
*Speculation:* the same policy would help. Best next candidate, because it is a natural Kubernetes
workload with real open-source servers.

### 5. Inference at the edge

Small nodes run a model next to other services ([Ripple](https://arxiv.org/pdf/2611.01067), [PolyThrottle](https://arxiv.org/pdf/2310.19991); excerpts). It is the LLM serving
case with less hardware, so it should extend that kit and not be a case of its own.

### 6. Games on the desktop

The best evidence that sched_ext helps games: [scx_lavd](https://lpc.events/event/18/contributions/1713/attachments/1425/3058/scx_lavd-lpc-mc-24.pdf) (excerpt) is reported to give fewer stutters and
similar or better frame rates than EEVDF on a handheld. But it is another scheduler, built for
this, and it needs no Kubernetes. Gthulhu would compete on its weakest ground. Cite it as proof
that the problem exists, not as a Gthulhu result.

## Rejected

| Case | Is the pain real? | Why not Gthulhu |
|---|---|---|
| CI and build farms | Yes: 46.5% of the flaky tests in [one study](https://ar5iv.labs.arxiv.org/html/2310.12132) depend on resources (excerpt) | Thousands of short processes, which end before a policy arrives. No thread with a deadline either |
| Kubernetes system Pods | Yes: nodes turn [NotReady](https://docs.cloud.google.com/kubernetes-engine/docs/troubleshooting/node-notready), [probes](https://access.redhat.com/solutions/7142369) time out (excerpts) | Reserved CPU and weights are the right tool, and Gthulhu switches weights off. Exec probes are short-lived. Often the cause is memory or disk |
| Trading | Yes | The field uses [isolated cores](https://access.redhat.com/solutions/480473) and busy polling (excerpt). Nothing is left to schedule, and a scheduler in BPF only adds cost |
| Robotics, control loops | Yes | [ros2_control](https://docs.ros.org/en/jazzy/p/controller_manager/doc/userdoc.html) uses `SCHED_FIFO` by default (excerpt), with PREEMPT_RT where it matters. sched_ext tasks rank below real-time ones, and there is no bound on the worst case. Do not suggest it for safety functions |
| Anti-cheat next to a game | Only [forum posts](https://forums.ea.com/idea/battlefield-6-bug-reports-en/stutters-hiccups--framedrops-i-found-the-cause/13025338) (excerpt) | It runs on the player's Windows PC, not on a Linux node |

## What would settle it

1. The three kits on real hardware, `eevdf-nice` and `eevdf-fifo` included.
2. A real server for the game case, such as Minecraft with recorded players, and a trace of its
   threads. The helper threads are the weakest assumption here.
3. Support for `cpu.weight` in Gthulhu. It should address three findings at once: the collapse
   without a policy, the slowed helpers, and the lock holders behind batch jobs. Untested.
