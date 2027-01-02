"""preempted.py TRACE.gz... : where a kv-read thread was preempted for >= 10 ms, what ran on each CPU meanwhile?"""
import gzip,re,sys,bisect,collections
L=re.compile(r'^\s*(.+)-(\d+)\s+\[(\d+)\]\s+(\S+)\s+([\d.]+): (\w+): (.*)')
SW=re.compile(r'prev_comm=(.*) prev_pid=(\d+) prev_prio=\d+ prev_state=(\S+) ==> next_comm=(.*) next_pid=(\d+)')
for path in sys.argv[1:]:
    print('==',path.split('/')[-1]); run=collections.defaultdict(list); off={}; ev=[]; last=collections.defaultdict(list)
    for l in gzip.open(path,'rt',errors='replace'):
        m=L.match(l)
        if not m or m[6]!='sched_switch': continue
        a=SW.search(m[7]); t=float(m[5])*1e3; c=int(m[3])
        if not a: continue
        run[c].append((t,a[4],a[5]))
        if a[1]=='kv-read':
            off[a[2]]=(t,a[3],c)
        if a[4]=='kv-read':
            if a[5] in off:
                t0,s,c0=off.pop(a[5])
                if s[0]=='R' and t-t0>=8: ev.append((t0,t,a[5],c0,c,last[a[5]][-1] if last[a[5]] else t0))
            last[a[5]].append(t)
    for t0,t,p,c0,c,on in ev:
        print(f' {p} off cpu{c0} {t0-on:.1f} ms after getting on, at {t0/1e3:.3f}s, back after {t-t0:.1f} ms on cpu{c}')
        for q in sorted(run):
            i=max(0,bisect.bisect_right(run[q],(t0,'~'))-1); s=[]
            for k in range(i,len(run[q])):
                if run[q][k][0]>=t: break
                e=run[q][k+1][0] if k+1<len(run[q]) else t
                s.append(f'{run[q][k][1]}:{run[q][k][2]} {min(e,t)-max(run[q][k][0],t0):.1f}')
            print(f'   cpu{q}:',', '.join(s[:9]))
