# Runbook: building and running Gthulhu on a bare-metal test machine

For a machine with kernel 6.12+, `CONFIG_SCHED_CLASS_EXT=y`, root and cgroup v2,
and no Kubernetes.

**How this was checked.** The build was run on Ubuntu 24.04. Attach, detach, kill,
SysRq and ejection were exercised on Ubuntu's `7.0.0-56-generic` kernel in an
emulated 4-CPU VM. That proves the behaviour described here, not performance: no
timing from that VM describes real hardware.

## 1. Check the machine

```bash
uname -r; nproc
grep CONFIG_SCHED_CLASS_EXT /boot/config-$(uname -r)
cat /sys/kernel/sched_ext/state
cat /sys/fs/cgroup/cgroup.controllers
```

Expect `=y`, `disabled`, and a controller list that contains `cpu`. If the state
is `enabled`, another sched_ext scheduler is running; stop it first.

## 2. Build

Needs Go 1.26+, clang 17+, TinyGo 0.44 and LLVM 22's `llvm-link`, `opt` and `llc`.

```bash
sudo apt-get install -y build-essential clang llvm git curl pkg-config python3 libelf-dev zlib1g-dev libzstd-dev
```

```bash
curl -fLO https://github.com/tinygo-org/tinygo/releases/download/v0.44.0/tinygo_0.44.0_amd64.deb && sudo apt-get install -y ./tinygo_0.44.0_amd64.deb
```

LLVM 22, only the tools the build uses, from the project's own release (a 1.9 GB
download; CI uses `apt.llvm.org` instead, which works too):

```bash
sudo mkdir -p /usr/lib/llvm-22 && curl -fL https://github.com/llvm/llvm-project/releases/download/llvmorg-22.1.0/LLVM-22.1.0-Linux-X64.tar.xz | sudo tar -xJ -C /usr/lib/llvm-22 --strip-components=1 --wildcards '*/bin/llvm-link' '*/bin/opt' '*/bin/llc' '*/bin/llvm-objcopy' '*/bin/llvm-strip' '*/bin/llvm-ar'
```

```bash
git clone https://github.com/Gthulhu/Gthulhu.git && cd Gthulhu
```

```bash
git submodule update --init qumun libbpfgo
```

```bash
make dep
```

```bash
make build
```

- The result is `./main`. The scheduler's BPF object is embedded in it;
  `sched_monitor.bpf.o` is needed only when the monitor is enabled.
- The README also builds the `scx` submodule with Rust. The current `Makefile`
  does not use it: the build above succeeds without `scx` and without Rust.
- `make dep` clones `libbpf` and `bpftool` into the checkout and installs libbpf
  system-wide. Run it once; it fails if those directories exist.
- `make build` starts with `make clean`, so it also deletes the previous `./main`.
- LLVM elsewhere: `make build LLVM_DIR=/path/to/bin`.

## 3. Attach

The kits do all of this themselves. By hand, write a config first; the shipped
`config/config.yaml` turns on the monitor and its Kubernetes watcher.

```bash
cat > /tmp/gthulhu.yaml <<'EOF'
monitor:
  enabled: false
scheduler:
  mode: gthulhu
  slice_ns_default: 20000000
  slice_ns_min: 1000000
  kernel_mode: true
  max_time_watchdog: true
api:
  enabled: false
EOF
```

Keep a second root shell open, and arm a dead man's switch that puts the machine
back on EEVDF whatever happens:

```bash
sudo systemd-run --on-active=4h /bin/sh -c 'echo S > /proc/sysrq-trigger'
```

```bash
sudo ./main scheduler -config /tmp/gthulhu.yaml
```

From the other shell:

```bash
cat /sys/kernel/sched_ext/state /sys/kernel/sched_ext/root/ops /sys/kernel/sched_ext/enable_seq
```

Attached means `enabled` and `goland`, the name of Gthulhu's BPF scheduler. Note
`enable_seq`: it goes up at every attach, so a changed value means a re-attach.

Use `scheduler`, not `daemon`, for experiments. The daemon restarts the scheduler
two seconds after any exit, ejections included, which would hide them.

| | `kernel_mode: true` | `kernel_mode: false` |
|---|---|---|
| Default in | the Helm chart | `config/config.yaml` |
| Decisions made | in BPF | in the Go process, one round trip per wakeup |
| Strategy lookup | by thread ID only | by thread ID, then process ID |
| Priority 1-9 | preempts lower priorities | earliest deadline; the level is ignored |
| Priority 10-20 | vruntime credit | same as 1-9 |
| `execution_time` | time slice | also capped at 110% of the thread's last run |

**A lower number is stronger.** The runtime controller of the Decision Maker assumes the
opposite, as does a comment in its `domain/pod.go`
([#206](https://github.com/Gthulhu/Gthulhu/issues/206)). The kits do not use the
controller. Leave it off, its default, when measuring with a real Decision Maker.

### Boosting threads without Kubernetes

Gthulhu polls `GET /api/v1/scheduling/strategies`. In a cluster the Decision Maker
answers; `kits/common/strategy_server.py` answers here:

```bash
sudo python3 docs/blog/kits/common/strategy_server.py --port 18099 --comm '^my-thread$' --priority 1
```

with this `api` section in the config. `public_key_path` must not be empty, or
strategies are silently never fetched; the file is not opened while
`auth_enabled` is false.

```yaml
api:
  enabled: true
  url: http://127.0.0.1:18099
  interval: 1
  public_key_path: unused
  auth_enabled: false
```

In kernel mode each applied boost logs `msg="Updated priority task" pid=<TID>`.

## 4. Detach

```bash
sudo pkill -TERM -f 'main scheduler -config /tmp/gthulhu.yaml'
```

```bash
cat /sys/kernel/sched_ext/state
```

If it is not `disabled`, escalate:

1. `SIGKILL` the process. The scheduler is held by a BPF link that belongs to the
   process, so the kernel detaches it when the process dies.
2. `echo S > /proc/sysrq-trigger` as root. **Capital S**: lowercase `s` is an
   emergency sync. This works even if the process is stuck.

All tasks return to EEVDF in every case; none is killed. Avoid CPU hotplug and
suspend while attached, as the kernel ends the scheduler on hotplug.

## 5. Watchdogs and ejection

Two different things are called a watchdog.

**The kernel's sched_ext watchdog** protects the machine. Gthulhu registers with
`timeout_ms = 5000`. If a runnable task has not run for 5 seconds, the kernel
ejects the scheduler and every task goes back to EEVDF. The check runs every 2.5
seconds, so an ejection comes roughly 5 to 7.5 seconds after a stall begins.
Errors in the BPF program also eject it, without that delay.

**Gthulhu's `max_time_watchdog`** ejects nothing. It preempts a task that has held
a CPU for over 500 ms.

After stopping the user-mode Go process with `SIGSTOP`, `dmesg` showed:

```text
sched_ext: BPF scheduler "goland" disabled (runnable task stall)
sched_ext: goland: watchdog failed to check in for 5.001s
```

and Gthulhu, once able to run again:

```text
msg=uei kind=1026 exitCode=0 reason="runnable task stall" message="watchdog failed to check in for 5.001s"
```

| `uei kind` | Meaning |
|---:|---|
| 0 | still attached when logged (a normal shutdown logs this) |
| 64 | unregistered from user space |
| 67 | SysRq-S |
| 1024, 1025 | runtime error, or an error raised by the BPF program |
| 1026 | runnable task stall: the watchdog |

What this means for measurements:

- **An ejection is quiet.** The workload keeps running, now on EEVDF, and Gthulhu
  exits with status **0**, up to about 10 seconds later in user mode. Neither the
  exit code nor a live process shows which scheduler was measured.
- Check `state` and `enable_seq` before, during and after each run. The kits do,
  and mark the run invalid.
- Report ejections. A scheduler that was ejected in 1 of 5 runs is a result.
- Other exit codes: 78 means sched_ext is unavailable; 1 is any other startup
  failure, and the reason may not be printed, so read `dmesg` as well.

## 6. cgroup CPU limits do not apply while Gthulhu is attached

A sched_ext scheduler takes over all normal tasks. `cpu.weight`, `cpu.max` and
`cpu.idle` reach it only through optional callbacks. The Gthulhu of this commit implements none.
Work units completed on the emulated 7.0 machine:

| Scheduler | `cpu.weight` 1000 vs 10, same CPU | `cpu.max` at 20% of a CPU |
|---|---:|---:|
| EEVDF | 5902 vs 41 | 1102 |
| Gthulhu, kernel mode | 2768 vs 2762 | 5504 |

So Kubernetes CPU **requests lose their weight and CPU limits are not enforced**
on a node while Gthulhu schedules it. CPU affinity, and therefore `cpuset`, still
applies, as do `nice` values. This is a semantic check, not a benchmark, but
every post has to state it.

[Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34) (not merged) adds `cpu.weight` in kernel
mode. `cpu.max` is still not enforced with it, and `cpu.idle` and user mode are unchanged.
Its `make test-weight` checks the shares.

## 7. Run the kits

```bash
cd docs/blog/kits && sudo -v && (cd common && python3 -m unittest test_bench)
```

```bash
sudo python3 colocation/run.py --gthulhu ../../../main --reps 1 --duration 10 --warmup 5
```

That trial takes about 4 minutes. If every arm says `ok`, run the real thing, on
an otherwise idle machine and inside `tmux`:

```bash
sudo python3 colocation/run.py --gthulhu ../../../main
```

```bash
sudo python3 llm-serving/run.py --gthulhu ../../../main
```

```bash
sudo python3 upf/run.py --gthulhu ../../../main
```

About 60, 46 and 46 minutes. The game server, game streaming and RocksDB kits take about 45
minutes each. The last two need a library first:

```bash
sudo apt-get install -y libx264-dev librocksdb-dev && make -C common bin/frameenc bin/kvstore
```

```bash
sudo python3 game-server/run.py --gthulhu ../../../main
```

```bash
sudo python3 game-streaming/run.py --gthulhu ../../../main
```

```bash
sudo python3 rocksdb/run.py --gthulhu ../../../main
```

Results go to `<case>/results/<timestamp>/`.

## 8. Functional verification via virtme-ng

Checks attach, detach and ejection when no sched_ext machine is at hand, for
example in a cloud container without `/dev/kvm`.

> **Timings from this guest are not measurements of real hardware.** Without KVM,
> QEMU emulates every CPU instruction. They may be shown only as a comparison
> within one emulated session, labeled "QEMU TCG emulated environment, relative
> comparison only — absolute values are not bare-metal measurements".

As root on Ubuntu 24.04, from the root of a checkout with a built `./main`
(section 2). Install the tools. Ubuntu packages virtme-ng 1.22, whose interactive
shell exited at once here, so this uses pip:

```bash
apt-get install -y qemu-system-x86 busybox-static udev kmod zstd kbd iproute2 python3-venv && python3 -m venv ~/vng && ~/vng/bin/pip install virtme-ng==1.42
```

Fetch a kernel with sched_ext, without installing it. If this version is gone,
`apt-cache search linux-image-unsigned-7` lists the current ones:

```bash
mkdir -p ~/scx-kernel && (cd ~/scx-kernel && apt-get download linux-image-unsigned-7.0.0-56-generic linux-modules-7.0.0-56-generic && for d in *.deb; do dpkg-deb -x "$d" .; done) && grep CONFIG_SCHED_CLASS_EXT= ~/scx-kernel/boot/config-7.0.0-56-generic
```

Run the check. The checkout is mounted read-only at `/mnt/gthulhu`:

```bash
mkdir -p /mnt/gthulhu && PATH=~/vng/bin:$PATH vng --run ~/scx-kernel/boot/vmlinuz-7.0.0-56-generic --disable-kvm --cpus 4 --memory 3G --user root --rodir=/mnt/gthulhu=$PWD --exec "/mnt/gthulhu/docs/blog/kits/common/vng-check.sh /mnt/gthulhu/main"
```

It ends with `RESULT: 0 failed check(s)`. Leave out `--exec ...` for a shell in the
guest. [`vng-check.sh`](kits/common/vng-check.sh) refuses to run outside a
virtme-ng guest, because it ejects the scheduler on purpose. It checks that:

- the state becomes `enabled` with the name `goland`, in kernel and user mode;
- busy loops finish while attached, as sched_ext tasks (`ext.enabled` is 1 in
  `/proc/PID/sched`);
- after `SIGTERM`, SysRq-S and a stall of over 5 seconds, the state is `disabled`,
  and new busy loops finish with `ext.enabled` 0, so on EEVDF.

Problems met on the way:

| Symptom | Cause |
|---|---|
| `insmod: short read`, then a panic mounting the root | `zstd` missing on the host; Ubuntu's modules are `.ko.zst` |
| A file under `/tmp` is not found in the guest | the guest has its own `/tmp`; pass the directory with `--rodir` |
| `$(...)` in `--exec` shows the host's values | `vng` expands it on the host; put the commands in a script |

### Relative comparison in the guest

The co-location kit also runs there. The kit's default load is mostly emulation
overhead at this speed, so use requests 10 times longer and further apart, with the
same CPU share. As `rel.sh` in the checkout:

```bash
cat > rel.sh <<'EOF'
#!/bin/bash
cp -r /mnt/gthulhu/docs/blog/kits /tmp/kits && cd /tmp/kits
python3 colocation/run.py --gthulhu /mnt/gthulhu/main --reps 5 --warmup 10 --duration 60 --seed 20261227 --interval-us 10000 --service-us 2000 --arms eevdf-solo,gthulhu-solo,eevdf-weighted,eevdf-idle,gthulhu-kernel,gthulhu-kernel-boost --out /mnt/out/coloc-tcg
EOF
chmod +x rel.sh
```

```bash
mkdir -p /mnt/out ~/emu-results && PATH=~/vng/bin:$PATH vng --run ~/scx-kernel/boot/vmlinuz-7.0.0-56-generic --disable-kvm --cpus 4 --memory 3G --user root --rodir=/mnt/gthulhu=$PWD --rwdir=/mnt/out=$HOME/emu-results --exec /mnt/gthulhu/rel.sh
```

It takes about 45 minutes. Leave the host idle meanwhile: anything else running
there shows up as noise in the guest. Do not use `--fill` with these results. The
sessions behind the numbers in the co-location post are listed in the
[kit's README](kits/colocation/README.md#emulated-sessions).

The game server, streaming and RocksDB kits run the same way. Build their programs on the host
first (section 7), give the guest `--memory 4G`, and use the smaller loads given in the READMEs
of the [game server](kits/game-server/README.md#emulated-sessions),
[streaming](kits/game-streaming/README.md#emulated-sessions) and
[RocksDB](kits/rocksdb/README.md#emulated-sessions) kits.

**Give the guest at least one CPU less than the host has.** QEMU's main thread delivers
the guest's timers. With 4 vCPUs on 4 CPUs it had to wait for one, and 1% of the guest's
timers fired 6 ms late; with 3 vCPUs, less than 1 ms late. The command above keeps 4 so
that it repeats the published session.

To test the priority fix ([Gthulhu/qumun#33](https://github.com/Gthulhu/qumun/pull/33), not merged),
which is not in the `qumun` submodule of this commit, fetch it before building
(section 2), and keep the old binary for `--variant`:

```bash
git -C qumun fetch origin claude/happy-thompson-v2y15p && git -C qumun checkout be1b396d1309b21e5c65fd428534c277cd5f77c7
```

For `cpu.weight` support, which includes that fix ([Gthulhu/qumun#34](https://github.com/Gthulhu/qumun/pull/34),
not merged), fetch this instead:

```bash
git -C qumun fetch origin claude/happy-thompson-v2y15p-cpu-weight && git -C qumun checkout db1ba7863bb3253433b75c768fb2ce24e367a7a9
```

For planning only: with 4 emulated CPUs on a 4-CPU container, the guest took about
22 seconds to reach a shell, the whole check 2 to 3 minutes, and a Bash loop ran
about 18 times slower than outside. If the watchdog ejects Gthulhu in the guest
under heavier load, suspect the emulation first.
