#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Runs one arm of one case on one Kubernetes node and saves the raw output.
#
#   k8s-run.sh CASE ARM NODE       e.g.  k8s-run.sh colocation eevdf-weighted worker-1
#
# ARM is only a label: the script records which scheduler the node reports, and
# does not install or remove Gthulhu. Set IPU to the value the first run prints,
# so that every arm executes the same amount of work.
set -euo pipefail
[ $# -eq 3 ] || { sed -n '3,12p' "$0"; exit 2; }
case_=$1 arm=$2 node=$3
here=$(cd "$(dirname "$0")" && pwd)
: "${IMAGE:=gthulhu-bench-workloads:local}" "${WARMUP:=20}" "${DURATION:=60}" "${IPU:=}"
ns=gthulhu-bench
out="$here/../$case_/results/k8s-$(date +%Y%m%d-%H%M%S)-$arm"
k() { kubectl -n "$ns" "$@"; }

on_node() { # run a command in a short-lived Pod on the node; /sys there is the node's
  local pod="probe-$RANDOM"
  k run "$pod" --image="$IMAGE" --restart=Never --quiet \
    --overrides="{\"spec\":{\"nodeName\":\"$node\"}}" --command -- sh -c "$1" >/dev/null
  k wait --for=jsonpath='{.status.phase}'=Succeeded "pod/$pod" --timeout=90s >/dev/null
  k logs "$pod"
  k delete pod "$pod" --wait=false >/dev/null
}
scx() { on_node 'cd /sys/kernel/sched_ext 2>/dev/null || { echo absent; exit 0; }; echo "$(cat state) $(cat root/ops 2>/dev/null) enable_seq=$(cat enable_seq)"'; }

kubectl get ns "$ns" >/dev/null 2>&1 || kubectl create ns "$ns"
k delete job --all --wait >/dev/null
trap 'k delete job --all --wait=false >/dev/null' EXIT
[ -n "$IPU" ] || IPU=$(on_node calib)
echo "IPU=$IPU  (export this for the remaining arms)"
before=$(scx)
start=$(( $(on_node 'calib now') + 20000000000 )) # leaves 20s to schedule the Pods
mkdir -p "$out"
sed -e "s|__NODE__|$node|; s|__IMAGE__|$IMAGE|; s|__IPU__|$IPU|; s|__START_NS__|$start|" \
    -e "s|__WARMUP__|$WARMUP|; s|__DURATION__|$DURATION|" "$here/../$case_/k8s/workload.yaml" > "$out/workload.yaml"
[ -z "${SOLO:-}" ] || sed -i '/^---$/,$!d' "$out/workload.yaml" # drop the batch Job
k apply -f "$out/workload.yaml"
k wait --for=condition=complete job --all --timeout=$((WARMUP + DURATION + 120))s
after=$(scx)
echo "arm=$arm node=$node ipu=$IPU scheduler_before='$before' scheduler_after='$after'" | tee "$out/run.txt"
for pod in $(k get pods -l app=gthulhu-bench -o name); do
  k logs "$pod" --all-containers --prefix | tee -a "$out/run.txt"
done
if [ "$before" != "$after" ]; then
  echo "INVALID: the scheduler changed during the run. The DaemonSet re-attaches after an ejection." | tee -a "$out/run.txt"
  exit 1
fi
echo "saved to $out"
