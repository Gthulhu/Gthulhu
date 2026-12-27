---
title: "Your GPU is waiting for a CPU thread: scheduling the host side of LLM serving"
draft: true
---

> **DRAFT. The measurements are placeholders.** See [README](README.md).

# Your GPU is waiting for a CPU thread: scheduling the host side of LLM serving

An LLM server generates tokens in a loop. A CPU thread picks the batch and launches
a step, the GPU computes, and the CPU thread wakes up, handles the output and
launches the next one. If that thread wakes up late, the GPU does nothing in the
meantime.

This is a measured problem. A 2026 study of multi-GPU inference reports that adding
CPU, without adding GPUs, improved time to first token by 1.36 to 5.40 times [1].
The Blink paper put CPU-heavy neighbours next to existing serving systems and
reports that they kept only 28 to 48% of their isolated throughput [2].

More CPU is one answer. Another is to make sure the few threads the GPU depends on
run the moment they can. This post tests that second idea, on the CPU side only.

> **What this is not.** Gthulhu does not schedule GPUs, and **no GPU or model was
> used here**. The GPU is a timer. The experiment isolates one question: how late
> does the engine thread run when the CPUs are busy?

## Why per-thread policy fits

In a serving process the threads are not equal. The engine thread needs a little
CPU, immediately. Tokenizers need much more and can wait a little. A container's
CPU request covers both alike.

Gthulhu can select threads by name. This policy boosts only the engine:

```json
{"nodeNames": ["gpu-node-1"], "commandRegex": "^EngineCore$", "priority": 1, "executionTime": 5000000}
```

## Setup

| | |
|---|---|
| Machine | {{env.llm.cpu}}, {{env.llm.nproc}} CPUs, virtualization: {{env.llm.virt}} |
| Kernel | {{env.llm.kernel}} |
| Gthulhu | {{env.llm.gthulhu_commit}} |
| Engine loop | 0.4 ms CPU, 8 ms emulated GPU, 0.3 ms CPU: 8.7 ms per step at best |
| Requests | 40 per second, 5 ms of tokenization each, 2 tokenizer threads |
| Neighbour | 2 busy processes per CPU |
| Runs | 5 repetitions of 60 s, in shuffled order |

These costs are assumptions, not a trace of a particular engine.

## Results

| | Step p50 µs | Step p99 µs | GPU idle gap p99 µs | GPU busy % | First token p99 µs | Neighbour throughput, % |
|---|---:|---:|---:|---:|---:|---:|
| EEVDF, no neighbour | {{llm.eevdf-solo.step_p50_us}} | {{llm.eevdf-solo.step_p99_us}} | {{llm.eevdf-solo.gpu_idle_p99_us}} | {{llm.eevdf-solo.gpu_busy_pct}} | {{llm.eevdf-solo.ttft_p99_us}} | – |
| Gthulhu, no neighbour | {{llm.gthulhu-solo.step_p50_us}} | {{llm.gthulhu-solo.step_p99_us}} | {{llm.gthulhu-solo.gpu_idle_p99_us}} | {{llm.gthulhu-solo.gpu_busy_pct}} | {{llm.gthulhu-solo.ttft_p99_us}} | – |
| EEVDF, equal weights | {{llm.eevdf-equal.step_p50_us}} | {{llm.eevdf-equal.step_p99_us}} | {{llm.eevdf-equal.gpu_idle_p99_us}} | {{llm.eevdf-equal.gpu_busy_pct}} | {{llm.eevdf-equal.ttft_p99_us}} | {{llm.eevdf-equal.batch_rel_pct}} |
| **EEVDF, Kubernetes weights** | {{llm.eevdf-weighted.step_p50_us}} | {{llm.eevdf-weighted.step_p99_us}} | {{llm.eevdf-weighted.gpu_idle_p99_us}} | {{llm.eevdf-weighted.gpu_busy_pct}} | {{llm.eevdf-weighted.ttft_p99_us}} | {{llm.eevdf-weighted.batch_rel_pct}} |
| **EEVDF, neighbour `cpu.idle`** | {{llm.eevdf-idle.step_p50_us}} | {{llm.eevdf-idle.step_p99_us}} | {{llm.eevdf-idle.gpu_idle_p99_us}} | {{llm.eevdf-idle.gpu_busy_pct}} | {{llm.eevdf-idle.ttft_p99_us}} | {{llm.eevdf-idle.batch_rel_pct}} |
| Gthulhu, no policy | {{llm.gthulhu-kernel.step_p50_us}} | {{llm.gthulhu-kernel.step_p99_us}} | {{llm.gthulhu-kernel.gpu_idle_p99_us}} | {{llm.gthulhu-kernel.gpu_busy_pct}} | {{llm.gthulhu-kernel.ttft_p99_us}} | {{llm.gthulhu-kernel.batch_rel_pct}} |
| **Gthulhu, engine boosted** | {{llm.gthulhu-kernel-boost.step_p50_us}} | {{llm.gthulhu-kernel-boost.step_p99_us}} | {{llm.gthulhu-kernel-boost.gpu_idle_p99_us}} | {{llm.gthulhu-kernel-boost.gpu_busy_pct}} | {{llm.gthulhu-kernel-boost.ttft_p99_us}} | {{llm.gthulhu-kernel-boost.batch_rel_pct}} |

*Median of 5 repetitions, [min, max]. "GPU" is the emulated one throughout.*

[TO WRITE AFTER MEASUREMENT: effect on the idle gap and step time against the two
bold EEVDF rows, and the neighbour's cost.]

[TO WRITE AFTER MEASUREMENT: first-token time. Only the engine is boosted, so
tokenization can get slower while steps get faster. Report it either way.]

[TO WRITE AFTER MEASUREMENT: invalid and ejected runs per row, including zero.]

## What to know before trying this

- **Test with your own engine.** The gain depends on how much of a step is CPU
  time. With long GPU steps, a late wakeup matters less.
- **Kubernetes CPU requests and limits are not enforced** on a node while Gthulhu is
  attached; see [the co-location post](01-colocation.md).
- **Thread names change** between engine versions. Preview the policy before
  applying it, and check that it matches something.
- **Use a node policy, not a Pod strategy.** In kernel mode, the Helm default, a Pod
  strategy reaches only the main thread of each process.
- **Too few CPUs stays too few.** A scheduler chooses who waits; it adds no
  capacity.

## Reproduce it

```bash
cd docs/blog/kits && sudo python3 llm-serving/run.py --gthulhu ../../../main
```

`--gpu-us`, `--prep-us`, `--post-us` and `--tok-us` set the costs; the
[kit](kits/llm-serving) explains how to take them from a real engine. We would
especially like to see results from a machine with a GPU.

## Sources

1. E. Chung et al., [Characterizing CPU-Induced Slowdowns in Multi-GPU LLM Inference](https://arxiv.org/abs/2603.22774), 2026 (preprint).
2. [Blink: CPU-Free LLM Inference by Delegating the Serving Stack to GPU and SmartNIC](https://arxiv.org/abs/2604.07609), 2026 (preprint).
