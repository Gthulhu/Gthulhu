# Claim2Core — from Kubernetes ResourceClaims to Linux task scheduling

> **DRA chooses what and where; Gthulhu controls how it actually runs.**

The [original roadmap](https://github.com/Gthulhu/Gthulhu/issues/141) is closed.
This page tracks implementation progress and the safety checks for each phase.
When a phase lands, update the status table in the same PR.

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
| 1 | Correct DRA semantics: `resource.k8s.io/v1`, all node scopes, DeviceClass ≠ driver, inline attributes, qualified names | #133 | Done (#166) | [Inventory](../api/manager/k8s_adapter/dra_inventory.go) |
| 2 | Read-only ResourceClaim observer and node-local delivery | #144, #170 | The Manager observes allocations (#159) and pushes a full snapshot to each online Decision Maker, including empty snapshots that clear old bindings (#190). | [Observer](../api/manager/k8s_adapter/claim_bindings.go), [delivery](../api/manager/service/claim_binding_sync.go) |
| 3 | Preview, provenance and BPF verification | #134, #171, #176 | Task preview and per-key readback (#161), whole-map audits (#189) and release tracking (#194) are implemented. See I2 and I6 for limits. | [Preview](../api/decisionmaker/service/node_policy_preview.go), [map audit](../internal/scheduler/map_audit.go), [apply and removal](../internal/scheduler/priority_tasks.go) |
| 4 | Compile and apply a static `DRAExecutionPolicy` | #145, #173–#175 | The compiler (#169), Decision Maker preview (#191), role assignment (#192) and strategy delivery (#193) are in place. | [Compiler](../api/pkg/executionpolicy/compile.go), [apply](../api/decisionmaker/service/execution_plan_apply.go) |
| 5 | Map workload threads to roles | #146, [#179](https://github.com/Gthulhu/Gthulhu/issues/179) | The interface shipped in #147. The [shared contract](#workload-adapters) ([#213](https://github.com/Gthulhu/Gthulhu/issues/213)) defines hints, confidence and fixtures. No adapter is registered yet: the vLLM adapter ([#214](https://github.com/Gthulhu/Gthulhu/issues/214)) and free5GC/UPF feasibility study ([#215](https://github.com/Gthulhu/Gthulhu/issues/215)) are open. | [Adapter interface](../api/decisionmaker/domain/workload_adapter.go), [matching](../api/decisionmaker/service/workload_adapter.go) |
| 6 | Bounded runtime controller | #180, [#202](https://github.com/Gthulhu/Gthulhu/issues/202) | The controller and replay harness (#197), node-local sampling and overrides (#199), Decision Maker configuration API (#203) and priority ordering fix (#208) are in place. Manager configuration delivery and the UI remain open ([#202](https://github.com/Gthulhu/Gthulhu/issues/202)). | [Controller](../api/pkg/executionpolicy/controller/controller.go), [Decision Maker](../api/decisionmaker/service/execution_plan_controller.go) |

Runtime adjustments depend on the static plan and its provenance.
Plans use static class settings by default. The Decision Maker exposes
[GET and PUT /api/v1/runtime-controller](../api/decisionmaker/rest/execution_policy_hdl.go).
The Decision Maker counts background dispatches within each plan. With a valid sample for
the controlled role but no background dispatches, the controller sets
`SafeToPreempt` to false and prevents a boost above the static baseline.
With no sample for the controlled role, it returns to the static plan.

The remaining research tracks cover device-local execution domains ([#181](https://github.com/Gthulhu/Gthulhu/issues/181)),
shared-device interference ([#182](https://github.com/Gthulhu/Gthulhu/issues/182)), health-aware degradation ([#183](https://github.com/Gthulhu/Gthulhu/issues/183)) and
cooperative reclamation ([#184](https://github.com/Gthulhu/Gthulhu/issues/184)). Issue [#185](https://github.com/Gthulhu/Gthulhu/issues/185) tracks the evaluation harness.

### Workload adapters

An adapter maps the threads of one Pod to roles. It sees only
[node-local data](../api/decisionmaker/domain/workload_adapter.go): the Pod's metadata,
its threads with their container names, and thread registrations. The Manager
sends the metadata with the policies, so matching needs no Kubernetes request (I10).

An explicit match needs two declarations:

1. **The container's role**, as a Pod annotation. A container that does the work of
   several roles lists them all and is then ambiguous:

   ```yaml
   metadata:
     annotations:
       role.scheduling.gthulhu.io/worker: decode   # "worker" is the container's name
   ```

   Only this annotation proves a role. A Pod label covers all containers, so a role taken
   from one is `inferred`.

2. **The thread**, as a registration with its TGID, TID and start time in the host PID
   namespace. How workloads submit registrations is still open
   ([#214](https://github.com/Gthulhu/Gthulhu/issues/214)), so only fixtures have them today.

The Decision Maker checks both against its own copy of the data, so an adapter can't
make a match explicit by itself. A thread whose hints name several roles is ambiguous,
even if the policy uses only one of them or different adapters found them.

With `requirePreview`, a preview approves the role hints it saw, shown as `roleHints`. If
one changes, the plan waits for a new preview. Restarted threads don't need one.

| Result | Shown in the preview as | Affects scheduling |
|---|---|---|
| `explicit` match: both are declared | `assignments` | Yes |
| `inferred` match: anything else, such as a thread name | `previewOnlyMatches` | No |
| Missing hint or ambiguous role | `roleIssues` | No |
| Failed adapter | `assignmentWarnings`; other adapters still count | No |

Adapters are tested by replaying [fixtures](../api/decisionmaker/service/testdata/workload_adapters)
with the [adaptertest](../api/decisionmaker/service/adaptertest/fixture.go) package, which also
documents the format and what must be redacted.

## 3. Correctness invariants

Claim2Core is judged on correctness properties, not only benchmark wins. Each
invariant below must hold for any code that writes runtime state. "Status"
records how far the current code enforces it; reviewers should reject changes
that weaken an enforced invariant or add a new write path without addressing
the open ones that apply to it.

| # | Invariant | Status today |
|---|---|---|
| I1 | **CPU envelope is a hard boundary.** A task is never moved outside the cpuset established by DRA / cgroups / kubelet. Gthulhu optimizes ordering, slice, weight and locality *inside* it. | Partial — plans only name CPUs inside the allocated cpuset (#169); task preferences are narrowed to the container cpuset (#174) and re-checked against it every apply cycle (#175). CPU preferences are recorded but not yet enforced by the kernel-mode priority map, so tasks are never moved. |
| I2 | **No stale policy after release.** Claim deallocation, Pod deletion or policy deletion leaves no runtime entry that can affect a future task. | Partial. Claim release, Pod or policy deletion, and boost expiry withdraw plan strategies. The scheduler verifies removals by readback and logs the release reason and `release_to_removal_ms` (#194). With successful delivery, allow one Manager reconciliation (30 s), one strategy poll (`api.interval`) and one scheduler loop iteration (about 1 s). Failed refreshes can delay cleanup. See I9 for snapshot expiry. |
| I3 | **TID reuse is harmless.** A policy for an old `(TID, starttime)` never affects a new task with the same TID. | Partial. On the kernel snapshot path, the scheduler [checks a supplied start time](../internal/scheduler/priority_tasks.go) before applying a strategy and between snapshots (#188). If the task exits, changes identity or cannot be verified, the scheduler drops the strategy. Entries without a start time skip this check. The BPF key is still the TID, so a reused TID can inherit a boost until the next check. |
| I4 | **No stale allocation.** Observing an older ResourceSlice pool generation, or a claim whose allocation has changed, never resurrects an invalid plan. A claim's `metadata.generation` alone cannot detect this: allocation lives in `status`, so a claim can be released or reallocated without its generation changing. | Partial — inventory discovery and topology resolution use only the newest pool generation; `ExecutionPlan.CheckFresh` compares the full binding tuple (claim UID, generation, driver / pool / device, node, NUMA, PCIe root) for every claim the policy references, so a release, reallocation, or a claim that was missing at compile time and is now allocated, makes the plan stale. |
| I5 | **Policy generation is monotonic** per policy, and a node never applies a generation older than one it has already applied. | Partial — `NodeSchedulingPolicy.Generation` exists and preview picks the newest cached generation; `ExecutionPlan.Supersedes` refuses older policy generations. The Decision Maker keeps the newer plan when an older policy generation arrives (#175). |
| I6 | **Actual ⊆ desired.** Actual BPF state equals, or is a safe subset of, desired state. Unexplained extra entries are a failure. | Partial. The kernel snapshot path reads back writes and removals for strategies with policy provenance (#161). A [whole-map audit](../internal/scheduler/map_audit.go) reports extra, missing and mismatched keys (#189). Periodic scans default to every 30 s. A negative `scheduler.map_audit_interval_sec` disables them. Only `scheduler.map_audit_remove_extra: true` enables periodic removal of extra keys. See I7 for startup cleanup. |
| I7 | **Restart reconstructs only valid state.** A Decision Maker restart rebuilds only entries that are still justified by current policy + allocation. | Partial. A restarted Decision Maker needs policies and usable claim bindings to rebuild plans. For `requirePreview`, the Manager sends [previously previewed fingerprints](../api/manager/service/plan_approvals.go) with the policies. After the first authoritative snapshot, the kernel scheduler removes unexplained keys regardless of periodic audit settings. It retries incomplete cleanup on subsequent snapshots (#195). |
| I8 | **Rollback is bounded and observable.** Falling back to the default scheduler behaviour happens within a bounded time and is visible in metrics / events. | Partial. The Decision Maker records plan withdrawals in `gthulhu_execution_plan_strategy_removals_total` (#194). If a plan write fails or cannot be verified, the scheduler attempts immediate removal and logs `execution_plan_rollback`. If that rollback still cannot be verified after 10 s, the retry loop requests scheduler shutdown (#196). Other unverified removals are retried without that timeout. Scheduler exit logs identify affected TIDs, Pods and policies. |
| I9 | **Fail closed on stale input.** If allocation or task identity cannot be confirmed (observer not synced, claim generation changed, task gone), the plan is not applied and the fallback is used. | Partial. The Decision Maker [treats missing, unsynced or stale snapshots as unusable](../api/decisionmaker/service/claim_binding_svc.go). By default, a snapshot becomes stale more than 90 s after receipt (#190). The compiler falls back on missing claims, misplaced allocations or an unknown required cpuset. See I3 for task identity checks. |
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
