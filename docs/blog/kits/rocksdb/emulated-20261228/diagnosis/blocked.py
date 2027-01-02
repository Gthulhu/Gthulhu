#!/usr/bin/env python3
"""blocked.py TRACE.gz... : why do kv-read threads stop in the middle of work?

Each time a reader leaves the CPU other than to wait for its timer is split by cause: preempted,
or blocked until another thread woke it. For blocks, shows who the waker was and whether that
thread was running, waiting for a CPU, or asleep in the meantime.
"""
import bisect, collections, gzip, re, sys
L = re.compile(r'^\s*(.+)-(\d+)\s+\[(\d+)\]\s+(\S+)\s+([\d.]+): (\w+): (.*)')
SW = re.compile(r'prev_comm=(.*) prev_pid=(\d+) prev_prio=\d+ prev_state=(\S+) ==> next_comm=(.*) next_pid=(\d+)')
WK = re.compile(r'comm=(.*) pid=(\d+) ')
for path in sys.argv[1:]:
    ev = collections.defaultdict(list); wake = collections.defaultdict(list); name = {}
    for line in gzip.open(path, 'rt', errors='replace'):
        m = L.match(line)
        if not m: continue
        t = float(m[5]) * 1e3
        if m[6] == 'sched_switch':
            a = SW.search(m[7])
            if a:
                ev[a[2]].append((t, 'R' if a[3][0] == 'R' else 'S')); ev[a[5]].append((t, 'on')); name[a[2]] = a[1]; name[a[5]] = a[4]
        elif m[6] == 'sched_waking':
            a = WK.search(m[7])
            if a:
                ev[a[2]].append((t, 'wake')); wake[a[2]].append((t, m[2], 'h' in m[4] or 's' in m[4]))
    def split(pid, t0, t1):
        """ms spent running, waiting for a CPU and asleep in [t0, t1]"""
        out = {'run': 0, 'wait': 0, 'sleep': 0}; e = ev[pid]; i = bisect.bisect_left(e, (t0,)) - 1
        st = 'sleep'; t = t0
        if i >= 0: st = {'on': 'run', 'R': 'wait', 'wake': 'wait', 'S': 'sleep'}[e[i][1]]
        for u, k in e[i + 1:]:
            u = min(u, t1); out[st] += u - t; t = u
            if u >= t1: break
            st = {'on': 'run', 'R': 'wait', 'S': 'sleep', 'wake': 'wait' if st == 'sleep' else st}[k]
        return out
    print('==', path.split('/')[-1])
    rows = []
    for pid in [p for p, n in name.items() if n == 'kv-read']:
        off = None
        for t, k in ev[pid]:
            if k in 'RS': off = (t, k)
            elif k == 'on' and off:
                t0, why = off; off = None
                if why == 'R': rows.append((t - t0, 'preempted', None, None)); continue
                w = [x for x in wake[pid] if t0 <= x[0] <= t]
                if not w or w[0][2]: rows.append((t - (w[0][0] if w else t0), 'timer wakeup delay', None, None)); continue
                rows.append((t - t0, 'blocked, woken by ' + re.sub(r'\d+$', '', name.get(w[0][1], '?')), split(w[0][1], t0, w[0][0]), t - w[0][0]))
    g = collections.defaultdict(list)
    for r in rows: g[r[1]].append(r)
    for k, v in sorted(g.items(), key=lambda x: -sum(r[0] for r in x[1])):
        long = [r for r in v if r[0] >= 10]
        s = f'{k:38} n={len(v):6} total={sum(r[0] for r in v):8.0f} ms max={max(r[0] for r in v):6.1f} ms, >=10 ms: {len(long)}'
        if long and long[0][2]:
            s += ' (mean %.1f ms; waker ran %.1f, waited for a CPU %.1f, slept %.1f; reader then waited %.1f)' % (
                sum(r[0] for r in long) / len(long), *(sum(r[2][q] for r in long) / len(long) for q in ('run', 'wait', 'sleep')), sum(r[3] for r in long) / len(long))
        print(s)
