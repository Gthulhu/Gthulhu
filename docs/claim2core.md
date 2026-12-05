# Claim2Core — from Kubernetes ResourceClaims to Linux task scheduling

> **DRA chooses what and where; Gthulhu controls how it actually runs.**

This document is the in-repo companion to the living roadmap issue
[#141](https://github.com/Gthulhu/Gthulhu/issues/141). The issue is where
direction is discussed; this file records the **contract** that code in this
repository must respect, the **status** of each phase, and the
**correctness invariants** that new work is reviewed against. When a phase
lands, update the status table here in the same PR.

## 1. Responsibility boundary

Gthulhu does not reimplement kube-scheduler, DRA or Kueue. It consumes their
decisions and turns them into a verifiable runtime execution contract using
`sched_ext`, eBPF and node-local state.

| Layer | Typical timescale | Core question | Owner |
|---|---:|---|---|
| Kueue / workload admission | seconds → minutes | Can this workload start now? | Kueue |
| kube-scheduler / DRA | milliseconds → seconds | Which Node / device / topology does it get? | Kubernetes |
| Gthulhu / `sched_ext` | microseconds → milliseconds | Which workload threads run when, and on which CPUs? | Gthulhu |

### Inventory is not allocation

| Object | Meaning | Where Gthulhu reads it |
|---|---|---|
| `ResourceSlice` | **Inventory**: which devices a driver publishes and on which nodes they are reachable | `api/manager/k8s_adapter/dra_inventory.go` (node discovery for `NodeSchedulingPolicy.draSelectors`) |
| `DeviceClass` | Demand-side filter (CEL) that claims reference by name — **not** a driver name | resolved to its driver in `dra_inventory.go` |
| `ResourceClaim.status.allocation` | **Allocation**: the device actually given to a workload — the source of truth for execution | `api/manager/k8s_adapter/claim_bindings.go` (read-only `ClaimDeviceBinding` cache) |

Only allocation may drive a workload's execution policy. Inventory may only
answer "which nodes *could* host a matching device".

Gthulhu targets `resource.k8s.io/v1` (GA since Kubernetes v1.34). Inventory
discovery falls back to `v1beta2` / `v1beta1` only when `v1` is not served.

### Target lineage

```text
Workload / PodGroup UID
  → Pod UID
  → ResourceClaim UID + generation
  → allocated driver / pool / device
  → NUMA / PCIe / network topology
  → Pod cgroup
  → TGID / TID / starttime
  → sched_ext DSQ / BPF-map entry
  → observed runtime metrics
  → workload SLO
```

Every hop must be explainable: given a BPF-map entry, we must be able to say
which policy generation, claim generation and task identity produced it.

## 2. Phase status

| Phase | Goal | Tracking | Status | Where |
|---|---|---|---|---|
| 1 | Correct DRA semantics: `resource.k8s.io/v1`, all node scopes, DeviceClass ≠ driver, inline attributes, qualified names | #133 | In review | `k8s_adapter/dra_inventory.go` |
| 2 | Read-only ResourceClaim observer: Claim → Pod → Node/device binding, no scheduling side effects | #144 | Done (#159) | `k8s_adapter/claim_bindings.go`, `domain.ClaimDeviceBinding` |
| 3 | Preview / provenance: dry-run task matching, conflicts, BPF key verification | #134 | Done (#161) | `decisionmaker/service/node_policy_preview.go`, `manager/service/node_policy_preview.go` |
| 4 | Static `DRAExecutionPolicy`: portable intent compiled into a bounded execution plan | #145 | API, validation and plan compiler landed; preview wiring and apply path open | `api/manager/executionpolicy`, `api/deployment/crds/draexecutionpolicy-crd.yaml` |
| 5 | One workload adapter with explicit task-role mapping | #146 | Adapter interface + fixture adapter landed (#147) | `decisionmaker/service/workload_adapter.go`, `decisionmaker/domain/workload_adapter.go` |
| 6 | Bounded closed-loop runtime controller | — | Not started; blocked on 4 | — |

Order matters: no phase may apply runtime policy that an earlier phase cannot
explain. In particular, Phase 6 must not start before static policy (4) and
provenance (3) are trustworthy.

## 3. Correctness invariants

Claim2Core is judged on correctness properties, not only benchmark wins. Each
invariant below must hold for any code that writes runtime state. "Status"
records how far the current code enforces it; reviewers should reject changes
that weaken an enforced invariant or add a new write path without addressing
the open ones that apply to it.

| # | Invariant | Status today |
|---|---|---|
| I1 | **CPU envelope is a hard boundary.** A task is never moved outside the cpuset established by DRA / cgroups / kubelet. Gthulhu optimizes ordering, slice, weight and locality *inside* it. | Partial — `executionpolicy.Compile` only names CPUs from the allocated cpuset and re-checks every plan; enforcement at apply time is open. |
| I2 | **No stale policy after release.** Claim deallocation, Pod deletion or policy deletion leaves no runtime entry that can affect a future task. | Partial — the claim observer drops bindings of deleted / released claims and terminated Pods; removal verification at the BPF level is still open. |
| I3 | **TID reuse is harmless.** A policy for an old `(TID, starttime)` never affects a new task with the same TID. | Partial — `TaskIdentity` / `TaskInfo` carry `starttime`; apply-time checks against it are open. |
| I4 | **No generation rollback.** Observing an older ResourceSlice pool generation or ResourceClaim generation never resurrects an invalid plan. | Partial — inventory discovery and topology resolution use only the newest pool generation; `ExecutionPlan.CheckFresh` rejects a plan whose claim UID / generation / device set changed. |
| I5 | **Policy generation is monotonic** per policy, and a node never applies a generation older than one it has already applied. | Partial — `NodeSchedulingPolicy.Generation` exists and preview picks the newest cached generation; `ExecutionPlan.Supersedes` refuses older policy generations. |
| I6 | **Actual ⊆ desired.** Actual BPF state equals, or is a safe subset of, desired state. Unexplained extra entries are a failure. | Partial — node-policy preview reports intended BPF keys (#161); a reconciling verifier is open. |
| I7 | **Restart reconstructs only valid state.** A Decision Maker restart rebuilds only entries that are still justified by current policy + allocation. | Open. |
| I8 | **Rollback is bounded and observable.** Falling back to the default scheduler behaviour happens within a bounded time and is visible in metrics / events. | Open. |
| I9 | **Fail closed on stale input.** If allocation or task identity cannot be confirmed (observer not synced, claim generation changed, task gone), the plan is not applied and the fallback is used. | Partial — `QueryClaimDeviceBindings` reports whether caches have synced; unresolved topology is left empty, never guessed; `Compile` returns a `Fallback` plan for an unsynced observer, a missing claim, a misplaced allocation or an unknown cpuset. |
| I10 | **Kubernetes is not on the hot path.** No API-server request happens per scheduling decision; runtime decisions use node-local caches and BPF maps. | Enforced by design — observers are informer-backed and `QueryClaimDeviceBindings` never calls Kubernetes. |

## 4. Contract for Phase 4 (`DRAExecutionPolicy`)

Phase 4 (#145) is the first phase that turns allocation into runtime
behaviour, so it carries most of the open invariants. Its design must:

1. **Express intent, not internals.** Users pick an *execution class*
   (`latency-critical`, `throughput-oriented`, `communication-progress`,
   `background`) and topology preferences. Raw DSQ IDs, priorities or slice
   values are not part of the user API.
2. **Compile inside the envelope (I1).** The compiler takes the allocated
   cpuset as input and every CPU it emits must be a member of it. With
   `respectAllocatedCPUSet`, an unknown cpuset means no plan, not "all CPUs".
3. **Use allocation only.** Device / NUMA / PCIe inputs come from
   `ClaimDeviceBinding` (Phase 2), never from ResourceSlice inventory alone.
4. **Be bounded.** Execution classes map to a fixed, admin-owned table of
   runtime parameters; boosts have a TTL (`maxBoostDuration`) with a hard upper
   limit enforced by validation.
5. **Carry provenance.** A compiled plan records the policy generation and
   every claim UID + generation it was built from, so preview (Phase 3) can
   explain it and staleness (I4, I9) can be detected.
6. **Fail closed (I9).** Stale or missing claims, an unsynced observer, or an
   empty cpuset produce a plan whose state says so and whose action is the
   configured fallback.
7. **Be previewable before apply.** With `requirePreview`, nothing reaches the
   BPF map until the plan has been exposed through preview.

The v1alpha1 API, its validation and the compiler live in
`api/manager/executionpolicy`; the CRD is
`api/deployment/crds/draexecutionpolicy-crd.yaml` and a sample is in
`api/deployment/examples/draexecutionpolicy-sample.yaml`. The default
execution-class table is:

| Class | Priority | Time slice | Device-local CPUs | Boost TTL |
|---|---:|---:|---|---|
| `latency-critical` | 10 | 2 ms | yes | `maxBoostDuration` |
| `communication-progress` | 5 | 1 ms | yes | `maxBoostDuration` |
| `throughput-oriented` | 0 | 20 ms | no | — |
| `background` | 0 | 5 ms | no | — |

Priority follows strategy semantics (> 0 boosts, 0 does not). Admins may
supply their own table, bounded to priority ≤ 20 and time slice ≤ 100 ms.

Explicit non-goals for Phase 4: adaptive ML/RL, unconstrained priority
tuning, GPU-kernel scheduling, moving tasks outside the DRA/cgroup CPU
envelope, and closed-loop SLO control.

## 5. Multi-tenant safety

- Execution classes are **admin-owned**; a workload may only reference classes
  it is permitted to use.
- A policy is scoped to its own Pods / cgroups — never host-task regexes.
- Boost duration and CPU budget are bounded.
- Every apply is previewable and auditable; conflicts resolve
  deterministically.

## 6. Hard boundaries

- **Gthulhu is not a GPU scheduler.** `sched_ext` schedules Linux CPU tasks.
  Gthulhu controls host-side threads — GPU feeder / launch threads,
  tokenizers, NCCL / RDMA progress, DPDK pollers, packet workers, data
  loaders, checkpoint workers — not CUDA kernels, SMs, MIG or NIC queues.
- **Resource ownership stays with Kubernetes.** CPU DRA / cgroups / kubelet
  define which CPUs a workload may use.
- **Gthulhu does not take over admission or allocation.** Future cooperative
  reclamation work acts only as the node-side quiescence and verification
  actuator for decisions made elsewhere.

## 7. Evaluating Claim2Core

Do not benchmark only "default scheduler vs Gthulhu"; that cannot separate
placement effects from runtime-scheduling effects. Use a 2×2 factorial design:

| Group | DRA topology-aware allocation | Gthulhu runtime scheduling |
|---|---|---|
| A | off | off |
| B | on | off |
| C | off | on |
| D | on | on |

Report application KPIs (e.g. TTFT / ITL for LLM serving, p99 / p99.9 RTT and
jitter for UPF), runtime KPIs (runnable-to-running latency, migrations,
device-local CPU time, `sched_ext` fallback count) and safety KPIs
(background slowdown, starvation, stale BPF entries, restart recovery,
rollback latency). The safety KPIs map directly to invariants I2–I8.

## 8. Contributing

Implementation issues are claimable — comment on the issue with the scope you
want to own before starting. Prefer small, reviewable PRs. When a PR changes
the status of a phase or invariant above, update this file in the same PR.
