# Workload adapters: design for the open gaps

Status: **proposal**, except for two parts that were approved and are in #244. See
[Decisions](#decisions).

PR [#244](https://github.com/Gthulhu/Gthulhu/pull/244) defines the workload adapter
contract. It leaves four questions open, and this page proposes an answer to each:

1. [Registration](#1-registration): who may register a thread, and how do we check it?
2. [Conflicts](#2-conflicts-between-adapters): what if adapters disagree?
3. [Drift](#3-drift-between-preview-and-apply): is what runs still what was previewed?
4. [Fixtures for the UPF study](#4-fixtures-for-the-upf-study): what does
   [#215](https://github.com/Gthulhu/Gthulhu/issues/215) need to record?

## Summary

| Gap | Recommendation | In #244 | Later |
|---|---|---|---|
| Registration | A process registers its own threads over a Unix socket. The kernel tells the Decision Maker who is calling. | Nothing | The registrar, off by default |
| Conflicts | The Pod's annotation decides the role, never an adapter. Any doubt means no boost. Later, each container names its adapter. | Accept only an annotation as proof of a role | Adapter annotation, time limit per adapter |
| Drift | Preview approval covers the role hints, but not thread IDs. | Add the role hints to the plan's fingerprint | `maxThreads` per role, preview across policies |
| UPF fixtures | An optional `observations` block for CPU time, including work outside the Pod | Nothing | Extend the format with the first UPF capture |

Live scheduling stays off until the registrar exists: without registrations, no match
can be `explicit`. So #244 is safe to merge first.

### The two examples

**vLLM** ([#214](https://github.com/Gthulhu/Gthulhu/issues/214)). A Pod has the containers
`prefill` and `decode`. In `decode`, one thread of the engine process runs the model. Other
threads in the same process have the same name, `VLLM::EngineCor`. Only the model thread
should get the role `decode`:

```yaml
annotations:
  role.scheduling.gthulhu.io/prefill: prefill
  role.scheduling.gthulhu.io/decode: decode
```

**UPF** ([#215](https://github.com/Gthulhu/Gthulhu/issues/215)). free5GC's UPF is a Go
program. It is understood to leave packet forwarding to the gtp5g kernel module; the study
has to confirm that. Two things make it different from vLLM:

- The Go runtime moves goroutines between threads. A thread has a stable role only if the
  program calls `runtime.LockOSThread`.
- Packet work in the kernel can run in threads outside the Pod, such as `ksoftirqd`.
  Adapters never see those.

## 1. Registration

A registration says *which* thread is meant. The role comes from the container's annotation.

### Options

**A. Through the Manager.** An operator reads the thread IDs on the node and sends them to
the Manager.

- *vLLM:* works until the worker restarts. Then someone has to do it again.
- *UPF:* the same.

**B. HTTP with the Pod's service account token.** The workload calls the Decision Maker on
its node. A token review confirms the Pod.

- *vLLM:* the model thread reports "I am thread 42". The token proves the Pod, but not the
  container. `prefill` and `decode` can both have a thread 42, so the Decision Maker has to
  believe the container name in the request.
- *UPF:* the same. The UPF also needs a token and network access to the node.
- Whoever copies the token can send requests until it expires.

**C. Unix socket.** The Decision Maker listens on a socket that is mounted into the Pod. The
kernel reports which process connected.

- *vLLM:* the engine process connects and sends `42`. The Decision Maker knows from the
  kernel that the caller is host process 2010, and finds that its thread 42 is host thread
  2013. The process can't name a thread of `prefill`.
- *UPF:* the same call from Go, after `runtime.LockOSThread`. Without the lock, the
  registered thread soon runs other goroutines.
- The socket has to get into the Pod, see [Getting the socket into the Pod](#getting-the-socket-into-the-pod).

**D. A special thread name.** The thread renames itself to something like `gth:decode`, and
the Decision Maker reads the name.

- *vLLM:* doesn't work reliably. A new thread inherits the name of the thread that created
  it, so helpers that the model thread starts later would be marked too.
- *UPF:* the same problem, because the Go runtime starts threads on its own.

| | A. Manager | B. HTTP + token | C. Unix socket | D. Thread name |
|---|---|---|---|---|
| Proves | the operator | the Pod | the process, so also container and Pod | the thread |
| Survives a worker restart | no | yes | yes | yes |
| Wrong threads possible | typing errors | same ID in another container | no | inherited names |
| Can be replayed | yes | until the token expires | no | no |
| Setup in the Pod | none | token, network | socket mount | none |

### Recommendation: C

The registrar is part of the Decision Maker. Its sidecar already runs privileged, in the
host PID namespace, and with the host's `/proc`. The socket serves only registration, and is
separate from the Decision Maker's HTTP API. It is **off by default**.

#### Who may register

- A process may register **only its own threads**. It can't register other processes, not
  even in the same container.
- The process must run in a Pod on this node, according to its cgroup.
- Registering gives no role and no priority. That also takes a role hint on the container
  and a policy that selects the Pod.
- Proposed limits: 16 threads per container and 1,024 per node. Further requests are refused.

What remains: any process in a container with a role hint can register its own threads. If a
container runs untrusted code, don't give it a role hint.

#### How a thread is identified

```mermaid
sequenceDiagram
    participant W as Engine process (decode)
    participant R as Registrar (Decision Maker)
    participant K as Kernel
    W->>R: connect, "register my thread 42"
    R->>K: who connected? (SO_PEERCRED, SO_PEERPIDFD)
    K-->>R: host process 2010, and a pidfd for it
    R->>K: read /proc/2010/task/*/status and stat
    K-->>R: thread 2013 has NSpid "2013 42", start time 20030
    R->>K: read its cgroup, check the pidfd
    K-->>R: container of "decode", process still running
    R-->>W: accepted
```

1. Get the caller's host process ID with `SO_PEERCRED`, and a pidfd with `SO_PEERPIDFD`
   (Linux 6.5 or later; custom scheduling needs 6.12.11 anyway).
2. Look through the threads of **that process only** for the one whose last `NSpid` value is
   the ID it sent. Thread IDs are unique in a PID namespace, so there is at most one. This is
   the translation that DJL1n [suggested](https://github.com/Gthulhu/Gthulhu/pull/244#issuecomment-8308506506).
3. Read the thread's start time and cgroup from the host's `/proc`.
4. Read the start time again, and check with the pidfd that the process is still running. If
   anything changed, refuse the request.
5. Store the host process ID, thread ID, start time, cgroup, Pod UID and the node's boot ID.

The client must keep the thread alive until it gets the answer.

These rules come from a test on Linux 6.18, with a client in its own PID namespace:

| Test | Result | Consequence |
|---|---|---|
| Client in a PID namespace sends its own thread ID | `NSpid` gave the right host thread, with the right start time | The translation works |
| The caller exits before the registrar looks | `SO_PEERCRED` still returned its old ID; the pidfd showed that it had exited | The pidfd check is required |
| Client in a time namespace reads its own start time | 10175875, while the host saw 175875 | Never use a start time from the client |
| Process calls `exec` | Same process ID and start time | See [Limits](#limits) |
| Socket directory mounted read-only | Connecting worked, creating files didn't | Mount it read-only |

#### Expiry and revocation

| Event | What happens |
|---|---|
| The thread exits | The registration no longer matches a live thread and is deleted at the next poll |
| The container restarts | The same, as all its threads are new. The new process registers again |
| The thread moves to another cgroup | The registration is deleted |
| The Pod is deleted | The same as for an exited thread |
| The process withdraws it | It sends an unregister request for its own thread |
| An administrator withdraws it | Remove the role hint or the policy. The Manager delivers this within about 30 s |
| The node reboots | Everything is gone: the state is in `/run`, and the boot ID differs |
| The Decision Maker restarts | It loads the stored registrations, and checks every field against `/proc` before it uses them |

There is no time limit besides these. A heartbeat would force every workload to run a
background loop, and the checks above already run at every poll.

*Alternative for restarts:* keep the connection open, and let the client connect again if it
closes. This needs no stored state, but each workload needs a reconnect loop. With stored
state, one request at startup is enough, which is easier to add to vLLM.

#### Reused thread IDs

| When the ID is reused | Protection |
|---|---|
| Between connecting and checking | pidfd, and reading the start time twice |
| Between registration and matching | Process ID, thread ID and start time must all match (done in #244) |
| Between matching and applying | The scheduler checks the start time (done in #188) |
| After it was applied | **Partial.** The BPF map uses only the thread ID, so a new thread can have the old priority until the next check, about 1 s. This is invariant [I3](claim2core.md#3-correctness-invariants) and not specific to adapters |

Start times count in steps of 10 ms. Two threads could be confused only if the node used up
all its thread IDs within one step.

#### Replay

There is nothing useful to replay. A request contains only a thread ID, and the kernel says
who sent it. The same bytes from another process can only name that process's own threads. A
repeated request changes nothing. Stored registrations are checked as described above.

#### Getting the socket into the Pod

- **First version:** a read-only `hostPath` mount of the socket's directory. Mount the
  directory, not the socket, so that it still works after the Decision Maker restarts.
- **Later:** the `baseline` and `restricted` Pod Security Standards don't allow `hostPath`. A
  small CSI driver can provide the directory instead, as SPIFFE's CSI driver does for SPIRE.

The state file is in another directory that isn't mounted into Pods.

#### Limits

- A process that registers a thread and then calls `exec` keeps the registration. It is still
  the same container with the same role hint.
- Sandboxed runtimes such as gVisor and Kata don't show their threads to the host. Their
  requests are refused.
- On nodes with SELinux, the container may need permission to connect. Not tested yet.

#### Open question for #214

Where does vLLM call the registrar? It has to run in the model thread, or know its ID. That
depends on vLLM's executor, and DJL1n knows best where a hook fits.

## 2. Conflicts between adapters

Suppose two adapters look at the same vLLM thread, 2013.

### What #244 does today

- A role counts only if the container's annotation names it, and the thread is registered. An adapter can't make up a role.
- If the annotation says `prefill,decode`, the thread is ambiguous and gets no role.
- If any adapter calls the thread ambiguous, it gets no role.

### Options

**A. Any doubt wins (today).**

- *vLLM:* the `vllm` adapter says `decode`. A second adapter reports "ambiguous" because of
  the thread's name. The thread gets no boost, and the preview shows why.
- *UPF:* a faulty second adapter can switch off the UPF's boost, but it can't grant one.

**B. Ranked adapters.** An administrator ranks them, and the highest wins.

- *vLLM:* `vllm` ranks first, so the thread gets `decode`. If `vllm` is the one that is wrong,
  the correct doubt is ignored.
- *UPF:* one ranking has to suit every workload on the node.

**C. Each container names its adapter.**

```yaml
annotations:
  role.scheduling.gthulhu.io/decode: decode
  adapter.scheduling.gthulhu.io/decode: vllm
```

- *vLLM:* only `vllm` looks at `decode`. There is nothing to arbitrate.
- *UPF:* the container `upf` names `free5gc-upf`. Both adapters may use a role called
  `worker` without affecting each other.

**D. Majority.** With two adapters there is no majority, and two adapters can make the same
mistake.

| | A. Any doubt wins | B. Ranking | C. Named adapter | D. Majority |
|---|---|---|---|---|
| Can boost a doubtful thread | no | yes | only if the named adapter misses it | yes |
| One faulty adapter can block others | yes | lower ranks can't | no | sometimes |
| Work for the user | none | ranking per node | one annotation | none |

### Recommendation: A now, C before a second adapter is enabled

Losing a boost costs some speed. A wrong boost takes CPU time from other workloads. So
doubt should win, and A is right for #244, where no adapter is enabled yet.

With C, the named adapter is the only one that runs for that container. Without the
annotation, rule A still applies.

The complete order is then:

1. The annotation gives the possible roles. More than one is ambiguous.
2. The named adapter, or any adapter if none is named, can still veto.
3. In a policy, competing roles go to the one with the smallest boost (`ConflictRule`).
4. Between policies, the smallest boost wins too.

Steps 3 and 4 exist already.

**Change in #244: no role from a Pod label.** #244 first accepted a label as proof of a role
too. A label belongs to the whole Pod. With `role: decode` on the vLLM Pod, a registered thread in
the `prefill` container could become `decode`. No adapter needs labels yet, so a role from a
label now counts as `inferred`.

**An adapter that hangs.** A failing adapter is already isolated, but one that never returns
would stop strategy updates for the whole node. Before a second adapter is enabled, give each
one a time limit, and skip it while it is still running. Tracked with C.

## 3. Drift between preview and apply

With `requirePreview`, a plan is applied only after someone has previewed it. The Decision
Maker compares fingerprints. A fingerprint covers the policy, the Pod, the claims, the CPUs
and the roles' priorities. Before the change in #244, it covered **neither the role hints nor
the threads**.

What could go wrong with vLLM:

1. An administrator previews the plan. `decode` has one registered thread. Approved.
2. Someone changes the annotation of the `api` container to `decode`.
3. Its registered threads get the boost too. Nobody has previewed that.

### Options

**A. Leave it.** Steps 2 and 3 stay possible.

**B. Approve the exact threads.**

- *vLLM:* each worker restart creates new threads, so the boost stops until someone previews
  again, perhaps at night.
- *UPF:* the same after each restart of the UPF.

**C. Approve the role hints.** The fingerprint includes each container's roles.

- *vLLM:* a restart changes nothing. Step 2 above changes the fingerprint, so the plan waits
  for a new preview.
- *UPF:* changing `upf` from `packet-worker` to `packet-worker,control` needs a new preview.
  The role is now ambiguous anyway.

**D. Limit the number of threads.** A policy role gets a limit, for example `maxThreads: 1`.

- *vLLM:* a faulty hook registers 12 helpers as well. That exceeds the limit, so the role
  gets **no** threads, and the preview says why. Picking one of them would be a guess.
- *UPF:* `maxThreads: 4` for four packet workers.
- The limit is part of the policy, so the fingerprint covers it already.

| | A. Leave it | B. Exact threads | C. Role hints | D. Limit |
|---|---|---|---|---|
| Notices changed roles | no | yes | yes | no |
| Notices extra threads | no | yes | no | yes |
| Survives a restart | yes | no | yes | yes |

### Recommendation: C and D together

C covers *what* was approved, D covers *how much*.

**C is in #244**, because #244 makes hints decide roles. Details:

- It uses the sorted container names with their parsed roles. Spaces or an unrelated annotation
  then change nothing.
- Without hints, the field is left out, so existing plans keep their fingerprints.
- If the Manager is older than the Decision Maker, it computes another fingerprint. The plan
  then waits for a preview after a Decision Maker restart, which is the safe direction.
- When a boost is withdrawn because of this, the reason says that the role hints changed.

**D comes with the registrar.** It is a new optional field in `DRAExecutionPolicy`.

**Another difference: several policies.** If two policies select the same vLLM Pod, the
smaller boost wins when they are applied. The preview compiles only one policy, so it can
show a boost that never happens. Later, the preview should include the node's other policies
and show the winner.

## 4. Fixtures for the UPF study

The format in #244 records a Pod, its threads, and the expected roles. #215 has to answer
something else first: *is there a thread worth boosting?* For that it needs CPU time, also
for work outside the Pod.

### Options

**A. Use `capture.notes`.** Works today, but it's free text. No test can check it.

**B. An optional `observations` block.** Measurements stand next to the threads. They are for
reviewers and tests. **Adapters never get them.**

**C. Several snapshots in one fixture.** Shows how threads come and go, but every fixture and
test gets more complex.

**D. A separate format for studies.** The thread list exists twice, and the redaction checks
have to cover both.

### What B looks like

For the UPF (all numbers are made up):

```json
"observations": {
  "load": "downlink UDP, 1 Gbit/s, 1 session",
  "windowMs": 10000,
  "ticksPerSecond": 100,
  "tasks": [
    { "tid": 3001, "userTicks": 12, "systemTicks": 9 },
    { "tid": 3004, "userTicks": 10, "systemTicks": 11 }
  ],
  "outsidePod": [
    { "comm": "ksoftirqd/3", "ticks": 640 }
  ],
  "softirqTicksByCPU": { "3": 810 }
}
```

- *UPF:* the two Go threads used 42 ticks, while CPU 3 spent 810 in softirq. In this made-up
  case, boosting the Pod's threads can't help much, and `expected.matches` is empty. That is
  a valid result for #215.
- *vLLM:* the block is optional. It could show that the registered thread does the work and
  the helpers with the same name don't.

| | A. Notes | B. Observations | C. Snapshots | D. Separate format |
|---|---|---|---|---|
| Can be checked | no | yes | yes | yes |
| Existing fixtures change | no | no | yes | no |
| Covers work outside the Pod | as text | yes | no | yes |
| Shows thread changes | as text | no | yes | possible |

### Recommendation: B, added together with the first UPF capture

- Don't add it to #244. The capture will show which fields are needed.
- Until then, the study can put the same numbers in `capture.notes`.
- `outsidePod` is a separate list, so that kernel threads never look like something an
  adapter could match.
- Checks: each `tid` must be in `input.tasks`, and no value may be negative.
- Redaction: also reject tunnel and session IDs (TEID, SEID). Names such as the DNN or the
  gNB can't be recognized automatically, so check them by hand.
- Add C only if the study shows that changing threads matter.

Two fixtures to start with:

| Fixture | Expected |
|---|---|
| Go threads with a role hint, but none is registered | No match, and a `missing_hint` issue |
| One locked and registered worker thread | One `explicit` match for that thread |

**How #215 decides.** Compare the CPU time of the Pod's threads with the total for packet
work, including softirq. If the Pod's share is small, stop or change the scope: an adapter
can't help with work that it can't see. Ultronious should propose the limit from the
measurements.

## What lands where

**In #244**, two small changes, approved by Chen on 2027-01-02:

1. Accept only the annotation as proof of a role, not a Pod label.
2. Add the role hints to the plan's fingerprint.

**Follow-up issues**, not filed yet:

| # | Work | Needed before |
|---|---|---|
| F1 | Registrar with the Unix socket, `maxThreads`, and a Helm option that is off by default | Any live boost from an adapter |
| F2 | Adapter annotation and a time limit per adapter | Enabling a second adapter |
| F3 | Preview that includes the node's other policies | Nothing, but it makes previews correct |
| F4 | `observations` in fixtures, with the first UPF capture | The adapter decision in #215 |
| F5 | CSI driver for the socket | Use in `baseline` or `restricted` namespaces |

F1 is the only one that the first vLLM adapter needs for live use. Its first PR uses fixtures
only, so it needs just #244.

## Decisions

| Question | Status |
|---|---|
| Take roles only from the annotation, not from a Pod label | **Approved** by Chen on 2027-01-02, in #244 |
| Add the role hints to the plan's fingerprint | **Approved** by Chen on 2027-01-02, in #244 |
| Registration over a Unix socket, with the registrar inside the Decision Maker | **Open** |
| Reload stored registrations after a Decision Maker restart, rather than keep a connection open | **Open** |

The registrar (F1) waits for the two open questions.
