"""tickwait.py TRACE.gz...: waits of game-tick threads for a CPU, split by the thread's burst.
long  = its previous burst took >=15 ms or its current one has reached 40 ms (gate A keeps it from preempting);
cur15 = its current burst has reached 15 ms (the equal-weight rule may favour others); short = neither.
Also: CPU per tick thread (fixed work, so a measure of the guest's speed), and what took the CPU when a tick thread lost it."""
import collections,gzip,json,re,sys
SW=re.compile(r'\[(\d+)\].* ([\d.]+): sched_switch: prev_comm=(.*) prev_pid=(\d+) prev_prio=\d+ prev_state=(\S+) ==> next_comm=(.*) next_pid=(\d+)')
WK=re.compile(r' ([\d.]+): sched_waking: comm=(.*) pid=(\d+) ')
for f in sys.argv[1:]:
    on={};burst=collections.Counter();prev=collections.Counter();q={};W=collections.defaultdict(list);cpu=0;t0=None;lost=collections.Counter();ep=0;tot=0
    for l in gzip.open(f,'rt',errors='replace'):
        m=SW.search(l)
        if not m:
            m=WK.search(l)
            if m and m[2]=='game-tick' and m[3] not in on: q.setdefault(m[3],(float(m[1])*1e3,'woke'))
            continue
        t,pc,p,s,nc,n=float(m[2])*1e3,m[3],m[4],m[5],m[6],m[7]; t0=t0 or t
        if pc=='game-tick' and p in on:
            d=t-on.pop(p); burst[p]+=d; cpu+=d
            if s[0]=='R': q[p]=(t,'lost to '+re.sub(r'[\d/:].*','',nc))
            else:
                tot+=1; ep+=burst[p]>=15; prev[p]=burst[p]; burst[p]=0
        if nc=='game-tick':
            on[n]=t
            if n in q:
                u,w=q.pop(n); k='long' if prev[n]>=15 or burst[n]>=40 else 'cur15' if burst[n]>=15 else 'short'
                W[k].append(t-u); 
                if w!='woke': lost[k,w]+=1
    j=json.load(open(f.replace('.trace.gz','.json'))); J=json.dumps(j); p99=re.search(r'"tick": \{[^}]*"p99_us": ([\d.]+)',J)
    print('==',f.split('/')[-1][:-9],'tick p99 %s ms, tick CPU %.1f%% of one CPU, bursts >=15 ms: %d of %d'%('%.0f'%(float(p99[1])/1e3) if p99 else '?',cpu/(t-t0)*100,ep,tot))
    for k in('short','cur15','long'):
        w=W[k]
        if w: print(f'   {k:6} n={len(w):5} mean={sum(w)/len(w):5.2f} total={sum(w)/1e3:5.1f}s >=5ms: {sum(x>=5 for x in w):4} ({100*sum(x>=5 for x in w)/len(w):.1f}%)',dict((a[1],b) for a,b in lost.most_common(12) if a[0]==k))
