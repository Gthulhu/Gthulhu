# Kit: LLM serving, host side

```bash
sudo python3 run.py --gthulhu ../../../../main
```

**No GPU and no model is involved.** `llmhost` reproduces the CPU side of a serving
process: an `EngineCore` thread that prepares a step, launches it, sleeps until
the "GPU" (an 8 ms timer) is done and post-processes; and `Tokenizer` threads that
take open-loop arrivals. `batchburn` is the neighbour. Only `EngineCore` is
boosted; add `--boost-tokenizers` to boost both. See
[the shared rules](../README.md).

| Metric | Meaning |
|---|---|
| `step_p50/p99_us` | one engine iteration, a proxy for inter-token latency; 8700 is ideal |
| `gpu_idle_p99_us` | "GPU" done → next launch; 700 is ideal |
| `gpu_busy_pct` | share of time the "GPU" works; 92 is ideal |
| `ttft_p99_us` | request due → end of the first step that includes it |
| `batch_units_per_s`, `batch_rel_pct` | what the neighbour got |

The CPU costs are plausible defaults, **not taken from a real engine**. Before
drawing conclusions about one, trace it and set `--gpu-us`, `--prep-us`,
`--post-us` and `--tok-us` to match. Effects shrink as `--gpu-us` grows.

## With a real GPU server

Use the same node policy on the real process. Thread names differ between
versions, so look first:

```bash
ps -eLo pid,tid,comm | grep -iE 'engine|vllm|token'
```

Run your engine's own serving benchmark with and without the neighbour, on EEVDF
and on Gthulhu. This variant is not scripted or tested here.
