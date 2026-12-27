#!/bin/bash
# lab.sh TAG BIN ARMS REPS DUR [extra run.py args]
tag=$1 bin=$2 arms=$3 reps=$4 dur=$5; shift 5
T=/sys/kernel/tracing; mount -t tracefs t $T 2>/dev/null
cp -r /mnt/kits /tmp/kits; cp /mnt/lab/bin/latprobe /tmp/kits/common/bin/latprobe; touch /tmp/kits/common/bin/*; cd /tmp/kits
mkdir -p /mnt/out/$tag
i=0
for r in $(seq $reps); do for arm in ${arms//,/ }; do
 rm -f /tmp/lat.csv
 if [ -n "$TRACE" ]; then echo 0 >$T/tracing_on; echo > $T/trace; echo 44000 > $T/buffer_size_kb; echo mono > $T/trace_clock
  for e in sched_switch sched_waking sched_migrate_task; do echo 1 > $T/events/sched/$e/enable; done; echo 1 > $T/tracing_on; fi
 python3 colocation/run.py --gthulhu $bin --reps 1 --warmup 5 --duration $dur --seed 1 --interval-us 10000 --service-us 2000 --arms $arm --out /tmp/o-$tag-$r-$arm "$@" >/tmp/log 2>&1
 grep -E 'ok|INVALID' /tmp/log | sed "s/^/$tag r$r /"
 grep "^| $arm" /tmp/log; grep "^| $arm" /tmp/log | sed "s/^/$r /" >> /mnt/out/$tag/table.txt
 if [ -n "$TRACE" ]; then echo 0 > $T/tracing_on; gzip -1 < $T/trace > /mnt/out/$tag/$arm-$r.trace.gz; fi
 cp /tmp/lat.csv /mnt/out/$tag/$arm-$r.csv; cp /tmp/o-$tag-$r-$arm/rep0-$arm.json /mnt/out/$tag/$arm-$r.json; cp /tmp/o-$tag-$r-$arm/*.log /mnt/out/$tag/$arm-$r.log 2>/dev/null
done; done
dmesg | grep sched_ext: | grep -vE 'enabled$|unregistered from user' ; true
