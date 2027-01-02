# Scheduler policy support

Use Gthulhu kernel mode when you need the full range of positive priorities or a per-thread time slice. Use `scx_layered` when two priority bands are enough. Use `scx_lavd` to observe the upstream scheduler while it makes its own scheduling decisions.

| Scheduler | Treatment of a Decision Maker strategy | Verification |
| --- | --- | --- |
| `gthulhu` with `kernel_mode: true` | Priorities 1 through 9 can preempt. Levels 10 through 20 apply decreasing virtual-time discounts. Positive strategies can set a time slice per thread. | Priority map readback and audit logs |
| `scx_layered` | Levels 1 through 9 select the preemptive `latency` layer. Levels 10 through 20 select `baseline`. All layers use the same slice. | Task hint readback and per-layer `scx_stats` |
| `scx_lavd` | No per-thread policy. Startup arguments apply to the whole scheduler. | `scx_stats` counters such as `nr_sched` and `nr_preempt` |
| Other [allowed upstream schedulers](../internal/scx/binary.go) | The runner starts and stops the binary. It sends no thread hints. | Check the attached scheduler in sysfs. |

On busy CPUs, `gthulhu` also divides CPU time between pods by cgroup v2 `cpu.weight`, which Kubernetes sets from CPU requests. This applies to kernel mode, and to user mode with the default plugin. A priority from 1 through 9 comes before any weight.

## Configure an upstream scheduler

Use a Linux kernel with `sched_ext` enabled and a compatible scheduler binary. For `scx_layered`, check that the binary supports `--task-hint-map` and the `HintEquals` match rule. The runner needs a writable bpffs mount and permission to open thread pidfds. In a container, the runner and Decision Maker must agree on host thread IDs.

Merge these settings into the [example configuration](../config/config.yaml). Set `bin_dir` to the directory containing the executable, or omit it to look alongside Gthulhu.

```yaml
scheduler:
  mode: scx
  scheduler_name: scx_layered
  slice_ns_default: 20000000
  scx:
    bin_dir: /usr/local/bin
    hint_map_dir: /sys/fs/bpf/gthulhu/scx_layered
    stats_socket: /var/run/scx/root/stats
```

Set `api.enabled` to `true` and configure `api.url` for the Decision Maker. With authentication enabled, set `api.private_key_path` as well. Without polling, layered runs without Decision Maker hints. To observe LAVD, change `scheduler_name` to `scx_lavd`. The runner polls its stats socket independently of strategy polling.

Gthulhu generates the three layers and owns the pinned map. Reserve a private, root-owned directory on bpffs for the map. The runner removes stale pins on startup. A sticky, root-owned bpffs mount can contain this directory. Do not supply another layer file or hint map through `scheduler.scx.extra_args`.

## Check the result

Read `/sys/kernel/sched_ext/state` and `/sys/kernel/sched_ext/root/ops` on the node. Expect `enabled` and the selected scheduler's name. Check the runner logs for `scx_stats` separately. A missing stats socket can prevent observations while the scheduler remains attached.

For a priority 5 request with a 5 ms slice, the configuration above produces `layer=latency`, `hint=1`, and `applied_slice_us=20000`. The warning records the requested and applied values. A priority 10 request uses `hint=2`. The `baseline` and unhinted `default` layers have identical settings, so this gives no virtual-time discount.

Hints belong to one TID and start time. New threads do not inherit them. A thread can wait for the next poll, the task scan, and another enqueue before the hint takes effect. Short-lived threads can exit before discovery. The default poll interval is five seconds. `write_latency_ms` starts at snapshot receipt and excludes discovery time.

## Withdrawal and failure

Priority zero or removal of a strategy withdraws an active boost. The runner writes and checks the neutral hint `2` because deleting a hint alone can leave the task in its old layer. The prototype has no live layer observer. It retains a verified neutral hint until task exit or another boost. Readback confirms the hint value only. The timeout for a runnable task stuck in its old layer is inactive.

If neutral writes keep failing beyond ten seconds, the runner stops layered. A failed readback after a successful write requires sustained evidence that the task is runnable before escalation. After forced detachment, Linux takes over scheduling and the wrapper waits for a configuration change or shutdown. Check the logs for `forced_eevdf_fallback`.

A kernel watchdog ejection can also detach the scheduler. In that case the wrapper exits and the daemon retries. See [#219](https://github.com/Gthulhu/Gthulhu/issues/219) for restart and status reporting changes.
