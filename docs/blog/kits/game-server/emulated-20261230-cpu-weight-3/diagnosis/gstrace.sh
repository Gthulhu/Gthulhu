# gstrace.sh TAG REPS DUR : extra diagnosis (not pre-registered): game-server traced, 3 arms per seed
tag=$1 reps=$2 dur=$3; T=/sys/kernel/tracing; mount -t tracefs t $T 2>/dev/null
cp -r /mnt/lab/kits-3 /tmp/kits; cd /tmp/kits; mkdir -p /mnt/out/$tag; B=/mnt/lab/bin
echo 90000 > $T/buffer_size_kb; echo mono > $T/trace_clock; for e in sched_switch sched_waking; do echo 1 > $T/events/sched/$e/enable; done
one(){ echo 0 >$T/tracing_on; echo > $T/trace; echo 1 > $T/tracing_on
 python3 game-server/run.py --gthulhu $3 --reps 1 --warmup 10 --duration $dur --seed $1 --hz 64 --tick-us 4000 --matches 2 --arms $4 --out /tmp/o-$1-$2 > /tmp/log 2>&1
 echo 0 > $T/tracing_on; gzip -1 < $T/trace > /mnt/out/$tag/$2-$1.trace.gz; echo "$1 $2 $(grep "^| $4\|INVALID" /tmp/log)"; cp /tmp/o-$1-$2/rep0-$4.json /mnt/out/$tag/$2-$1.json; }
for r in $(seq $reps); do
 if [ $((r%2)) = 1 ]; then one $r new $B/main-r3new gthulhu-kernel; one $r before $B/main-cw2 gthulhu-kernel; else one $r before $B/main-cw2 gthulhu-kernel; one $r new $B/main-r3new gthulhu-kernel; fi
 one $r eevdf $B/main-r3new eevdf-weighted; done
dmesg | grep -E "sched_ext|BUG|stall" > /mnt/out/$tag/dmesg.txt
