#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Compare the boosted arm with every other one, by the rule in the emulated sessions' plan.txt.

    compare.py tick|frame|get RESULTS...

BEATS: the median p99 is at least 10% lower and at least 4 of 5 repetitions are lower, in
every session given. LOSES is the mirror image. Values are unrounded; repetitions are paired.
"""
import json
import statistics as st
import sys

BOOST = "gthulhu-kernel-boost"
m = sys.argv[1]


def value(path):
    def get(w):
        for key in path:
            w = w[key]
        return w
    return get


metrics = {n: value(("service", m, k)) for n, k in (("p50", "p50_us"), ("p99", "p99_us"), ("p99.9", "p999_us"))}
if m == "get":
    metrics["put p99"] = value(("service", "put", "p99_us"))
else:
    metrics["helpers"] = value(("service", "helper_units_per_s"))
metrics["batch"] = value(("batch", "units_per_s"))


def runs(d, arm):
    return [json.load(open(f"{d}/rep{i}-{arm}.json"))["workload"] for i in range(5)]


for arm in ("eevdf-weighted", "eevdf-nice", "eevdf-fifo", "gthulhu-kernel"):
    verdicts = []
    print(f"## {BOOST} against {arm}")
    for d in sys.argv[2:]:
        base, boost, out = runs(d, arm), runs(d, BOOST), []
        for name, f in metrics.items():
            x, y = [f(w) for w in base], [f(w) for w in boost]
            r = st.median(y) / st.median(x)
            lower, higher = sum(q < p for p, q in zip(x, y)), sum(q > p for p, q in zip(x, y))
            out.append(f"{name} {r - 1:+.1%} ({lower}/5 lower)")
            if name == "p99":
                verdicts.append("beats" if r <= 0.9 and lower >= 4 else "loses" if r >= 1.1 and higher >= 4 else "tie")
        print(f"{d.rstrip('/').split('/')[-1]}: " + "; ".join(out))
    print("=> " + (verdicts[0].upper() if len(set(verdicts)) == 1 else "INCONCLUSIVE: " + ", ".join(verdicts)) + "\n")
