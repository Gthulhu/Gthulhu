"""r3crit.py DIR: the criteria and comparisons of the third round of ../weight-plan.txt. DIR holds r3-3/ and r3-4/."""
import glob, json, statistics as st, sys
D = sys.argv[1]; G = ("3", "4"); med = st.median
CASES = {"game-server": ("tick_p99_us", "helper_units_per_s"), "game-streaming": ("frame_p99_us", "helper_units_per_s"),
         "rocksdb": ("get_p99_us", None), "colocation": ("resp_p99_us", None)}
P999 = {c: m.replace("p99", "p999") for c, (m, _) in CASES.items()}
def flat(d, p=""):
    o = {}
    for k, v in d.items():
        o.update(flat(v, p + k + "_") if isinstance(v, dict) else {p + k: v})
    return o
X = {}; bad = []; n = 0
for g in G:
    for c in CASES:
        for f in sorted(glob.glob(f"{D}/r3-{g}/?-{c}/rep*-*.json")):
            r = json.load(open(f)); part = f.split("/")[-2][0]; n += 1
            if not r["valid"]:
                bad.append((g, c, part, r["arm"], r["rep"], r["invalid_reasons"])); continue
            m = {}
            for name, w in r["workload"].items():
                for k, v in flat(w).items(): m[("batch_" if name == "batch" else "") + k] = v
            m["cpu"] = r.get("gthulhu_cpu_pct", 0)
            X.setdefault((g, c, r["arm"]), {})[part, r["rep"]] = m
def med_(g, c, a, k): v = [m[k] for m in X.get((g, c, a), {}).values() if k in m]; return med(v) if v else None
def rat(g, c, a, b, k):
    x, y = med_(g, c, a, k), med_(g, c, b, k); return None if not x or not y else 100 * (x / y - 1)
def less(g, c, a, b, k, by=0):
    A, B = X.get((g, c, a), {}), X.get((g, c, b), {}); R = sorted(set(A) & set(B))
    return sum(A[r][k] < B[r][k] * (1 - by) for r in R), len(R)
def pc(x): return "  n/a" if x is None else f"{x:+.1f}%"
E, K, KB = "eevdf-weighted", "gthulhu-kernel", "gthulhu-kernel-boost"
def crit(name, vals, ok):
    done = all(v is not None for _, v in vals)
    print(f"{'?   ' if not done else 'MET ' if all(ok(v) for _, v in vals) else 'MISS'} {name}\n      " +
          ", ".join(f"{l} {pc(v)}{'' if v is None or ok(v) else ' <-'}" for l, v in vals))
print(f"{n} runs, {len(bad)} invalid"); [print("INVALID", *b) for b in bad]
def crits(K, KB, B):
    crit("1 rocksdb p99.9 vs eevdf-weighted, no policy, <= +10%", [(g, rat(g, "rocksdb", K, E, "get_p999_us")) for g in G], lambda v: v <= 10)
    h, t = less("3", "rocksdb", K, B, "get_p999_us", .1); print(f"{'?   ' if not t else 'MET ' if h >= 8 else 'MISS'} 2 rocksdb p99.9 at least 10% below {B}, 3 vCPUs: {h} of {t} (median {pc(rat('3','rocksdb',K,B,'get_p999_us'))}; 4 vCPUs {pc(rat('4','rocksdb',K,B,'get_p999_us'))})")
    H = ("game-server", "game-streaming", "rocksdb")
    for a, l in ((K, "no policy"), (KB, "policy")): crit(f"4 batch vs eevdf-weighted, {l}, >= -10%", [(f"{c}/{g}", rat(g, c, a, E, "batch_units_per_s")) for c in H for g in G], lambda v: v >= -10)
    for a, l in ((K, "no policy"), (KB, "policy")): crit(f"5 batch, colocation, {l}, >= -3%", [(g, rat(g, "colocation", a, E, "batch_units_per_s")) for g in G], lambda v: v >= -3)
    for a, l in ((K, "no policy"), (KB, "policy")): crit(f"6 helpers vs eevdf-weighted, {l}, >= -5%", [(f"{c}/{g}", rat(g, c, a, E, "helper_units_per_s")) for c in H[:2] for g in G], lambda v: v >= -5)
    crit(f"7 primary p99 with a policy vs {B}-boost, <= +10%", [(f"{c}/{g}", rat(g, c, KB, B + "-boost", CASES[c][0])) for c in CASES for g in G], lambda v: v <= 10)
    o = [m["overrun_pct"] for g in G for m in X.get((g, "game-server", K), {}).values()]; print(f"{'?   ' if not o else 'MET ' if max(o) < 50 else 'MISS'} 8 overruns without a policy, max {max(o) if o else 'n/a'}%")
print("\n== kernel mode"); crits(K, KB, "before")
print("\n== user mode, the same numbers (no criteria were set)"); crits("gthulhu-user", "gthulhu-user-boost", "before-user")
def cmp(a, b):
    print(f"\n{a} against {b}")
    for c, (p, h) in CASES.items():
        V = []
        for g in G:
            k = p; x = rat(g, c, a, b, k); l, t = less(g, c, a, b, k); hi = t - l
            need = -(-4 * t // 5) if t else 99
            V.append("beats" if x is not None and x <= -10 and l >= need else "loses" if x is not None and x >= 10 and hi >= need else "tie")
            y = rat(g, c, a, b, P999[c]); print(f"  {c}/{g}: p99 {pc(x)} ({l}/{t} lower), p99.9 {pc(y)}, helpers {pc(rat(g, c, a, b, h)) if h else '-'}, batch {pc(rat(g, c, a, b, 'batch_units_per_s'))}")
        print(f"    => {V[0].upper() if V[0] == V[1] else 'INCONCLUSIVE: ' + ', '.join(V)}")
for a, b in (("gthulhu-kernel", E), ("gthulhu-kernel-boost", E), ("gthulhu-kernel", "before"), ("gthulhu-kernel-boost", "before-boost"), ("gthulhu-kernel", "equal-only"), ("equal-only", "before"),
             ("gthulhu-user", "before-user"), ("gthulhu-user-boost", "before-user-boost"), ("gthulhu-user", E), ("gthulhu-user-boost", E), ("gthulhu-user", "gthulhu-kernel"), ("gthulhu-user-boost", "gthulhu-kernel-boost")): cmp(a, b)
