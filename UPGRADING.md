# Upgrading Gthulhu

Steps for releases that need action from users. `scripts/release.sh notes` puts a version's section at the top of its release notes.

## v3.1.0

### Busy CPUs are divided by CPU requests

**Who is affected:** everyone who uses Gthulhu's own scheduler (`mode: gthulhu`, the default). No configuration has to change, but pods can get a different share of a busy node. Nodes with idle CPUs, `mode: scx` and monitoring-only installations are not affected.

**What changed:** Gthulhu used to ignore cgroup v2 `cpu.weight`, which Kubernetes sets from CPU requests, and shared busy CPUs between threads. It now shares them between cgroups by weight, as the kernel's default scheduler does:

- A pod with a larger CPU request gets more CPU time than one with a smaller request.
- More threads no longer give a pod more CPU time. This is also true when all weights are the same.
- **Pods without a CPU request have the lowest weight.** On a busy node they can get very little CPU time. They still run about once a second.
- Priorities keep their meaning. Threads with priorities 1 through 9 still go before all others, whatever their weight.

This applies to kernel mode and to user mode with the default plugin. CPU limits are still not enforced while Gthulhu schedules a node.

**What to do:** before you upgrade, check that pods which need CPU time on busy nodes have a CPU request. This lists the containers without one:

```bash
kubectl get pods -A -o json | jq -r '.items[] | . as $p | .spec.containers[] | select(.resources.requests.cpu == null) | "\($p.metadata.namespace)/\($p.metadata.name) \(.name)"'
```

There is no setting for the old behavior. If you need it, stay on v3.0.0.

## v3.0.0

### New credentials for the Manager and the Decision Maker

**Who is affected:** everyone. We recommend upgrading soon. Helm users need to check how they pass values. Everyone who runs the services without the chart, or calls the Decision Maker directly, needs to change their configuration.

**What changed:**

- Every installation now has its own keys. The sample keys, mTLS certificates and admin password from earlier releases are no longer accepted.
- The Manager and the scheduler sign their requests to the Decision Maker with their own private keys. `POST /api/v1/auth/token` on the Decision Maker is gone.
- The chart's MongoDB has its own root password and keyfile. The sample ones are replaced during the upgrade, and your data stays.
- The admin account of the Manager can be set with `auth.admin.email` and `auth.admin.password`.

**With Helm:**

1. Upgrade the chart and the images together, with your values file:

   ```bash
   helm upgrade gthulhu <chart> -f my-values.yaml
   ```

   - **Don't use `--reuse-values`.** It keeps the old images, so the chart stops with an error and changes nothing. Use `--reset-then-reuse-values` (Helm 3.14 or newer) instead.
   - If you set image tags yourself, change them to this release. The chart rejects Gthulhu images up to 2.1.0. It can't check images from your own registry or tags such as `latest`.
   - If you use Argo CD or another tool that only renders the chart, [create the Secrets yourself](chart/gthulhu/README.md#credentials) first.

2. If you use mTLS with the certificates from the repository's `chart/gthulhu/certs`, generate your own with `gen-mtls-certs.sh` and pass them in the same upgrade. The services don't start with the old CA.
3. Sign in again. If your admin account still had the sample password, it now has the generated one:

   ```bash
   kubectl get secret gthulhu-manager-auth -o jsonpath='{.data.admin-password}' | base64 -d
   ```

   An admin password that you changed stays as it is.

The MongoDB part has [its own section](#new-credentials-for-mongodb), which also covers going back.

Until the rollout finishes, the Manager can't reach nodes that still run the old version. It sends their strategies again once they are updated. New images with an old chart don't start, because the old chart doesn't provide the keys.

**Without Helm:** generate keys as described in [api/README.md](api/README.md#keys), then change these settings:

| Where | Old | New |
|---|---|---|
| Manager | `key.dm_public_key_pem` | `key.dm_private_key_pem` |
| Manager | `key.rsa_private_key_pem`, `account.admin_password` | same names, but your own values are required |
| Decision Maker | `token.rsa_private_key_pem`, `token.token_duration_hr` | `token.manager_public_key_pem`, `token.scheduler_public_key_pem` |
| Scheduler | `api.public_key_path` | `api.private_key_path` |

**If you call the Decision Maker directly:** use the Manager's API instead. The Manager's own login hasn't changed.

To check that every node runs the new version:

```bash
kubectl get pods -l app=decisionmaker -o jsonpath='{range .items[*]}{.spec.nodeName}{" "}{.spec.containers[*].image}{"\n"}{end}'
```

### New credentials for MongoDB

**Who is affected:** everyone who uses the MongoDB that comes with the chart (`mongodb.enabled`, the default).

**What changed:** the chart generates the root password and the keyfile. The sample values from earlier charts are no longer accepted. When its pod starts, MongoDB now sets the root account to the password in the Secret, so an existing database follows the Secret.

**What to do:**

1. Back up the database, for example with a snapshot of its volume.
2. If your values contain `mongodb.auth.rootPassword: changeme`, remove that line. The chart stops with an error if it is still there. A password of your own stays as it is.
3. If you use `mongodb.auth.existingSecret` and it has the sample password, put your own password in it first.
4. Upgrade as described above, **without `--atomic`** (see "Going back"). MongoDB restarts once. The Manager may restart a few times until the new password is set.
5. Check that MongoDB is ready:

   ```bash
   kubectl rollout status statefulset/gthulhu-mongodb
   ```

   ```bash
   kubectl logs gthulhu-mongodb-0 -c mongo | grep 'MongoDB is set up'
   ```

If other programs use this database, give them the new password:

```bash
kubectl get secret gthulhu-mongodb-auth -o jsonpath='{.data.MONGO_INITDB_ROOT_PASSWORD}' | base64 -d
```

**Going back to 2.x:** earlier charts can't change the password of an existing database, so pass them the current one. This also brings back the old keyfile, so upgrade again soon.

```bash
PASSWORD=$(kubectl get secret gthulhu-mongodb-auth -o jsonpath='{.data.MONGO_INITDB_ROOT_PASSWORD}' | base64 -d)
```

```bash
helm upgrade gthulhu <old chart> -f my-values.yaml --set mongodb.auth.rootPassword="$PASSWORD"
```

**Don't use `helm rollback`,** or `--atomic`, which does the same when an upgrade fails. They restore the old password in the Secret but not in the database, so MongoDB and the Manager don't start. Your data is still there. To recover, upgrade to this release again, then restart the pod if Kubernetes doesn't replace it:

```bash
kubectl delete pod gthulhu-mongodb-0
```

**If you added replica set members yourself:** we haven't tested this upgrade with them. Back up first, and expect downtime while the members restart with the new keyfile.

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
