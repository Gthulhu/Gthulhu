#!/bin/bash
# SPDX-License-Identifier: Apache-2.0
# Functional check of Gthulhu inside a virtme-ng guest: attach, run tasks,
# detach, then force two ejections. See measurement-runbook.md, section 8.
#
#   vng-check.sh /path/to/Gthulhu/main
#
# It proves behaviour only. Never quote a timing from an emulated guest.
grep -q virtme /proc/cmdline || { echo "refusing to run outside a virtme-ng guest: this ejects the scheduler" >&2; exit 2; }
main=${1:?usage: vng-check.sh /path/to/main}
scx=/sys/kernel/sched_ext work=$(mktemp -d) fails=0

up() { cut -d' ' -f1 /proc/uptime; }
check() { # check DESCRIPTION WANTED ACTUAL
  if [ "$2" = "$3" ]; then echo "[$(up)] PASS $1: $3"; else echo "[$(up)] FAIL $1: wanted '$2', got '$3'"; fails=$((fails + 1)); fi
}
wait_state() { for _ in $(seq 120); do [ "$(cat $scx/state)" = "$1" ] && return; sleep 0.5; done; }
attach() { # attach KERNEL_MODE
  cat > "$work/config.yaml" <<EOF
monitor: {enabled: false}
scheduler: {mode: gthulhu, slice_ns_default: 20000000, slice_ns_min: 1000000, kernel_mode: $1, max_time_watchdog: true}
api: {enabled: false}
EOF
  "$main" scheduler -config "$work/config.yaml" > "$work/log" 2>&1 &
  pid=$!
  wait_state enabled
  check "state after attach (kernel_mode=$1)" enabled "$(cat $scx/state)"
  check "scheduler name" goland "$(cat $scx/root/ops 2>/dev/null)"
}
tasks() { # tasks EXT_ENABLED: 8 busy loops that must finish, plus a sleep
  local pids=() ok=0 p
  for _ in 1 2 3 4 5 6 7 8; do bash -c 'for ((i = 0; i < 60000; i++)); do :; done' & pids+=($!); done
  sleep 0.5
  check "busy loop is a sched_ext task (ext.enabled)" "$1" "$(awk '/^ext.enabled/ {print $3}' "/proc/${pids[0]}/sched")"
  for p in "${pids[@]}"; do wait "$p" && ok=$((ok + 1)); done
  check "busy loops finished" 8 "$ok"
}
gone() { # gone DESCRIPTION
  wait_state disabled
  check "state after $1" disabled "$(cat $scx/state)"
  wait "$pid"; check "Gthulhu exit code" 0 $?
  grep -oE 'uei kind=.*' "$work/log" | tail -1
}

echo "kernel $(uname -r), $(nproc) CPUs, up $(up)s"
check "initial state" disabled "$(cat $scx/state)"
echo "--- kernel mode: attach, run, detach"; attach true; tasks 1; kill -TERM $pid; gone SIGTERM; tasks 0
echo "--- user mode: attach, run, detach"; attach false; tasks 1; kill -TERM $pid; gone SIGTERM; tasks 0
echo "--- forced ejection: SysRq-S"; attach true; echo S > /proc/sysrq-trigger; gone SysRq-S; tasks 0
echo "--- forced ejection: stall the user-mode scheduler for more than 5 s"; attach false
kill -STOP $pid; wait_state disabled; check "state while Gthulhu is stopped" disabled "$(cat $scx/state)"
tasks 0; kill -CONT $pid; gone "stall"
echo "--- kernel log"; dmesg | grep 'sched_ext:'
echo "RESULT: $fails failed check(s)"
[ "$fails" -eq 0 ]
