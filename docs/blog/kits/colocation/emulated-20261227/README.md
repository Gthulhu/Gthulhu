# Emulated co-location session, 27 December 2026

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

Raw output of 30 runs, all valid. QEMU 8.2.2 (TCG, no KVM), 4 vCPUs on a 4-CPU
container, 3 GB, virtme-ng 1.42. Guest kernel `7.0.0-56-generic` (Ubuntu). Gthulhu
built from `2dfd190`, kernel mode. Service: 2 threads, 2 ms of CPU every 10 ms;
batch: 8 processes; 5 repetitions of 60 s after 10 s of warmup; seed 20261227.
The load was chosen from runs without batch, before any comparison.

```bash
python3 docs/blog/kits/common/summarize.py docs/blog/kits/colocation/emulated-20261227
```

The post discusses the result. Do not use these files with `--fill`.
