#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Summarize a result directory, and fill the placeholders of a blog draft.

    summarize.py RESULTS                       # Markdown table on stdout
    summarize.py RESULTS --fill POST.md -o OUT.md

Each cell is the median over the valid repetitions of that repetition's
value, with [min, max]. Percentiles are never averaged or pooled. A
placeholder looks like {{case.arm.metric}}; one without data stays as it is.
"""
import argparse
import glob
import json
import os
import re
import statistics
import sys


def flatten(d, prefix=""):
    out = {}
    for k, v in d.items():
        if isinstance(v, dict):
            out.update(flatten(v, f"{prefix}{k}_"))
        elif isinstance(v, (int, float)):
            out[prefix + k] = v
    return out


def fmt(x):
    return f"{x:,.0f}" if abs(x) >= 1000 else f"{x:.1f}" if abs(x) >= 10 else f"{x:.2f}"


def load(path, allow_smoke):
    session = json.load(open(f"{path}/session.json"))
    if session["args"]["smoke"] and not allow_smoke:
        sys.exit("this is a --smoke run: it tests the kit and is not a measurement")
    runs = [json.load(open(p)) for p in glob.glob(f"{path}/rep*-*.json")]
    order, vals, invalid = session["args"]["arms"].split(","), {}, []
    for r in runs:
        if not r["valid"]:
            invalid.append((r["arm"], r["rep"], r["invalid_reasons"]))
            continue
        m = {}
        for name, w in r["workload"].items():
            m.update({(k if name != "batch" else f"batch_{k}"): v for k, v in flatten(w).items()})
        if "gthulhu_cpu_pct" in r:
            m["gthulhu_cpu_pct"] = r["gthulhu_cpu_pct"]
        for k, v in m.items():
            vals.setdefault((r["arm"], k), []).append(v)
    base = vals.get(("eevdf-weighted", "batch_units_per_s"))
    if base and statistics.median(base):
        b = statistics.median(base)
        for arm in order:
            if (arm, "batch_units_per_s") in vals:
                vals[arm, "batch_rel_pct"] = [100 * v / b for v in vals[arm, "batch_units_per_s"]]
    overloaded = [(r["arm"], r["rep"], r["notes"]) for r in runs if r["valid"] and r.get("notes")]
    return session, order, vals, invalid, overloaded


def cell(vals, arm, metric):
    v = vals.get((arm, metric))
    if not v:
        return None
    s = fmt(statistics.median(v))
    return s if len(v) == 1 else f"{s} [{fmt(min(v))}, {fmt(max(v))}]"


COLS = {
    "coloc": ["resp_p50_us", "resp_p99_us", "resp_p999_us", "wake_p99_us", "batch_units_per_s", "batch_rel_pct"],
    "llm": ["step_p50_us", "step_p99_us", "gpu_idle_p99_us", "gpu_busy_pct", "ttft_p99_us", "batch_units_per_s", "batch_rel_pct"],
    "game": ["tick_p50_us", "tick_p99_us", "tick_p999_us", "overrun_pct", "start_p99_us", "helper_units_per_s",
             "batch_units_per_s", "batch_rel_pct"],
    "stream": ["frame_p50_us", "frame_p99_us", "frame_p999_us", "late_pct", "helper_units_per_s", "batch_units_per_s",
               "batch_rel_pct"],
    "kv": ["get_p50_us", "get_p99_us", "get_p999_us", "put_p99_us", "l0_files", "pending_compaction_bytes",
           "batch_units_per_s", "batch_rel_pct"],
    "upf": ["fwd_p50_us", "fwd_p99_us", "fwd_p999_us", "loss_pct", "gen_late_p99_us", "batch_units_per_s", "batch_rel_pct"],
}

if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("results")
    ap.add_argument("--fill", metavar="POST.md")
    ap.add_argument("-o", metavar="OUT.md")
    ap.add_argument("--allow-smoke", action="store_true", help=argparse.SUPPRESS)
    a = ap.parse_args()
    session, order, vals, invalid, overloaded = load(a.results, a.allow_smoke)
    if a.fill and "TCG" in (session["env"].get("cpu") or ""):
        sys.exit("refusing to fill a post from an emulated session: the placeholders are for bare-metal results")
    case, env = session["case"], session["env"]

    if a.fill:
        if session["args"]["smoke"]:
            sys.exit("refusing to fill a post from a --smoke run")
        text, left = open(a.fill).read(), []

        def sub(m):
            c, arm, metric = m.group(1).split(".", 2)
            if c == "env":
                v = env.get(metric) if arm == case else None
            else:
                v = cell(vals, arm, metric) if c == case else None
            if v is None:
                left.append(m.group(1))
                return m.group(0)
            return str(v)

        text = re.sub(r"\{\{([a-z0-9_.-]+)\}\}", sub, text)
        open(a.o, "w").write(text) if a.o else print(text)
        print(f"{len(left)} placeholders left: {sorted(set(left))}", file=sys.stderr)
        sys.exit(0)

    if session["args"]["smoke"]:
        print("**SMOKE RUN: these numbers only show that the kit works. Do not publish.**\n")
    print(f"`{case}`: kernel {env['kernel']}, {env['cpu']}, {env['nproc']} CPUs, "
          f"{session['args']['duration']:g}s x {session['args']['reps']} reps, seed {session['args']['seed']}\n")
    cols = COLS[case] + (["gthulhu_cpu_pct"] if any(k == "gthulhu_cpu_pct" for _, k in vals) else [])
    print("| arm | valid reps | " + " | ".join(cols) + " |\n|---|" + "---:|" * (len(cols) + 1))
    for arm in order:
        n = max([len(v) for (x, _), v in vals.items() if x == arm] or [0])
        print(f"| {arm} | {n} | " + " | ".join(cell(vals, arm, c) or "-" for c in cols) + " |")
    print("\nMedian of per-repetition values, [min, max].")
    for arm, rep, notes in sorted(overloaded):
        print(f"\nOVERLOADED, included; percentiles are lower bounds: {arm} rep {rep}: {'; '.join(notes)}")
    for arm, rep, why in sorted(invalid):
        print(f"\nINVALID, excluded, report it next to the table: {arm} rep {rep}: {'; '.join(why)}")
