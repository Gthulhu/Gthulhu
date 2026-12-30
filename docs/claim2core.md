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
| 1 | Correct DRA semantics: `resource.k8s.io/v1`, all node scopes, DeviceClass ≠ driver, inline attributes, qualified names | #133 | Done (#166) | `k8s_adapter/dra_inventory.go` |
| 2 | Read-only ResourceClaim observer: Claim → Pod → Node/device binding, no scheduling side effects | #144, #170 | Done (#159); delivery to the Decision Maker open (#170) | `k8s_adapter/claim_bindings.go`, `domain.ClaimDeviceBinding` |
| 3 | Preview / provenance: dry-run task matching and conflicts; intended-key provenance and BPF readback on apply / remove | #134, #171, #176 | Done (#161); whole-map reconciliation (#171) and release cleanup (#176) open | `decisionmaker/service/node_policy_preview.go`, `manager/service/node_policy_preview.go`, `internal/scheduler/priority_tasks.go` |
| 4 | Static `DRAExecutionPolicy`: portable intent compiled into a bounded execution plan | #145, #173–#175 | Done: API and compiler (#169), Decision Maker preview (#173), role assignment (#174), apply through the strategy path (#175) | `api/pkg/executionpolicy`, `api/deployment/crds/draexecutionpolicy-crd.yaml` |
| 5 | One workload adapter with explicit task-role mapping | #146, #179 | Adapter interface + fixture adapter done (#147); first real adapter open (#179) | `decisionmaker/service/workload_adapter.go`, `decisionmaker/domain/workload_adapter.go` |
| 6 | Bounded closed-loop runtime controller | #180 | Done: per-class bounds, pure controller and replay harness (#197), Decision Maker override wiring and node-local signal collection (#180) | `api/pkg/executionpolicy/controller`, `decisionmaker/service/execution_plan_controller.go` |

Note on Phase 6 background-starvation scoping: Decision Maker currently
aggregates `ClassBackground` deltas within the same `ExecutionPlan`. Because
`controller.Measure` fails closed when `Background.RunCount == 0` (I9), a
policy without a matched background role stays capped at `unsafe_to_preempt`
until cross-plan or node-wide background aggregation is added.

Open invariant work: TID reuse I3 (#172), restart I7 (#177), rollback I8
(#178). Research tracks: device-local execution domains (#181), shared-device
interference (#182), health-aware degradation (#183), cooperative reclamation
(#184). Evaluation harness: #185.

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
| I1 | **CPU envelope is a hard boundary.** A task is never moved outside the cpuset established by DRA / cgroups / kubelet. Gthulhu optimizes ordering, slice, weight and locality *inside* it. | Partial — plans only name CPUs inside the allocated cpuset (#169); task preferences are narrowed to the container cpuset (#174) and re-checked against it every apply cycle (#175). CPU preferences are recorded but not yet enforced by the kernel-mode priority map, so tasks are never moved. |
| I2 | **No stale policy after release.** Claim deallocation, Pod deletion or policy deletion leaves no runtime entry that can affect a future task. | Partial — strategy removals are verified by readback (#161). Plan-derived strategies are withdrawn when a claim is released, the Pod or policy is removed, or the boost expires, and the scheduler logs the Decision Maker's reason and `release_to_removal_ms` (#176). Bound: one Manager reconciliation (30s) for the release to reach the node, plus one strategy poll (`api.interval`) and one scheduler loop iteration (1s). |
| I3 | **TID reuse is harmless.** A policy for an old `(TID, starttime)` never affects a new task with the same TID. | Partial — `TaskIdentity` / `TaskInfo` carry `starttime`; apply-time checks against it are open. |
| I4 | **No stale allocation.** Observing an older ResourceSlice pool generation, or a claim whose allocation has changed, never resurrects an invalid plan. A claim's `metadata.generation` alone cannot detect this: allocation lives in `status`, so a claim can be released or reallocated without its generation changing. | Partial — inventory discovery and topology resolution use only the newest pool generation; `ExecutionPlan.CheckFresh` compares the full binding tuple (claim UID, generation, driver / pool / device, node, NUMA, PCIe root) for every claim the policy references, so a release, reallocation, or a claim that was missing at compile time and is now allocated, makes the plan stale. |
| I5 | **Policy generation is monotonic** per policy, and a node never applies a generation older than one it has already applied. | Partial — `NodeSchedulingPolicy.Generation` exists and preview picks the newest cached generation; `ExecutionPlan.Supersedes` refuses older policy generations. The Decision Maker keeps the newer plan when an older policy generation arrives (#175). |
| I6 | **Actual ⊆ desired.** Actual BPF state equals, or is a safe subset of, desired state. Unexplained extra entries are a failure. | Partial — live node-policy strategies carry their intended key (`NodePolicyMatch.IntendedKey`), and on apply, replace and remove the scheduler reads that key back from both maps and compares it with the desired values (point-in-time, per key; #161). Preview itself returns matched tasks, conflicts and warnings, not readback. Open: whole-map reconciliation that finds entries no current strategy explains. |
| I7 | **Restart reconstructs only valid state.** A Decision Maker restart rebuilds only entries that are still justified by current policy + allocation. | Partial — the Decision Maker keeps no persistent state: after a restart it applies nothing until the Manager has pushed synced claim bindings and policies, and it reapplies a plan that requires preview only if the Manager reports that plan as previewed (#177). After the first snapshot, the scheduler removes priority-map entries the current desired state does not explain (#177, building on #171). |
| I8 | **Rollback is bounded and observable.** Falling back to the default scheduler behaviour happens within a bounded time and is visible in metrics / events. | Partial — plan-derived entries roll back on: plan fallback, unusable claim bindings, an expired boost, a released claim or deleted Pod/policy (Decision Maker reasons, `gthulhu_execution_plan_strategy_removals_total`, #176/#178), and on a failed or mismatched apply readback (immediate removal, `execution_plan_rollback`, #178). A sched_ext exit or scheduler shutdown is recorded with the affected TIDs, Pods and policy generations; the kernel has already returned every task to the default scheduler. Bounds: readback failures within the same loop iteration; Decision Maker triggers within one strategy poll plus one loop iteration (1s) of being noticed. |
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
5. **Carry provenance.** A compiled plan records the policy generation, the
   complete list of claims the policy references, and for every allocation
   it used the full binding: claim UID and generation, driver / pool /
   device, node and topology. Claim generation is not an allocation
   revision (see I4), so staleness is detected by comparing this whole
   tuple with the currently observed bindings, including claims that were
   missing at compile time and have since been allocated.
6. **Revalidate at apply time.** Freshness is checked against the observed
   bindings immediately before every apply, not only at compile time; a
   plan that no longer matches is recompiled, never applied.
7. **Fail closed (I9).** Stale or missing claims, an unsynced observer, or an
   empty cpuset produce a plan whose state says so and whose action is the
   configured fallback.
8. **Be previewable before apply.** With `requirePreview`, nothing reaches the
   BPF map until the plan has been exposed through preview.

The v1alpha1 API, its validation and the compiler live in
`api/pkg/executionpolicy`; the CRD is
`api/deployment/crds/draexecutionpolicy-crd.yaml` and a sample is in
`api/deployment/examples/draexecutionpolicy-sample.yaml`. The default
execution-class table is:

| Class | Priority | Time slice | Device-local CPUs | Boost TTL |
|---|---:|---:|---|---|
| `latency-critical` | 10 | 2 ms | yes | `maxBoostDuration` |
| `communication-progress` | 5 | 1 ms | yes | `maxBoostDuration` |
| `throughput-oriented` | 0 | 20 ms | no | — |
| `background` | 0 | 5 ms | no | — |

Priority follows qumun strategy semantics: levels `1..9` are preemptive,
`10..20` apply decreasing virtual-time reduction (lower positive value is
stronger), and `0` is non-boosting. Admins may supply their own table, bounded
to priority `<= 20` and time slice `<= 100 ms`. Per-class Phase 6 controller
bounds must stay within one priority band (`1..9` or `10..20`) so closed-loop
adjustment cannot toggle preemption; `allowDeboost` explicitly permits
sustained background-starvation backoff to step past `maxPriority` to `0`.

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

For a narrower test of runtime backoff with placement held fixed, see
[Claim2Core backoff under CPU contention](claim2core-contention.md).

## 8. Contributing

Implementation issues are claimable — comment on the issue with the scope you
want to own before starting. Prefer small, reviewable PRs. When a PR changes
the status of a phase or invariant above, update this file in the same PR.
