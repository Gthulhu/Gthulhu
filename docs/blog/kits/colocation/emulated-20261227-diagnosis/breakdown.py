import sys,re,gzip,csv,bisect,collections
# per-request breakdown from probe csv + sched trace (clock: CLOCK_MONOTONIC)
def load(base):
    req=[tuple(map(int,l.split(','))) for l in open(base+'.csv')]
    sw=collections.defaultdict(list); wk=collections.defaultdict(list); cpus=collections.defaultdict(list)
    pat=re.compile(r'\[(\d+)\] \S+ +([\d.]+): (\w+): (.*)')
    try:
        for l in gzip.open(base+'.trace.gz','rt',errors='replace'):
            m=pat.search(l)
            if not m: continue
            c=int(m[1]); t=round(float(m[2])*1e9); 
            if m[3]=='sched_switch':
                a=re.search(r'prev_comm=(.*) prev_pid=(\d+) prev_prio=\d+ prev_state=(\S+) ==> next_comm=(.*) next_pid=(\d+)',m[4])
                if a: 
                    cpus[c].append((t,int(a[2]),a[1],a[3],int(a[5]),a[4]))
            elif m[3]=='sched_waking':
                a=re.search(r'pid=(\d+)',m[4]); wk[int(a[1])].append((t,c))
    except (EOFError,OSError): pass
    return req,cpus,wk
def pct(v,p): v=sorted(v); return v[min(len(v)-1,int(len(v)*p))]/1e6 if v else 0
def main(base):
    req,cpus,wk=load(base)
    print('=====',base.split('/')[-1],'requests',len(req),'switches',sum(map(len,cpus.values())))
    on=[r[3] for r in req]; wake=[r[1]-r[0] for r in req]; off=[(r[2]-r[1])-r[3] for r in req]; resp=[r[2]-r[0] for r in req]
    for n,v in(('resp',resp),('wake(due->run)',wake),('preempted mid-request',off),('on-CPU',on)):
        print(f'  {n:22s} p50 {pct(v,.5):6.2f} p90 {pct(v,.9):6.2f} p99 {pct(v,.99):6.2f} p99.9 {pct(v,.999):7.2f} max {pct(v,1):7.2f} ms')
    slow=sorted(req,key=lambda r:r[0]-r[2])[:max(1,len(req)//100)]
    print('  slowest 1%%: mean wake %.2f  off %.2f  on %.2f ms;  off>1ms in %d%% of all requests'%(sum(r[1]-r[0] for r in slow)/len(slow)/1e6,sum(r[2]-r[1]-r[3] for r in slow)/len(slow)/1e6,sum(r[3] for r in slow)/len(slow)/1e6,100*sum(o>1e6 for o in off)/len(off)))
    if not cpus: return
    lat={r[4] for r in req}
    # segments per cpu: who ran during off/wake windows, on the cpu where the thread last/next ran
    segs={c:[(e[0],n[0],e[4],e[5]) for e,n in zip(v,v[1:])] for c,v in cpus.items()}
    st={c:[s[0] for s in v] for c,v in segs.items()}
    outs=collections.defaultdict(list) # tid -> switch-outs (t,state,next comm,cpu)
    ins=collections.defaultdict(list)
    for c,v in cpus.items():
        for t,pp,pc,ps,np,nc in v:
            if pp in lat: outs[pp].append((t,ps,nc if np not in lat else 'latprobe',c))
            if np in lat: ins[np].append((t,c))
    for d in(outs,ins):
        for k in d: d[k].sort()
    pre=collections.Counter(); pret=collections.Counter(); gap=[]; ran=[]
    for r in req:
        o=outs[r[4]]; i=bisect.bisect_left(o,(r[1],))
        while i<len(o) and o[i][0]<r[2]:
            if o[i][1].startswith('R'):
                j=bisect.bisect_right(ins[r[4]],(o[i][0]+1,)); 
                if j<len(ins[r[4]]):
                    g=ins[r[4]][j][0]-o[i][0]; same=ins[r[4]][j][1]==o[i][3]
                    pre[o[i][2],same]+=1; pret[o[i][2],same]+=g
                    # run length before preemption
                    q=bisect.bisect_left(ins[r[4]],(o[i][0],))-1; ran.append(o[i][0]-ins[r[4]][q][0]); gap.append(g)
            i+=1
    print('  involuntary switches inside requests:',len(gap),'gap p50 %.2f p99 %.2f max %.2f ms'%(pct(gap,.5),pct(gap,.99),pct(gap,1)),' run before p50 %.2f'%pct(ran,.5))
    for k,n in pre.most_common(7): print('     next=%-18s same_cpu_return=%s n=%d mean gap %.2f ms'%(k[0],k[1],n,pret[k]/n/1e6))
    # wake latency: waking event -> running; what occupied the cpu it ran on
    wl=[];who=collections.Counter();tm=[]
    for tid in lat:
        I=ins[tid]
        for t,c in wk[tid]:
            j=bisect.bisect_left(I,(t,))
            if j<len(I):
                w=I[j][0]-t; wl.append(w)
                if w>1.5e6:
                    c2=I[j][1]; v=segs[c2]; a=max(0,bisect.bisect_right(st[c2],t)-1); tot=collections.Counter()
                    while a<len(v) and v[a][0]<I[j][0]: tot[v[a][3]]+=min(v[a][1],I[j][0])-max(v[a][0],t); a+=1
                    if tot: who[tot.most_common(1)[0][0]]+=1
    print('  waking->running p50 %.2f p90 %.2f p99 %.2f max %.2f ms'%tuple(pct(wl,p) for p in(.5,.9,.99,1)),' >1.5ms occupied mostly by',who.most_common(6))
for b in sys.argv[1:]: main(b)
