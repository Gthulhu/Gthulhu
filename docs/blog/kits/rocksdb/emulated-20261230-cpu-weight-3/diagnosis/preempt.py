"""preempt.py TRACE...: who takes a CPU from batch in mid-slice, by class, previous and current burst; and waits of critical threads."""
import collections,gzip,re,sys
SW=re.compile(r'\[(\d+)\].* ([\d.]+): sched_switch: prev_comm=(.*) prev_pid=(\d+) prev_prio=\d+ prev_state=(\S+) ==> next_comm=(.*) next_pid=(\d+)')
WK=re.compile(r' ([\d.]+): sched_waking: comm=(.*) pid=(\d+) ')
def cl(n): return 'batch' if n=='batchburn' else 'helper' if n=='helper' or n.startswith('rocksdb:') else 'crit' if n in('game-tick','kv-read','kv-write','frame-enc','latprobe') else 'other'
for f in sys.argv[1:]:
    burst=collections.Counter();prev={};on={};q={};P=collections.Counter();W=collections.defaultdict(list);cpu=collections.Counter();lost=collections.Counter();N=0;t0=None;runlen=collections.defaultdict(list)
    for l in gzip.open(f,'rt',errors='replace'):
        m=SW.search(l)
        if not m:
            m=WK.search(l)
            if m and m[3] not in on: q.setdefault(m[3],float(m[1])*1e3)
            continue
        c,t,pc,p,s,nc,n=m[1],float(m[2])*1e3,m[3],m[4],m[5],m[6],m[7]; N+=1; t0=t0 or t
        if p in on:
            d=t-on.pop(p); burst[p]+=d; cpu[cl(pc)]+=d
            if pc=='batchburn' and s[0]=='R' and cl(nc)!='batch':
                k='prev>=15' if prev.get(n,0)>=15 else 'prev<15'; k2='first' if burst[n]==0 else 'cont.'
                P[(cl(nc),k,k2,'run<2.9ms' if d<2.9 else 'run>=2.9')]+=1
        if s[0]!='R': prev[p]=burst[p]; burst[p]=0
        else: q[p]=t
        if n in q: W[cl(nc)].append(t-q.pop(n))
        on[n]=t
    T=t-t0; print('==',f.split('/')[-2],f.split('/')[-1],'switches/s %.0f'%(N/T*1e3),{k:round(v/T*100/3,1) for k,v in cpu.items() if k!='other'})
    for k,v in sorted(P.items(),key=lambda x:-x[1]):
        if k[0]!='other' and v/T*1e3>=.5: print('   takes CPU from batch /s: %6.1f'%(v/T*1e3),*k)
    for k in('crit','helper'):
        w=sorted(W[k]); print('   wait',k,'n',len(w),*('p%s %.2f'%(x,w[int(len(w)*x/100)]) for x in(50,90,99,99.9)),'max %.1f'%w[-1],'>=10ms:',sum(x>=10 for x in w))
