# Upgrading Gthulhu

Steps for releases that need action from users. `scripts/release.sh notes` puts a version's section at the top of its release notes.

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
