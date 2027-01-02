#!/usr/bin/env python3
"""what_if.py TRACE.gz: for every wait >=10 ms of a kv thread for a CPU, when each candidate rule would first have
found a CPU to give it. Counterfactuals from logged deadlines, one decision each; not a simulation."""
import collections, gzip, json, re, sys
L=re.compile(r'^\s*(.+)-(\d+)\s+\[(\d+)\]\s+(\S+)\s+([\d.]+): (\w+): (.*)')
SW=re.compile(r'prev_comm=(.*) prev_pid=(\d+) prev_prio=\d+ prev_state=(\S+) ==> next_comm=(.*) next_pid=(\d+)')
WK=re.compile(r'comm=(.*) pid=(\d+) ')
KV=('kv-read','kv-write')
name={};cur={};burst=collections.Counter();q={};pend={};waits=[];runs=[];ext=collections.defaultdict(list);dl=collections.defaultdict(list);rq=[];vt=[]
for line in gzip.open(sys.argv[1],'rt',errors='replace'):
    m=L.match(line)
    if not m: continue
    t=float(m[5])*1e3
    if 'T0' not in globals(): T0=t
    ev=m[6]; r=m[7]
    if ev=='sched_switch':
        a=SW.search(r)
        if not a: continue
        c=m[3]; p,n=a[2],a[5]; name[p]=a[1]; name[n]=a[4]
        if c in cur and cur[c][0]==p:
            t0=cur[c][1]; runs.append((p,t0,t,burst[p])); burst[p]+=t-t0
        if a[3][0]!='R': burst[p]=0
        cur[c]=(n,t)
        if a[1] in KV and a[3][0]=='R': q[p]=(t,'slice',burst[p])
        if a[4] in KV and n in q:
            t0,w,b=q.pop(n)
            if t-t0>=10: waits.append((n,t0,t,w,b))
    elif ev=='sched_waking':
        a=WK.search(r)
        if a and a[1] in KV and a[2] not in [x[0] for x in cur.values()]: q.setdefault(a[2],(t,'wake',0))
    elif ev=='bpf_trace_printk':
        f=r.split()
        if len(f)<4: continue
        k,p,x,y=f[0],f[1],int(f[2]),int(f[3])
        if k in('QC','QD','XD'): pend[k+p]=(x,y)
        elif k=='QE':
            c,d=pend.pop('QC'+p,None),pend.pop('QD'+p,None)
            if d: dl[p].append((t,d[0]+y)); vt.append((t,y))
            if c and x>=20e6 and name.get(p,'').startswith('rocksdb:'): rq.append(c[1])
        elif k=='XE' and 'XD'+p in pend:
            o,h=pend.pop('XD'+p); ext[p].append((t,o+y,x/1e6,y,o))
cr=max(rq) if rq else 1067e6
for p,t0,t1,w,b in waits:
    kd=[v for u,v in dl[p] if u<=t0+1][-1]
    occ=[(rp,a,e,bb) for rp,a,e,bb in runs if rp!='0' and e>t0 and a<t1 and rp!=p]
    bg=any(name[o[0]].startswith('rocksdb:') and o[1]<=t0+.5 and o[2]>=t1-.5 for o in occ)
    batch=sum(min(e,t1)-max(a,t0) for rp,a,e,bb in occ if name[rp]=='batchburn')
    # approved rule: W's burst < 5 ms, V has 5 ms more burst and has held the CPU for 5 ms
    best=None
    if b<5:
        for rp,a,e,bb in occ:
            if name[rp]=='batchburn': continue
            at=max(t0,a+5,a+max(0,5+b-bb))
            if at<min(e,t1): best=min(best,at-t0) if best is not None else at-t0
    rel=None
    for rp,a,e,bb in occ:
        if name[rp]=='batchburn' or min(b,40)>35: continue
        at=max(t0,a+5,a+max(0,5+b-bb))
        if at<min(e,t1): rel=min(rel,at-t0) if rel is not None else at-t0
    lit=clamp=None
    for rp in {o[0] for o in occ}:
        for t,own,turn,v,o in ext[rp]:
            if t0<=t<=t1:
                if own>=kd: lit=min(lit,t-t0) if lit is not None else t-t0
                if max(own,v-cr)>=kd: clamp=min(clamp,t-t0) if clamp is not None else t-t0
    v0=[y for u,y in vt if u<=t0][-1]
    print(json.dumps(dict(run=sys.argv[1].split('-')[-1].split('.')[0],who=name[p],kind=w,wait=round(t1-t0,1),burst=round(b,2),bg=bg,batch=round(batch,1),approved=best,rel=rel,t=round(t0-T0),literal=lit,clamped=clamp)))
if vt: print(json.dumps(dict(speed=(vt[-1][1]-vt[0][1])/1e6/(vt[-1][0]-vt[0][0]),credit=cr/1e6)))
