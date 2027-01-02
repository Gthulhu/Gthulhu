#!/bin/bash
# kvtrace.sh TAG REPS DUR ARMS : diagnostic runs of the RocksDB kit with a sched trace. Not measurements.
tag=$1 reps=$2 dur=$3 arms=$4; T=/sys/kernel/tracing; mount -t tracefs t $T 2>/dev/null
cp -r /mnt/lab/kits-new /tmp/kits; cd /tmp/kits; mkdir -p /mnt/out/$tag
for r in $(seq $reps); do for arm in ${arms//,/ }; do
 echo 0 >$T/tracing_on; echo > $T/trace; echo 90000 > $T/buffer_size_kb; echo mono > $T/trace_clock
 for e in sched_switch sched_waking; do echo 1 > $T/events/sched/$e/enable; done; echo 1 > $T/tracing_on
 python3 rocksdb/run.py --gthulhu /mnt/lab/bin/${BIN:-main-cwf} --reps 1 --warmup 10 --duration $dur --seed $r --interval-us 10000 --gets 4 --writes-per-s 1500 --arms $arm --out /tmp/o-$r-$arm > /tmp/log 2>&1
 echo 0 > $T/tracing_on; gzip -1 < $T/trace > /mnt/out/$tag/$arm-$r.trace.gz
 grep "^| $arm\|INVALID" /tmp/log; cp /tmp/o-$r-$arm/rep0-$arm.json /mnt/out/$tag/$arm-$r.json
done; done
