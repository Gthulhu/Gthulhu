# Integration case experiment kits

This directory holds the code: experiment kits and the measurement runbook. **The
blog posts live in [Gthulhu/docs](https://github.com/Gthulhu/docs)**, in
[Gthulhu/docs#23](https://github.com/Gthulhu/docs/pull/23).

| Case | Post (in Gthulhu/docs) | Kit |
|---|---|---|
| Co-location: a latency-sensitive service next to batch jobs | `docs/colocation-tail-latency.md` | [kits/colocation](kits/colocation) |
| LLM serving: the CPU side of a GPU server | `docs/llm-serving-host-cpu.md` | [kits/llm-serving](kits/llm-serving) |
| Telecom: a user-plane function on shared cores | `docs/upf-shared-cores.md` | [kits/upf](kits/upf) |
| Game server: tick threads next to helper threads | `docs/deadline-threads.md` | [kits/game-server](kits/game-server) |
| Software encoding for game streaming | `docs/deadline-threads.md` | [kits/game-streaming](kits/game-streaming) |
| RocksDB: requests next to compaction | `docs/deadline-threads.md` | [kits/rocksdb](kits/rocksdb) |

[integration-cases.md](integration-cases.md) ranks these and further candidates, with the evidence
for each, the emulated results, and the cases that were rejected.

> **No bare-metal measurement exists yet.** The posts have placeholders for those
> numbers. Do not publish one that still contains `{{...}}` or `[TO WRITE`.

[measurement-runbook.md](measurement-runbook.md) covers building Gthulhu,
attaching and detaching it without Kubernetes, and what an ejection looks like.
[kits/README.md](kits/README.md) explains the arms and the validity rules.

## Why the first three

**Co-location.** Running batch work on the spare CPU of latency-sensitive
services is the main way to raise cluster utilization, and tail latency is what
stops people. The authors of HarvestContainers (NSDI '26) argue that cgroup CPU
controls divide CPU time, while latency-sensitive containers need whole cores at
peak. This case is also the base for the other two.

**LLM serving.** The accelerator is the expensive part, and it idles whenever the
CPU thread that launches the next step is late. A 2026 study of multi-GPU
inference reports 1.36-5.40x better time to first token from adding CPU alone,
and the Blink paper reports baselines keeping only 28-48% of their isolated
throughput next to CPU-heavy neighbours. The critical work sits in a few named
threads, which is what Gthulhu's per-thread policies select.

**Telecom UPF.** Operators consolidating network functions onto shared nodes have
jitter budgets, and a January 2026 study of a Kubernetes UPF found that even
prioritized slices degrade next to a noisy neighbour. It fits Gthulhu's existing
free5GC work. The scope is narrow: *userspace, interrupt-driven* packet
processing on *shared* cores.

The other three share one question: threads with and without a deadline *in the same process*, which
Pod weights cannot tell apart. HPC and batch were left out, because the pain is mostly placement and
gang scheduling, which Gthulhu does not do.

## Placeholders

- `{{case.arm.metric}}`: median over valid repetitions, with `[min, max]`.
  `kits/common/summarize.py RESULTS --fill POST.md -o OUT.md` fills these and
  lists what is left. Use bare-metal results only.
- `{{env.case.field}}`: a fact about the machine, from the same results.
- `[TO WRITE AFTER MEASUREMENT: ...]`: prose that depends on the outcome.

## Emulated numbers

Numbers from an emulated guest are reference data for before/after comparisons
within one session. Wherever they appear, label them exactly:

> QEMU TCG emulated environment, relative comparison only — absolute values are not
> bare-metal measurements

State the QEMU version, vCPU count and guest kernel next to them, and keep them in
a section and table of their own, never in the bare-metal table.

## Before publishing

- [ ] Fill the placeholders from one session per case; attach that result
      directory to the post, invalid and overloaded runs included.
- [ ] Write the conclusion that the numbers support, including "no benefit" or
      "worse than plain cgroup weights" if that is the result.
- [ ] **Read every cited source.** The drafts cite them from search excerpts; the
      papers themselves could not be opened from the drafting environment.
- [ ] Re-check the behaviour described as "current" against the release used.
- [ ] Fill in the author and date, remove the draft banner, and drop "Draft." from
      the cards in `blog.md` and `blog.zh.md`.
