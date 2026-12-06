package executionpolicy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// PolicyWorkloads is one policy with the Pods it selects on a node.
type PolicyWorkloads struct {
	Policy    DRAExecutionPolicy `json:"policy"`
	Workloads []PreviewWorkload  `json:"workloads"`
}

// NodePolicySet is the complete set of DRAExecutionPolicies that apply to
// Pods on one node, pushed by the Manager. It replaces the previous set.
type NodePolicySet struct {
	NodeName string            `json:"nodeName"`
	Policies []PolicyWorkloads `json:"policies"`
	// ApprovedPlans are plan fingerprints the Manager has served through
	// preview for this node. They let a restarted Decision Maker honor
	// requirePreview for plans that were already previewed.
	ApprovedPlans []string `json:"approvedPlans,omitempty"`
}

// Fingerprint identifies the decision content of a plan: policy and
// generation, Pod, allocation provenance, execution domain, roles and state.
// It leaves out compile time, boost expiry and task assignments (threads
// come and go), so a plan approved through preview keeps its fingerprint
// when it is recompiled from the same inputs.
func (p *ExecutionPlan) Fingerprint() string {
	type role struct {
		Name, RegisteredRole string
		Class                ExecutionClass
		Priority             int
		TimeSliceNs          int64
		PreferredCPUs        []int
	}
	content := struct {
		Namespace, Name string
		Generation      int64
		PodUID          string
		Node            string
		State           PlanState
		Claims          []ClaimProvenance
		Domain          ExecutionDomain
		Roles           []role
	}{p.PolicyNamespace, p.PolicyName, p.PolicyGeneration, string(p.PodUID), p.NodeName, p.State, p.Claims, p.Domain, nil}
	for _, r := range p.Roles {
		content.Roles = append(content.Roles, role{r.Name, r.RegisteredRole, r.ExecutionClass, r.Priority, r.TimeSliceNs, r.PreferredCPUs})
	}
	data, _ := json.Marshal(content)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
