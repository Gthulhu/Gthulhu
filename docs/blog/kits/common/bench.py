#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Bare-metal experiment harness shared by the kits. Python stdlib only.

One "arm" is one scheduler configuration. Per repetition every arm runs once,
in shuffled order. An arm's run is: attach (or verify detached) -> start the
workload in its cgroups -> measure -> verify nothing changed underneath ->
detach. Any run whose scheduler was not what the arm says, from start to end,
is recorded as invalid: it is listed in the summary but not averaged in.
"""
import argparse
import datetime
import hashlib
import json
import os
import platform
import random
import re
import signal
import subprocess
import sys
import time

from strategy_server import StrategyServer, threads

HERE = os.path.dirname(os.path.abspath(__file__))
BIN = os.path.join(HERE, "bin")
SCX = os.environ.get("BENCH_SCX_SYSFS", "/sys/kernel/sched_ext")  # overridden only by the tests
CG = "/sys/fs/cgroup"
ROOT = os.path.join(CG, "gthulhu-bench")

# cpu.weight values kubelet/runc would set (cgroup v2, classic conversion):
# a 2-CPU request -> shares 2048 -> weight 79; a BestEffort pod -> weight 1.
K8S = dict(latency=79, batch=1)
EQUAL = dict(latency=100, batch=100)

ARMS = {
    # name: (gthulhu mode or None, boost?, batch running?, cpu.weight, batch cpu.idle)
    "eevdf-solo":           (None, False, False, K8S, 0),
    "eevdf-equal":          (None, False, True, EQUAL, 0),
    "eevdf-weighted":       (None, False, True, K8S, 0),
    "eevdf-idle":           (None, False, True, K8S, 1),
    # What Linux offers per thread: helpers at nice 19 (needs no privilege), or the
    # critical threads in the real-time class (needs CAP_SYS_NICE). Only for cases
    # that name their helper threads.
    "eevdf-nice":           (None, False, True, K8S, 0),
    "eevdf-fifo":           (None, False, True, K8S, 0),
    "gthulhu-solo":         ("kernel", True, False, K8S, 0),
    "gthulhu-kernel":       ("kernel", False, True, K8S, 0),
    "gthulhu-kernel-boost": ("kernel", True, True, K8S, 0),
    "gthulhu-user":         ("user", False, True, K8S, 0),
    "gthulhu-user-boost":   ("user", True, True, K8S, 0),
}


def read(path, default=None):
    try:
        with open(path) as f:
            return f.read().strip()
    except OSError:
        return default


def write(path, value):
    with open(path, "w") as f:
        f.write(str(value))


def log(*a):
    print(time.strftime("%H:%M:%S"), *a, flush=True)


def wait_for(cond, timeout, step=0.1):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        if cond():
            return True
        time.sleep(step)
    return bool(cond())


# ---------------------------------------------------------------- sched_ext

def scx_state():
    """What the kernel says is scheduling this machine."""
    return {"state": read(f"{SCX}/state", "absent"), "ops": read(f"{SCX}/root/ops", ""),
            "enable_seq": read(f"{SCX}/enable_seq", ""), "nr_rejected": read(f"{SCX}/nr_rejected", "")}


def scx_off():
    return scx_state()["state"] in ("disabled", "absent")


class Gthulhu:
    def __init__(self, binary, mode, port, logfile):
        self.binary, self.mode, self.logfile = binary, mode, logfile
        self.cfg = logfile + ".yaml"
        # kernel_mode true is the Helm chart default, false the config.yaml
        # default. The monitor is off: it is a separate feature with its own
        # cost. public_key_path must be non-empty for strategies to be
        # fetched, but is never opened while auth is off.
        write(self.cfg, f"""monitor:
  enabled: false
scheduler:
  mode: gthulhu
  slice_ns_default: 20000000
  slice_ns_min: 1000000
  kernel_mode: {'true' if mode == 'kernel' else 'false'}
  max_time_watchdog: true
api:
  enabled: {'true' if port else 'false'}
  url: http://127.0.0.1:{port or 0}
  interval: 1
  public_key_path: unused
  auth_enabled: false
debug: false
early_processing: false
builtin_idle: false
""")
        self.proc = None

    def attach(self):
        if not scx_off():
            raise RuntimeError(f"another sched_ext scheduler is attached: {scx_state()}")
        # "scheduler", never "daemon": the daemon re-attaches 2s after an
        # ejection, which would hide it.
        self.out = open(self.logfile, "w")
        self.proc = subprocess.Popen([self.binary, "scheduler", "-config", self.cfg], stdout=self.out,
                                     stderr=subprocess.STDOUT, start_new_session=True)
        up = lambda: scx_state()["state"] == "enabled" and scx_state()["ops"].startswith("goland")
        wait_for(lambda: up() or self.proc.poll() is not None, 120)  # an emulated guest needs up to 30
        if not up() or self.proc.poll() is not None:
            rc = self.proc.poll()
            self.detach()
            raise RuntimeError(f"Gthulhu did not attach (exit code {rc}); see {self.logfile} and dmesg")

    def cpu_s(self):
        s = read(f"/proc/{self.proc.pid}/stat")
        if not s:
            return None
        f = s.rsplit(")", 1)[1].split()
        return (int(f[11]) + int(f[12])) / os.sysconf("SC_CLK_TCK")

    def detach(self):
        """Returns "clean", or how it had to be forced."""
        how = "clean"
        if self.proc and self.proc.poll() is None:
            self.proc.send_signal(signal.SIGTERM)
            try:
                self.proc.wait(20)
            except subprocess.TimeoutExpired:
                how = "sigkill"  # closes the struct_ops link, so the kernel reverts to EEVDF
                self.proc.kill()
                self.proc.wait()
        if not wait_for(scx_off, 10):
            how = "sysrq"
            write("/proc/sysrq-trigger", "S")
            if not wait_for(scx_off, 10):
                raise RuntimeError(f"sched_ext still active after SysRq-S: {scx_state()}")
        if self.proc:
            self.out.close()
        return how


# ----------------------------------------------------------------- cgroups

def cgroup_setup():
    if "cpu" not in (read(f"{CG}/cgroup.controllers") or "").split():
        sys.exit(f"cgroup v2 with the cpu controller is required at {CG} (or pass --smoke)")
    write(f"{CG}/cgroup.subtree_control", "+cpu")
    os.makedirs(ROOT, exist_ok=True)
    write(f"{ROOT}/cgroup.subtree_control", "+cpu")
    for g in ("latency", "batch", "loadgen"):
        os.makedirs(f"{ROOT}/{g}", exist_ok=True)


def cgroup_cleanup():
    for g in ("latency", "batch", "loadgen", "."):
        try:
            os.rmdir(os.path.normpath(f"{ROOT}/{g}"))
        except OSError:
            pass


# ---------------------------------------------------------------- one run

def start(proc, use_cg):
    argv = [os.path.join(BIN, proc["cmd"][0])] + [str(a) for a in proc["cmd"][1:]]

    def pre():
        if use_cg:
            write(f"{ROOT}/{proc['group']}/cgroup.procs", os.getpid())
        if proc.get("cpus"):
            os.sched_setaffinity(0, proc["cpus"])

    return subprocess.Popen(argv, stdout=subprocess.PIPE, text=True, preexec_fn=pre,
                            start_new_session=True)  # own group, so its forks can be killed too


def hint(arm, case, pids):
    """Apply the per-thread hint of an eevdf-nice or eevdf-fifo arm."""
    if arm == "eevdf-nice":
        for tid, _, _ in threads(pids, case.helper_comm):
            os.setpriority(os.PRIO_PROCESS, tid, 19)
    else:
        for tid, _, _ in threads(pids, case.boost_comm):
            os.sched_setscheduler(tid, os.SCHED_FIFO, os.sched_param(1))


def hint_lost(arm, case, pids):
    comm = case.helper_comm if arm == "eevdf-nice" else case.boost_comm
    ts = threads(pids, comm)
    ok = (lambda t: os.getpriority(os.PRIO_PROCESS, t) == 19) if arm == "eevdf-nice" else (
        lambda t: os.sched_getscheduler(t) == os.SCHED_FIFO)
    return [t for t in ts if not ok(t[0])] or (not ts and "no thread matched")


def run_arm(arm, case, a, ipu, prefix):
    v = a.variants.get(arm, {})
    binary, slice_us = v.get("gthulhu", a.gthulhu), v.get("slice_us", a.slice_us)
    priority = v.get("priority", a.priority)
    mode, boost, with_batch, weights, idle = ARMS[v.get("arm", arm)]
    res = {"arm": arm, "valid": False, "invalid_reasons": [], "smoke": a.smoke}
    bad = res["invalid_reasons"].append
    gth = server = None
    kids = {}
    if not scx_off():
        raise RuntimeError(f"a sched_ext scheduler is already attached: {scx_state()}")
    if not a.smoke:
        write(f"{ROOT}/latency/cpu.weight", weights["latency"])
        write(f"{ROOT}/batch/cpu.idle", 0)
        write(f"{ROOT}/batch/cpu.weight", weights["batch"])
        if idle:
            write(f"{ROOT}/batch/cpu.idle", 1)
    try:
        if mode:
            if boost:
                server = StrategyServer(0, case.boost_comm, priority, slice_us, pids=[])
            gth = Gthulhu(binary, mode, server and server.port, prefix + ".gthulhu.log")
            gth.attach()
        res["scx_before"] = before = scx_state()
        res["loadavg"] = read("/proc/loadavg")
        if hasattr(case, "prepare"):
            case.prepare(a, BIN)
        begin = time.monotonic_ns() + 1_000_000_000
        common = ["--start-ns", begin, "--ipu", ipu, "--warmup", a.warmup, "--duration", a.duration]
        for p in case.procs(a):
            if p["group"] == "batch" and not with_batch:
                continue
            kids[p["name"]] = start({**p, "cmd": p["cmd"] + common},
                                    not a.smoke)
        lat = [k.pid for p in case.procs(a) if p["group"] == "latency" for k in [kids[p["name"]]]]
        if server:
            server.pids = lat

        hinted = arm in ("eevdf-nice", "eevdf-fifo")
        if hinted:
            time.sleep(max(0, begin / 1e9 + a.warmup / 2 - time.monotonic()))
            hint(arm, case, lat)

        # Sample the scheduler and its CPU time only inside the measured window.
        t0 = begin / 1e9
        time.sleep(max(0, t0 + a.warmup - time.monotonic()))
        boosted = threads(lat, case.boost_comm)
        cpu0 = gth.cpu_s() if gth else None
        seen, lost = set(), "never checked"
        while time.monotonic() - t0 < a.warmup + a.duration:
            seen.add(tuple(sorted(scx_state().items())))
            if hinted and time.monotonic() - t0 < a.warmup + a.duration - 0.5:  # later, threads start to exit
                lost = hint_lost(arm, case, lat)
            time.sleep(min(1, max(0.01, t0 + a.warmup + a.duration - time.monotonic())))
        cpu1 = gth.cpu_s() if gth else None
        if hinted and lost:
            bad(f"per-thread hint missing near the end: {lost}")

        res["workload"] = {}
        for name, k in kids.items():
            try:
                out, _ = k.communicate(timeout=60)
                if k.returncode:
                    raise ValueError(f"exit code {k.returncode}")
                res["workload"][name] = json.loads(out)
            except (subprocess.TimeoutExpired, ValueError) as e:
                bad(f"{name}: {e}")
        res["scx_after"] = after = scx_state()

        want = "enabled" if mode else None
        for s in seen | {tuple(sorted(after.items()))}:
            s = dict(s)
            if mode and (s["state"] != want or s["enable_seq"] != before["enable_seq"]):
                bad(f"scheduler ejected or replaced during the run: {s}")
            if not mode and s["state"] not in ("disabled", "absent"):
                bad(f"a sched_ext scheduler appeared during an EEVDF run: {s}")
        if mode and after["nr_rejected"] != before["nr_rejected"]:
            bad(f"tasks rejected by sched_ext: {before['nr_rejected']} -> {after['nr_rejected']}")
        if gth:
            if gth.proc.poll() is not None:
                bad(f"Gthulhu exited during the run with code {gth.proc.returncode}")
            if cpu0 is not None and cpu1 is not None:
                res["gthulhu_cpu_pct"] = round(100 * (cpu1 - cpu0) / a.duration, 2)
        if server:
            res["boosted_threads"] = [list(t) for t in boosted]
            missing = [t for t in boosted if t[0] not in server.served]
            if not boosted or missing:
                bad(f"strategies never fetched for threads: {missing or 'none matched'}")
            if mode == "kernel":
                text = read(prefix + ".gthulhu.log", "")
                lost = [t for t in boosted if not re.search(rf'"Updated priority task" pid={t[0]}\b', text)]
                if lost:
                    bad(f"kernel mode did not log a priority for threads: {lost}")
        # Overload is an outcome, not a broken run: dropping it would hide the
        # worst results. Only a broken *setup* invalidates.
        res["notes"] = list(case.overload(res["workload"]))
        for why in case.check(res["workload"]):
            bad(why)
    finally:
        for k in kids.values():
            if k.poll() is None:
                os.killpg(k.pid, signal.SIGKILL)
                k.wait()
        if gth and gth.proc:
            res["detach"] = gth.detach()
            if res["detach"] != "clean":
                bad(f"unclean detach: {res['detach']}")
        if server:
            server.close()
    res["valid"] = not res["invalid_reasons"]
    return res


# ------------------------------------------------------------------- main

def environment(a, ipu):
    def sh(*cmd):
        try:
            return subprocess.run(cmd, capture_output=True, text=True, timeout=10).stdout.strip()
        except (OSError, subprocess.TimeoutExpired):
            return ""
    cpu = re.search(r"model name\s*:\s*(.*)", read("/proc/cpuinfo", ""))
    env = {
        "kernel": platform.release(), "machine": platform.machine(), "cpu": cpu.group(1) if cpu else "",
        "nproc": os.cpu_count(), "smt": read("/sys/devices/system/cpu/smt/active"),
        "governor": read("/sys/devices/system/cpu/cpu0/cpufreq/scaling_governor", "n/a"),
        "virt": sh("systemd-detect-virt"), "preempt": read("/sys/kernel/debug/sched/preempt", "n/a"),
        "cmdline_flags": [w for w in (read("/proc/cmdline") or "").split()
                          if re.match(r"(isolcpus|nohz_full|rcu_nocbs|preempt|mitigations|intel_idle|processor)", w)],
        "ipu": ipu, "sched_ext_present": os.path.isdir(SCX),
    }
    def sha256(path):
        with open(path, "rb") as f:
            return hashlib.sha256(f.read()).hexdigest()
    if a.variants:
        env["variant_sha256"] = {name: sha256(v["gthulhu"]) for name, v in a.variants.items()}
    if a.gthulhu:
        env["gthulhu_sha256"] = sha256(a.gthulhu)
        env["gthulhu_commit"] = sh("git", "-C", os.path.dirname(a.gthulhu), "describe", "--always", "--dirty")
    return env


def variant(text):
    m = re.fullmatch(r"([a-z0-9-]+)=(gthulhu-[a-z-]+),([^,]+)(?:,(\d+)(?:,([1-9]\d*))?)?", text)
    if not m or m[2] not in ARMS or m[1] in ARMS or not os.path.isfile(m[3]):
        raise argparse.ArgumentTypeError(f"{text!r} is not NAME=GTHULHU_ARM,BINARY[,SLICE_US[,PRIORITY]]")
    return m[1], {"arm": m[2], "gthulhu": os.path.abspath(m[3]), **({"slice_us": int(m[4])} if m[4] else {}),
                  **({"priority": int(m[5])} if m[5] else {})}


def main(case):
    ap = argparse.ArgumentParser(description=case.__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--gthulhu", help="path to the built Gthulhu binary (./main)")
    ap.add_argument("--arms", default=",".join(case.arms), help="comma-separated; default: %(default)s")
    ap.add_argument("--variant", action="append", default=[], type=variant, metavar="NAME=ARM,BINARY[,SLICE_US[,PRIORITY]]",
                    help="also run gthulhu arm ARM with another build, slice or priority, as arm NAME in the same shuffled "
                         "session; repeatable")
    ap.add_argument("--reps", type=int, default=5)
    ap.add_argument("--duration", type=float, default=60, help="measured seconds per run")
    ap.add_argument("--warmup", type=float, default=10)
    ap.add_argument("--priority", type=int, default=1, help="strategy priority, lower is stronger; kernel mode: 1-9 preempt")
    ap.add_argument("--slice-us", type=float, default=5000, help="time slice of boosted threads")
    ap.add_argument("--seed", type=int, default=None, help="arm order; recorded in the results")
    ap.add_argument("--out", help="result directory")
    ap.add_argument("--smoke", action="store_true",
                    help="skip root and cgroups, to test the kit itself; results are not measurements")
    case.args(ap)
    a = ap.parse_args()
    arms = a.arms.split(",")
    if unknown := [x for x in arms if x not in ARMS]:
        ap.error(f"unknown arms {unknown}; known: {list(ARMS)}")
    a.variants = dict(a.variant)
    del a.variant
    if not hasattr(case, "helper_comm") and {"eevdf-nice", "eevdf-fifo"} & set(arms):
        ap.error("this case has no helper threads, so no eevdf-nice or eevdf-fifo arm")
    arms += a.variants
    a.arms = ",".join(arms)
    if a.priority < 1:
        ap.error("--priority must be > 0: Gthulhu treats 0 as 'no boost'")
    if any(x in a.variants or ARMS[x][0] for x in arms):
        if not a.gthulhu:
            ap.error("--gthulhu is required for the gthulhu-* arms")
        a.gthulhu = os.path.abspath(a.gthulhu)
        if not os.path.isdir(SCX):
            sys.exit(f"{SCX} is missing: this kernel lacks CONFIG_SCHED_CLASS_EXT. "
                     "Use --arms with only eevdf-* arms, or another machine.")
    if not a.smoke and os.geteuid():
        sys.exit("run as root")
    if not scx_off():
        sys.exit(f"a sched_ext scheduler is already attached: {scx_state()}")

    # Ctrl-C already unwinds through the cleanup; make a kill or a dropped SSH
    # session do the same instead of leaving Gthulhu attached.
    for sig in (signal.SIGTERM, signal.SIGHUP):
        signal.signal(sig, lambda *_: sys.exit("interrupted"))
    if not a.smoke:
        cgroup_setup()  # before anything slow, so a wrong host fails at once
    subprocess.run(["make", "-s", "-C", HERE, "all", *(f"bin/{p}" for p in getattr(case, "programs", []))], check=True)
    ipu = float(subprocess.run([f"{BIN}/calib"], capture_output=True, text=True, check=True).stdout)
    out = a.out or os.path.join(case.dir, "results", datetime.datetime.now().strftime("%Y%m%d-%H%M%S"))
    os.makedirs(out)
    a.seed = a.seed if a.seed is not None else random.randrange(1 << 30)
    rng = random.Random(a.seed)
    json.dump({"case": case.name, "args": vars(a), "env": environment(a, ipu)},
              open(f"{out}/session.json", "w"), indent=1)
    total = a.reps * len(arms)
    log(f"{total} runs, about {total * (a.warmup + a.duration + 8) / 60:.0f} min -> {out}")
    n = 0
    try:
        for rep in range(a.reps):
            order = arms[:]
            rng.shuffle(order)
            for arm in order:
                n += 1
                prefix = f"{out}/rep{rep}-{arm}"
                try:
                    res = run_arm(arm, case, a, ipu, prefix)
                except RuntimeError as e:
                    res = {"arm": arm, "valid": False, "smoke": a.smoke, "invalid_reasons": [str(e)]}
                res["rep"] = rep
                json.dump(res, open(prefix + ".json", "w"), indent=1)
                log(f"[{n}/{total}] rep {rep} {arm}: " + ("ok" if res["valid"] else f"INVALID {res['invalid_reasons']}"))
                if not scx_off():
                    sys.exit("stopping: sched_ext is still attached")
                time.sleep(2)
    finally:
        if not a.smoke:
            cgroup_cleanup()
    subprocess.run([sys.executable, f"{HERE}/summarize.py", out] + (["--allow-smoke"] if a.smoke else []))
