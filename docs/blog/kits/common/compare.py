#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Compare one arm, by default the boosted one, with others, by the rule in the emulated sessions' plans.

    compare.py tick|frame|get|resp [--arm ARM] [--against ARM,ARM] [--by METRIC] RESULTS...

BEATS: the median of METRIC (p99) is at least 10% lower and at least 4 of 5 repetitions are
lower, in every session given. LOSES is the mirror image. Values are unrounded; repetitions
are paired. A repetition without a valid run on either side counts for neither: 4 still have to
be lower. METRIC is a latency: for throughput, read the printed ratio.
"""
import argparse
import json
import statistics as st

ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
ap.add_argument("latency", choices=("tick", "frame", "get", "resp"))
ap.add_argument("--arm", default="gthulhu-kernel-boost")
ap.add_argument("--against", default="eevdf-weighted,eevdf-nice,eevdf-fifo,gthulhu-kernel")
ap.add_argument("--by", default="p99", choices=("p50", "p99", "p99.9"))
ap.add_argument("results", nargs="+")
args = ap.parse_args()
BOOST, m = args.arm, args.latency


def value(path):
    def get(w):
        for key in path:
            w = w[key]
        return w
    return get


metrics = {n: value(("service", m, k)) for n, k in (("p50", "p50_us"), ("p99", "p99_us"), ("p99.9", "p999_us"))}
if m == "get":
    metrics["put p99"] = value(("service", "put", "p99_us"))
elif m != "resp":
    metrics["helpers"] = value(("service", "helper_units_per_s"))
metrics["batch"] = value(("batch", "units_per_s"))


def runs(d, arm):
    return [json.load(open(f"{d}/rep{i}-{arm}.json")).get("workload") for i in range(5)]


for arm in args.against.split(","):
    verdicts = []
    print(f"## {BOOST} against {arm}" + (f", by {args.by}" if args.by != "p99" else ""))
    for d in args.results:
        base, boost, out = runs(d, arm), runs(d, BOOST), []
        for name, f in metrics.items():
            x, y = [f(w) if w else None for w in base], [f(w) if w else None for w in boost]
            r = st.median(q for q in y if q is not None) / st.median(p for p in x if p is not None)
            pairs = [(p, q) for p, q in zip(x, y) if None not in (p, q)]
            lower, higher = sum(q < p for p, q in pairs), sum(q > p for p, q in pairs)
            out.append(f"{name} {r - 1:+.1%} ({lower}/{len(pairs)} lower)")
            if name == args.by:
                verdicts.append("beats" if r <= 0.9 and lower >= 4 else "loses" if r >= 1.1 and higher >= 4 else "tie")
        print(f"{d.rstrip('/').split('/')[-1]}: " + "; ".join(out))
    print("=> " + (verdicts[0].upper() if len(set(verdicts)) == 1 else "INCONCLUSIVE: " + ", ".join(verdicts)) + "\n")
