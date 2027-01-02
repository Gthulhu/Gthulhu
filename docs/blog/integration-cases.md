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
- **CPU requests lose their weight on a node with Gthulhu,** as released: every thread without a policy
  competes as an equal. [Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34), not merged, makes them count in kernel mode. CPU limits
  are not enforced either way.
- **Policies arrive by polling, every 5 seconds by default,** and match thread IDs in kernel
  mode. A process that lives for a second never gets one.
- **Only the CPU is scheduled.** Disk, network, GPU, cache and memory bandwidth are not.

## Ranking

| # | Case | Evidence that the pain is real | Fit | Status |
|---:|---|---|---|---|
| 1 | [Game servers](#1-game-servers) | Good for noisy neighbours; none for helper threads | Good | Measured: beats weights, ties with `nice` and `SCHED_FIFO`. No collapse without a policy any more |
| 2 | [Software encoding: live and game streaming](#2-software-encoding-live-and-game-streaming) | Fair: user guidance, vendor material | Good for software encoding, none for GPU encoding | Measured: beats weights and `nice`, ties with `SCHED_FIFO` |
| 3 | [Databases: requests against compaction](#3-databases-requests-against-compaction) | Strongest | Mixed: threads share locks | Measured: beats weights at p99 and p99.9, inconclusive against `nice` and `SCHED_FIFO` |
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
inconclusive. The Gthulhu build has `cpu.weight` support ([Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34), not merged).
All 220 runs of this round are valid, with no ejections.

Change of p99, 3 vCPUs / 4 vCPUs. Negative is better for Gthulhu.

| Case (p99 of) | Gthulhu | against Kubernetes weights | against helpers at `nice 19` | against `SCHED_FIFO` |
|---|---|---:|---:|---:|
| [Game server](kits/game-server/emulated-20261228-cpu-weight-2) (tick) | with policy | −45% / −55%: **better** | −1% / −9%: tie | +9% / −4%: tie |
| | no policy | −40% / −51%: **better** | +6% / −1%: tie | +18% / +5%: inconclusive, worse with 3 |
| [Encoding](kits/game-streaming/emulated-20261228-cpu-weight-2) (frame) | with policy | −44% / −60%: **better** | −34% / −40%: **better** | +3% / +4%: tie |
| | no policy | −34% / −59%: **better** | −23% / −38%: **better** | +21% / +7%: inconclusive, worse with 3 |
| [RocksDB](kits/rocksdb/emulated-20261228-cpu-weight-2) (get) | with policy | −35% / −23%: **better** | −31% / +1%: inconclusive | +20% / +8%: inconclusive, worse with 3 |
| | no policy | +2% / −26%: inconclusive | +8% / −3%: tie | +86% / +4%: inconclusive, worse with 3 |
| [Co-location](kits/colocation/emulated-20261228-cpu-weight-2) (request) | with policy | +5% / +6%: tie | – | – |
| | no policy | +12% / +7%: inconclusive, **worse with 3** | – | – |

The other side of the same runs, *also QEMU TCG emulated environment, relative comparison only*,
against Kubernetes weights:

| Case | Gthulhu | p99.9 | Helper work | Batch work |
|---|---|---:|---:|---:|
| Game server | with policy | −42% / −54% | +5% / +13% | −19% / −9% |
| | no policy | −38% / −62% | +11% / +14% | −14% / −7% |
| Encoding | with policy | −42% / −60% | +2% / +11% | −16% / −15% |
| | no policy | −23% / −60% | +7% / +15% | −16% / −11% |
| RocksDB | with policy | −24% / −47% | 9 / 4 files in level 0 against 7 / 6 | −16% / −22% |
| | no policy | **+87%** / −33% | 5 / 6 files in level 0 | −22% / −4% |
| Co-location | with policy | −22% / +3% | – | −2% / −3% |
| | no policy | −21% / +1% | – | −1% / −4% |

**Before `cpu.weight` support,** old and new builds in one session each (first round, [plan](kits/weight-plan.txt), which
ran with a defect that has been fixed since; *QEMU TCG emulated environment, relative comparison only*):

| 3 vCPUs / 4 vCPUs | Without support | With support |
|---|---:|---:|
| Game server without a policy: late ticks | 76% / 100% | 0.3% / 9.5% (EEVDF with weights: 8.4% / 34%) |
| Helper work with a policy, against weights: game server | −27% / −44% | +8% / +16% |
| Helper work with a policy, against weights: encoder | −53% / −35% | +3% / +8% |
| RocksDB p99.9 with a policy, against weights | +54% / +20% | −61% / −53% |

What this shows:

- **`cpu.weight` support fixes the three problems we found without it:** the game server no longer
  collapses without a policy, the helper threads keep their share, and the priority inversion in
  RocksDB is gone. [Traces](kits/rocksdb/emulated-20261228-cpu-weight-2) confirm the last one.
- **A policy beats Pod weights under EEVDF in all three cases,** in both guests. In the co-location case,
  where every thread of the service matters, Gthulhu only reaches parity.
- **But much of that no longer needs the policy.** Without one, Gthulhu also beats EEVDF with weights in the game
  server and the encoder. What the policy adds to that is a tie at p99 for the game server (−7% / −8%) and
  inconclusive for the encoder (−14% / −3%) and RocksDB (−36% / +4%). It matters most for RocksDB with 3 vCPUs.
- **Gthulhu is not faster than what Linux offers per thread.** It never beat `SCHED_FIFO` on the same
  threads. The case for its policies is operational: from outside, without privileges in the Pod.
- **Batch jobs now pay,** 9% to 22% of their work with a policy where the service has helper threads. Before, they gained
  at the expense of the service. In the game server and encoder cases the total work of helpers and batch jobs is 0.94 to 1.05
  times that of EEVDF.
- **Without a policy, two results are worse than EEVDF.** RocksDB's p99.9 with 3 vCPUs is 87% *higher* than under EEVDF
  with weights, in 5 of 5 repetitions, and 139 ms in one. [Traces](kits/rocksdb/emulated-20261228-cpu-weight-2#the-p999-without-a-policy) show
  readers waiting behind flush and compaction of their own Pod, which have the same weight, and one stall of the
  emulator; the 139 ms run itself is unexplained. And in co-location, p99 is worse with 3 vCPUs.

### Third round: further preemption rules and user mode

Same label: *QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements.*
We then tried rules that let threads of equal weight preempt each other, protected batch jobs better, and brought `cpu.weight` to user
mode. 500 runs, all valid. [Full results](kits/third-round.md); the tables above stay the ones for Gthulhu/qumun#34.

- **RocksDB's long waits without a policy are gone:** p99.9 is 33% / 16% below EEVDF with weights.
- **But a thread that falls behind now loses its right to preempt.** The game server without a policy had a p99 above 220 ms in 2 of 5 runs
  with 4 vCPUs. With a policy it did not.
- **Four of the nine criteria are missed,** three of them on the share of batch jobs and helpers. The 4-vCPU data is noisy.
- **User mode is far better than before,** but its p99 is 9% to 154% higher than in kernel mode, and batch jobs lose 13% to 47% of their work
  against EEVDF.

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
And the request threads share locks with the threads that would not be boosted. Without support for
`cpu.weight` that ruined p99.9 in our [first runs](kits/rocksdb/emulated-20261228#why-p999-is-bad-the-lock-holder-waits-for-a-cpu); with it, the lock
holders no longer queue behind batch jobs. The database still has to share its node with batch jobs for any of this to matter.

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
| Kubernetes system Pods | Yes: nodes turn [NotReady](https://docs.cloud.google.com/kubernetes-engine/docs/troubleshooting/node-notready), [probes](https://access.redhat.com/solutions/7142369) time out (excerpts) | Reserved CPU and weights are the right tool, and the released Gthulhu switches weights off. Exec probes are short-lived. Often the cause is memory or disk |
| Trading | Yes | The field uses [isolated cores](https://access.redhat.com/solutions/480473) and busy polling (excerpt). Nothing is left to schedule, and a scheduler in BPF only adds cost |
| Robotics, control loops | Yes | [ros2_control](https://docs.ros.org/en/jazzy/p/controller_manager/doc/userdoc.html) uses `SCHED_FIFO` by default (excerpt), with PREEMPT_RT where it matters. sched_ext tasks rank below real-time ones, and there is no bound on the worst case. Do not suggest it for safety functions |
| Anti-cheat next to a game | Only [forum posts](https://forums.ea.com/idea/battlefield-6-bug-reports-en/stutters-hiccups--framedrops-i-found-the-cause/13025338) (excerpt) | It runs on the player's Windows PC, not on a Linux node |

## What would settle it

1. The three kits on real hardware, `eevdf-nice` and `eevdf-fifo` included.
2. A real server for the game case, such as Minecraft with recorded players, and a trace of its
   threads. The helper threads are the weakest assumption here.
3. Review and merge of `cpu.weight` support ([Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34)), and the same kits with it on
   real hardware, also on a machine with many CPUs. Its shared counters are untested there.
