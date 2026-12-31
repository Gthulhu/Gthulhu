"""r4crit.py 33|34 DIR: the criteria of the fourth round of ../weight-plan.txt for Gthulhu/qumun#33 and #34. #35 uses r3crit.py.
DIR holds session1-3cpu ... session3-4cpu for 33, and 3cpu/CASE and 4cpu/CASE for 34."""
import glob, json, os, statistics as st, sys
which, D = sys.argv[1:3]; med = st.median
E, K, KB = "eevdf-weighted", "gthulhu-kernel", "gthulhu-kernel-boost"
def flat(d, p=""):
    o = {}
    for k, v in d.items(): o.update(flat(v, p + k + "_") if isinstance(v, dict) else {p + k: v})
    return o
total = invalid = 0
def load(d):
    global total, invalid
    X = {}
    for f in sorted(glob.glob(f"{d}/rep*-*.json")):
        r = json.load(open(f)); total += 1
        if not r["valid"]: invalid += 1; print("INVALID", d, r["arm"], r["rep"], r["invalid_reasons"]); continue
        m = {}
        for name, w in r["workload"].items():
            for k, v in flat(w).items(): m[(name + "_" if name in ("batch", "plain") else "") + k] = v
        X.setdefault(r["arm"], {})[r["rep"]] = m
    return X
def cmp(X, a, b, k):
    """ratio of medians, pairs in which a is lower, pairs in which it is higher, pairs"""
    A, B = X.get(a, {}), X.get(b, {}); R = set(A) & set(B)
    if not R or any(k not in m for m in (*A.values(), *B.values())): return None
    return med(m[k] for m in A.values()) / med(m[k] for m in B.values()), sum(A[r][k] < B[r][k] for r in R), sum(A[r][k] > B[r][k] for r in R), len(R)
def verdict(cs):
    if None in cs: return "incomplete"
    v = ["better" if c[0] <= .9 and c[1] >= 4 else "worse" if c[0] >= 1.1 and c[2] >= 4 else "tie" for c in cs]
    return v[0] if len(set(v)) == 1 else "inconclusive: " + ", ".join(v)
def show(c): return "n/a" if c is None else f"{(c[0] - 1) * 100:+.1f}% ({c[1]}/{c[3]} lower)"
if which == "33":
    M = ("resp_p50_us", "resp_p99_us", "resp_p999_us", "batch_units_per_s"); S = {}
    for g in "34":
        for i in "123": S[g, i] = load(f"{D}/session{i}-{g}cpu")
        S[g, "all"] = {}
        for i in "123":
            for a, runs in S[g, i].items(): S[g, "all"].setdefault(a, {}).update({(i, r): m for r, m in runs.items()})
    for i in ("1", "2", "3"):
        cs = [cmp(S[g, i], KB, E, "resp_p999_us") for g in "34"]
        print(f"{'?' if None in cs else 'MET' if verdict(cs) == 'better' else 'MISS'} session {i}: p99.9 against EEVDF, 3 / 4 vCPUs: {show(cs[0])} / {show(cs[1])}")
    for base in (E, "reviewed", "ported", "main"):
        print(f"\nagainst {base}, all sessions")
        for g in "34":
            for a in ("main", "ported", "reviewed", KB):
                if a != base: print(f"  {g} vCPUs {a}: " + ", ".join(f"{k[:-3] if k.endswith('_us') else k} {show(cmp(S[g, 'all'], a, base, k))}" for k in M))
    if os.path.isdir(f"{D}/side-effect-4cpu"):
        X = load(f"{D}/side-effect-4cpu"); print("\nside effect on a thread without a priority, 4 vCPUs")
        for b in ("ported", "reviewed"): print(f"  against {b}: " + ", ".join(f"{k} {show(cmp(X, KB, b, k))}" for k in ("plain_resp_p50_us", "plain_resp_p99_us", "plain_resp_p999_us")))
else:
    C = {"game-server": "tick", "game-streaming": "frame", "rocksdb": "get", "colocation": "resp"}
    S = {(g, c): load(f"{D}/{g}cpu/{c}") for g in "34" for c in C}
    late = [m["overrun_pct"] for g in "34" for m in S[g, "game-server"].get(K, {}).values()]
    q1 = [verdict([cmp(S[g, c], K, E, f"{m}_p99_us") for g in "34"]) for c, m in C.items()]
    print(f"Q1 no policy, no worse than EEVDF with weights: {dict(zip(C, q1))}; most late ticks in a run {max(late, default=None)}% => "
          + ("?" if "incomplete" in q1 or not late else "YES" if "worse" not in q1 and max(late) < 50 else "NO"))
    h = {(c, a, g): cmp(S[g, c], a, E, "helper_units_per_s") for c in ("game-server", "game-streaming") for a in (K, KB) for g in "34"}
    print("Q2 helpers at least 90%: " + ("?" if None in h.values() else "YES" if all(v[0] >= .9 for v in h.values()) else "NO") + "".join(f"\n   {k}: {show(v)}" for k, v in h.items()))
    q3 = [cmp(S[g, "rocksdb"], KB, "old-boost", "get_p999_us") for g in "34"]
    print(f"Q3 RocksDB p99.9 with a policy against #33: {show(q3[0])} / {show(q3[1])} => {'YES' if verdict(q3) == 'better' else 'NO'} ({verdict(q3)})")
    for a, bs in ((KB, (E, "eevdf-nice", "eevdf-fifo", "old-boost", "reviewed-boost")), (K, (E, "eevdf-nice", "eevdf-fifo", "old", "reviewed")), ("old", (E,)), ("old-boost", (E,))):
        for b in bs:
            print(f"\n{a} against {b}")
            for c, m in C.items():
                if b in ("eevdf-nice", "eevdf-fifo") and c == "colocation": continue
                cs = [cmp(S[g, c], a, b, f"{m}_p99_us") for g in "34"]; print(f"  {c}: p99 {verdict(cs)}")
                for g, x in zip("34", cs): print(f"    {g} vCPUs: p99 {show(x)}, p99.9 {show(cmp(S[g, c], a, b, f'{m}_p999_us'))}, helpers {show(cmp(S[g, c], a, b, 'helper_units_per_s'))}, batch {show(cmp(S[g, c], a, b, 'batch_units_per_s'))}")
print(f"\n{total} runs, {invalid} invalid")
