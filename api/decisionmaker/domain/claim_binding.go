package domain

import "time"

// ClaimBinding is the Decision Maker's copy of one observed DRA allocation
// (manager domain.ClaimDeviceBinding) for a Pod on this node. It describes
// an allocation, not an execution policy.
type ClaimBinding struct {
	ClaimUID        string `json:"claimUID"`
	ClaimGeneration int64  `json:"claimGeneration"`
	ClaimNamespace  string `json:"claimNamespace"`
	ClaimName       string `json:"claimName"`
	PodUID          string `json:"podUID"`
	PodClaimName    string `json:"podClaimName"`
	NodeName        string `json:"nodeName"`
	NodeEligibility string `json:"nodeEligibility"`
	Request         string `json:"request"`
	Driver          string `json:"driver"`
	Pool            string `json:"pool"`
	Device          string `json:"device"`
	NUMANodes       []int  `json:"numaNodes,omitempty"`
	PCIeRoot        string `json:"pcieRoot,omitempty"`
	PCIBusID        string `json:"pciBusID,omitempty"`
}

// ClaimBindingSnapshot is a complete, node-scoped set of bindings pushed by
// the Manager. It replaces the previous snapshot as a whole.
type ClaimBindingSnapshot struct {
	NodeName string `json:"nodeName"`
	// Synced is the Manager claim observer's synced flag. A snapshot from
	// an unsynced observer may be incomplete.
	Synced   bool           `json:"synced"`
	Bindings []ClaimBinding `json:"bindings"`
}

// ClaimBindingState is what consumers on the node see.
type ClaimBindingState struct {
	Snapshot   ClaimBindingSnapshot `json:"snapshot"`
	ReceivedAt time.Time            `json:"receivedAt,omitzero"`
	// Stale is true when no snapshot was received, or the last one is older
	// than the maximum age (the Manager stopped refreshing it).
	Stale bool `json:"stale"`
	// Usable is Snapshot.Synced && !Stale. Consumers must fail closed when
	// it is false (Claim2Core invariant I9).
	Usable bool `json:"usable"`
}

// NodeEligibility values of ClaimBinding.NodeEligibility (whether the Pod's
// node satisfies the allocation's node selector).
const (
	NodeEligible           = "Eligible"
	NodeIneligible         = "Ineligible"
	NodeEligibilityUnknown = "Unknown"
)
