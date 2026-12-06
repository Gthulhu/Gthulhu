package domain

import "k8s.io/apimachinery/pkg/types"

// ClaimDeviceBinding describes an observed allocation, not an execution policy.
// Device identity comes exclusively from ResourceClaim.status.allocation.
type ClaimDeviceBinding struct {
	ClaimUID        types.UID
	ClaimGeneration int64
	ClaimNamespace  string
	ClaimName       string
	PodUID          types.UID
	// PodClaimName is the Pod-local reference name (pod.spec.resourceClaims[].name)
	// through which the Pod uses the claim.
	PodClaimName string
	NodeName     string
	// NodeEligibility says whether NodeName satisfies the claim's
	// status.allocation.nodeSelector.
	NodeEligibility NodeEligibility
	Request         string
	Driver          string
	Pool            string
	Device          string
	NUMANodes       []int
	PCIeRoot        string
	PCIBusID        string

	// Empty provenance means topology has not been resolved.
	ResourceSliceUID        types.UID
	ResourceSliceGeneration int64
	PoolGeneration          int64
}

// NodeEligibility is the result of checking a Pod's node against the
// allocation's node selector.
type NodeEligibility string

const (
	// NodeEligible: the allocation has no node selector, or the node
	// satisfies it.
	NodeEligible NodeEligibility = "Eligible"
	// NodeIneligible: the node does not satisfy the allocation's node
	// selector; the allocation cannot be used by this Pod on this node.
	NodeIneligible NodeEligibility = "Ineligible"
	// NodeEligibilityUnknown: the node object is not (yet) observed.
	NodeEligibilityUnknown NodeEligibility = "Unknown"
)

// ClaimBindingReader is deliberately separate from scheduling operations.
type ClaimBindingReader interface {
	// QueryClaimDeviceBindings returns a detached, deterministically ordered
	// snapshot and whether the initial Pod/ResourceClaim lists have synced.
	// An empty podUID selects all pods. This method never calls Kubernetes.
	QueryClaimDeviceBindings(podUID types.UID) ([]ClaimDeviceBinding, bool)
}
