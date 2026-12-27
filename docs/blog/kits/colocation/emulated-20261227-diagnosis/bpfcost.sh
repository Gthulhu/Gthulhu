sysctl -q kernel.bpf_stats_enabled=1
/mnt/lab/lab.sh $1 /mnt/lab/bin/main-fix $2 1 50 ${3:---batch-procs 6} > /tmp/o 2>&1 &
sleep 5; for i in $(seq 60); do [ "$(cat /sys/kernel/sched_ext/state)" = enabled ] && break; sleep 1; done; sleep 9
snap() { /mnt/lab/bin/bpftool -j prog show > /tmp/$1 2>/tmp/$1.err; date +%s.%N > /tmp/$1.t; }
snap a; sleep 12; snap b; wait; grep -E 'ok|INV' /tmp/o
python3 - <<'P'
import json; import json
a,b=({p['id']:p for p in json.load(open('/tmp/'+x))} for x in 'ab'); dt=float(open('/tmp/b.t').read())-float(open('/tmp/a.t').read()); T=0
for i,p in sorted(b.items(), key=lambda x:-x[1].get('run_time_ns',0)):
    if i in a and p.get('run_cnt',0)>a[i].get('run_cnt',0):
        n=p['run_cnt']-a[i]['run_cnt']; t=p['run_time_ns']-a[i]['run_time_ns']; T+=t; print(f"  {p.get('name')}: {n/dt:.0f}/s, {t/n/1000:.1f} us each, {t/dt/1e7/3:.1f}% of the machine")
print(f'  all BPF programs: {T/dt/1e7/3:.1f}% of the machine (3 CPUs)')
P
