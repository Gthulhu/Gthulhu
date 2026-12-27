# how late does the wakeup itself arrive after the due time?  (timer lateness), vs scheduler delay
import sys,bisect,importlib.util
sp=importlib.util.spec_from_file_location('an',sys.argv[1]); an=importlib.util.module_from_spec(sp); sys.argv=[sys.argv[0]]+sys.argv[2:]; B=sys.argv[1:]; sys.argv=sys.argv[:1]; sp.loader.exec_module(an)
for b in B:
    req,cpus,wk=an.load(b); L=[];D=[]; pe={}
    for r in sorted(req):
        w=wk[r[4]]; i=bisect.bisect_left(w,(r[0]-2000,)); 
        if pe.get(r[4],0)<r[0] and i<len(w) and w[i][0]<=r[1]: L.append(w[i][0]-r[0]); D.append(r[1]-w[i][0])
        pe[r[4]]=r[2]
    print(b.split('/')[-1],len(L),'timer lateness p50/p90/p99 %.2f/%.2f/%.2f ms'%tuple(an.pct(L,p) for p in(.5,.9,.99)),'| wakeup->run %.2f/%.2f/%.2f ms'%tuple(an.pct(D,p) for p in(.5,.9,.99)))
