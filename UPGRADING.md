# Upgrading Gthulhu

Steps for releases that need action from users. `scripts/release.sh notes` puts a version's section at the top of its release notes.

## v2.1.0

### Control API listens on localhost by default (#226)

**Who is affected:** anyone who calls the scheduler daemon's control API (port 18080) from outside its pod or host, sets `scheduler.daemon.controlAddr` or `-control-addr`, or upgrades with `helm upgrade --reuse-values`. Other setups need no changes.

**What changed:** the control API has no authentication and used to listen on all interfaces, so anything that could reach the pod IP could change that node's scheduler settings. It now listens on `127.0.0.1:18080` by default. The Decision Maker sidecar already uses that address.

**What to do:**

- **If you use `--reuse-values` or set the address yourself:** the old address is kept, so the port stays open. Set it when you upgrade: `--set scheduler.daemon.controlAddr=127.0.0.1:18080`.
- **If you call the API from elsewhere:** use the Manager's `/api/v1/scheduler/runtime-config` endpoints. For debugging, `kubectl port-forward <scheduler-pod> 18080:18080` still works.
- **If you must expose the port:** set `scheduler.daemon.controlAddr` to `":18080"`, and limit who can reach it, for example with a NetworkPolicy.

To check, this should print a `127.0.0.1` address (use your own release name and namespace):

```bash
kubectl get daemonset gthulhu-scheduler -n <namespace> -o yaml | grep -A1 -e '- -control-addr'
```

### Pod scheduling strategies now match worker threads (#220)

The Decision Maker now checks `commandRegex` against every thread name in selected Pods. Previously it checked only each process's main thread. Workers often share the process name, so even `^myapp$` can match many threads. An empty expression matches them all.

Before upgrading, review strategies with priorities 1 through 9. Every matching thread can preempt other workloads. Narrow the expression to the threads that need preemption, or use priority 10 through 20 for non-preemptive scheduling.

In kernel mode, count matching threads across all policies. Each node can prioritize at most 4,096 threads.

### Daemon restart delay must be positive (#221)

If you set `-restart-delay` or the Helm value `scheduler.daemon.restartDelay` to zero or a negative duration, change it to a positive duration such as `2s` before upgrading. Otherwise the daemon will refuse to start. The default remains `2s`.

## v2.0.0

**Who is affected:** anyone with a node scheduling policy that uses `draSelectors[].deviceClass`, or an empty DRA selector. Other setups need no changes for this.

**What changed (#166):** `deviceClass` used to be compared with the DRA *driver* name. It now names a Kubernetes `DeviceClass` object, and a new `driver` field takes the driver name. A policy keeps working unchanged only if a `DeviceClass` with that name exists and selects that same driver. If there is no such class, creating or updating the policy fails, and an existing policy stops following node changes.

**Empty DRA selectors are rejected (#211):** a selector with no `driver`, `deviceClass` or attribute key used to match every node with a DRA device. Creating or updating such a policy now fails. An existing one keeps its current nodes but stops following node changes. If you meant "any DRA device", add one selector per driver.

DRA selectors now read `resource.k8s.io/v1`, `v1beta2` or `v1beta1`. A cluster that serves only `v1alpha3` is no longer supported for them.

**Upgrade in this order:**

1. Update the `NodeSchedulingPolicy` CRD, **only if Helm doesn't manage it**: you installed it with `kubectl`, or another Helm release did. Otherwise skip this step, because `helm upgrade` updates it.

   ```bash
   kubectl apply --server-side --force-conflicts -f https://raw.githubusercontent.com/Gthulhu/Gthulhu/v2.0.0/api/deployment/crds/nodeschedulingpolicy-crd.yaml
   ```

   If the CRD is still the old one, saving a policy that uses `driver` fails with an error that tells you to update it.

2. Upgrade Gthulhu. If you don't use the Helm chart, also apply `api/deployment/rbac/manager-crd-rbac.yaml`: the Manager now needs to read `deviceclasses`.
3. In each affected policy, move the driver name from `deviceClass` to `driver`, in the web UI or with `PUT /api/v1/node-scheduling-policies` (send the whole policy, because it replaces the old one):

   ```diff
    "draSelectors": [
   -  { "deviceClass": "gpu.example.com" }
   +  { "driver": "gpu.example.com" }
    ]
   ```

4. Check the matched nodes with `POST /api/v1/node-scheduling-policies/preview`.

### Going back to v1.4.0

v1.4.0 doesn't know `driver` and ignores it, so a policy that uses it would match more nodes than you want. Before you go back:

1. Back up the policies:

   ```bash
   kubectl get nodeschedulingpolicies -A -o yaml > node-policies.yaml
   ```

2. In each policy that uses `driver`, move the value back to `deviceClass` with `kubectl edit`.
3. Run `helm upgrade` with the v1.4.0 chart. **Don't use `helm rollback`:** it can put the old CRD back, even if the command itself fails. Kubernetes then removes `driver` from each policy the next time it is written, and upgrading again doesn't restore it.

If you already ran `helm rollback`, apply the CRD from step 1 of the upgrade before anything changes a policy. Policies that weren't written in between get their `driver` back; restore the others from the backup.
