"""spikes.py TRACE.gz... : each interval >= 10 ms in which a kv-read thread was waiting (for a CPU, or for another
thread) and what ran on each CPU meanwhile."""
import gzip,re,sys,bisect,collections
L=re.compile(r'^\s*(.+)-(\d+)\s+\[(\d+)\]\s+(\S+)\s+([\d.]+): (\w+): (.*)')
SW=re.compile(r'prev_comm=(.*) prev_pid=(\d+) prev_prio=\d+ prev_state=(\S+) ==> next_comm=(.*) next_pid=(\d+)')
WK=re.compile(r'comm=(.*) pid=(\d+) ')
for path in sys.argv[1:]:
    print('==',path.split('/')[-1]); run=collections.defaultdict(list); off={}; wk={}; ev=[]
    for l in gzip.open(path,'rt',errors='replace'):
        m=L.match(l)
        if not m: continue
        t=float(m[5])*1e3
        if m[6]=='sched_waking':
            a=WK.search(m[7])
            if a and a[1]=='kv-read' and a[2] not in wk: wk[a[2]]=(t,m[1],any(c in m[4][:4] for c in 'hs'))
        if m[6]!='sched_switch': continue
        a=SW.search(m[7])
        if not a: continue
        run[int(m[3])].append((t,a[4]))
        if a[1]=='kv-read': off[a[2]]=(t,a[3][0]); wk.pop(a[2],None)
        if a[4]=='kv-read' and a[5] in off:
            t0,s=off.pop(a[5]); w=wk.pop(a[5],None)
            if s=='R': k='preempted'
            elif w and w[2]: k='timer fired'; t0=w[0]
            else: k='blocked, woken by '+(w[1] if w else '?')+(f' {t-w[0]:.1f} ms before it ran' if w else '')
            if t-t0>=10: ev.append((t0,t,a[5],k))
    for t0,t,p,k in ev:
        print(f' {p} {k}: {t-t0:.1f} ms from {t0/1e3:.3f}s')
        for q in sorted(run):
            s=collections.Counter(); i=max(0,bisect.bisect_right(run[q],(t0,'~'))-1)
            for j in range(i,len(run[q])):
                if run[q][j][0]>=t: break
                e=run[q][j+1][0] if j+1<len(run[q]) else t
                s[run[q][j][1]]+=min(e,t)-max(run[q][j][0],t0)
            print(f'   cpu{q}:',', '.join(f'{n} {v:.1f}' for n,v in s.most_common(5)))
