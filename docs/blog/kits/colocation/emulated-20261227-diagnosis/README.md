# Why the policy made tail latency worse: evidence

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

Behind the root-cause section of the co-location post. QEMU 8.2.2 (TCG), guest kernel
`7.0.0-56-generic`, 4 vCPUs unless stated.

| File | Shows |
|---|---|
| `traces.txt` | Where each request spent its time, from `sched_switch` and `sched_waking`, for every traced run |
| `sweep.txt` | Unmodified build: policy slice 5 or 20 ms, one or two service threads, priority 10 |
| `host-cpu.txt` | Timer lateness with 4 vCPUs and with 3, which leaves a host CPU free |
| `bpf-cost.txt` | Time spent in Gthulhu's BPF programs |
| `priority-test.txt` | The test of the fix, on both builds and two kernels |

The scripts are kept as they ran, with the paths of that guest: `trace-run.sh` runs an
arm with tracing, `breakdown.py` and `timer_lateness.py` read its output, and
`latprobe-log-requests.patch` makes the probe write every request to `/tmp/lat.csv`.
