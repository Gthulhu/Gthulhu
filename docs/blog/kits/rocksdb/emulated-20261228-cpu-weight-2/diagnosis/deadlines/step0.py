#!/usr/bin/env python3
"""step0.py TRACE.gz...: every wait >=10 ms of a kv thread for a CPU: who ran, how were they extended, and why."""
import collections, gzip, re, sys
L=re.compile(r'^\s*(.+)-(\d+)\s+\[(\d+)\]\s+(\S+)\s+([\d.]+): (\w+): (.*)')
SW=re.compile(r'prev_comm=(.*) prev_pid=(\d+) prev_prio=\d+ prev_state=(\S+) ==> next_comm=(.*) next_pid=(\d+)')
WK=re.compile(r'comm=(.*) pid=(\d+) ')
KV=('kv-read','kv-write')
tot=n_a=n_b=n_c=0
for path in sys.argv[1:]:
    print('==',path.split('/')[-1])
    name={}; cur={}; dl={}; pend={}; lagw={}; rq={}; q={}   # q: waiting kv pid -> (t0, why)
    runs=collections.defaultdict(list) # cpu -> [(pid,t0,t1)]
    ext=collections.defaultdict(list)  # pid -> [(t, own abs, head abs, turn, lag)]
    waits=[]; dlh=collections.defaultdict(list)
    for line in gzip.open(path,'rt',errors='replace'):
        m=L.match(line)
        if not m: continue
        t=float(m[5])*1e3; ev=m[6]; r=m[7]
        if ev=='sched_switch':
            a=SW.search(r)
            if not a: continue
            c=m[3]; name[a[2]]=a[1]; name[a[5]]=a[4]
            if c in cur: runs[c].append((cur[c][0],cur[c][1],t))
            cur[c]=(a[5],t)
            if a[1] in KV and a[3][0]=='R': q[a[2]]=(t,'slice')
            if a[4] in KV and a[5] in q:
                t0,w=q.pop(a[5])
                if t-t0>=10: waits.append((a[5],t0,t,w))
        elif ev=='sched_waking':
            a=WK.search(r)
            if a and a[1] in KV and a[2] not in [x[0] for x in cur.values()]: q.setdefault(a[2],(t,'wake'))
        elif ev=='bpf_trace_printk':
            f=r.split(); 
            if len(f)<4: continue
            k,p,x,y=f[0],f[1],int(f[2]),int(f[3])
            if k=='QC': pend[p]=(x,y)
            elif k=='QD': pend[p]=pend.get(p,(0,0))[:2]+(x,)
            elif k=='QE' and len(pend.get(p,()))==3:
                was,cr,d=pend.pop(p); dl[p]=d+y; dlh[p].append((t,d+y))
                if x>0: rq[p]=max(rq.get(p,0),cr)
                if x==0: lagw[p]=(max(min(was,cr),0), was>cr)
            elif k=='XD': pend['x'+p]=(x,y)
            elif k=='XE' and 'x'+p in pend:
                o,h=pend.pop('x'+p); ext[p].append((t,o+y,h+y,x,lagw.get(p,(0,None)),y))
    for p,t0,t1,w in waits:
        # its deadline when queued: the last set up to just after t0
        d=[v for (u,v) in dlh[p] if u<=t0+1.0]
        kd=d[-1] if d else None
        who={}
        for c in runs:
            for (rp,a,b) in runs[c]+([(cur[c][0],cur[c][1],t1)] if c in cur else []):
                o=min(b,t1)-max(a,t0)
                if o>0 and name.get(rp,'').startswith('swapper')==False and rp!='0': who[(rp)]=who.get(rp,0)+o
        tot+=1; print(f'{t0/1e3:.6f} {name[p]} {p} {w} wait {t1-t0:.1f} ms, deadline {kd}')
        A=B=C=True; seen=False
        for rp,ms in sorted(who.items(),key=lambda x:-x[1])[:8]:
            xs=[e for e in ext[rp] if t0<=e[0]<=t1]
            if xs:
                seen=True
                early=sum(e[1]<kd for e in xs) if kd else 0
                cf=sum(e[1]+e[4][0]<kd for e in xs) if kd else 0
                cl=sum(max(e[1],e[5]-rq.get(rp,1067e6))<kd for e in xs) if kd else 0
                late_head=sum(e[1]>=e[2] for e in xs)
                if ms>=5:
                    A&=early==len(xs); B&=cf==0; C&=cl==0
                g=[(e[1]-kd)/1e6 for e in xs]
                print(f'   {name.get(rp,"?"):16} ran {ms:5.1f}  ext {len(xs):3} earlier-than-kv {early:3} with-lag-0 {cf:3} if-requeued {cl:3} short-turn {late_head:3} lag at wake {xs[0][4][0]/1e6:8.1f} clamped {xs[0][4][1]}  own-kv {min(g):.1f}..{max(g):.1f} ms')
            elif ms>=1: print(f'   {name.get(rp,"?"):16} ran {ms:5.1f}  ext   0')
        A&=seen; B&=A; C&=A; n_c+=C; n_a+=A; n_b+=B; print('   => a',A,'b',B,'c',C)
print('waits',tot,'a',n_a,'a and b',n_b,'a and c (requeue clamp)',n_c)
