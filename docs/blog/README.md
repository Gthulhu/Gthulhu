# Integration case drafts and experiment kits

> **Status: drafts. No measurement has been published here.** Every number that
> has to come from an experiment is a placeholder. Do not post a draft while it
> contains `{{...}}` or `[TO WRITE`.

| Case | Post draft | Kit |
|---|---|---|
| Co-location: a latency-sensitive service next to batch jobs | [01-colocation.md](01-colocation.md) | [kits/colocation](kits/colocation) |
| LLM serving: the CPU side of a GPU server | [02-llm-serving.md](02-llm-serving.md) | [kits/llm-serving](kits/llm-serving) |
| Telecom: a user-plane function on shared cores | [03-upf.md](03-upf.md) | [kits/upf](kits/upf) |

[measurement-runbook.md](measurement-runbook.md) covers building Gthulhu,
attaching and detaching it without Kubernetes, and what an ejection looks like.
[kits/README.md](kits/README.md) explains the arms and the validity rules.

## Why these three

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

Considered and left out: database tail latency (real, but the same mechanism as
co-location, so it is better as a follow-up with a real database) and HPC/batch
(the pain is mostly placement and gang scheduling, which Gthulhu does not do).

## Placeholders

- `{{case.arm.metric}}`: median over valid repetitions, with `[min, max]`.
  `kits/common/summarize.py RESULTS --fill POST.md -o OUT.md` fills these and
  lists what is left.
- `{{env.case.field}}`: a fact about the machine, from the same results.
- `[TO WRITE AFTER MEASUREMENT: ...]`: prose that depends on the outcome.

## Before publishing

- [ ] Fill the placeholders from one session per case; attach that result
      directory to the post, invalid and overloaded runs included.
- [ ] Write the conclusion that the numbers support, including "no benefit" or
      "worse than plain cgroup weights" if that is the result.
- [ ] **Read every cited source.** The drafts cite them from search excerpts; the
      papers themselves could not be opened from the drafting environment.
- [ ] Re-check the behaviour described as "current" against the release used.
- [ ] Adapt the front matter to the docs site.
