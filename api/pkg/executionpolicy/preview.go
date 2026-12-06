package executionpolicy

import "k8s.io/apimachinery/pkg/types"

// PreviewWorkload is one Pod the Manager selected for a policy. The Manager
// owns Pod metadata (namespace, labels); the Decision Maker on the Pod's
// node adds the node-local inputs (cpuset, NUMA topology, claim bindings).
type PreviewWorkload struct {
	PodUID    types.UID         `json:"podUID"`
	Namespace string            `json:"namespace"`
	Name      string            `json:"name"`
	Labels    map[string]string `json:"labels,omitempty"`
}

// PreviewRequest asks one Decision Maker to compile a policy for the given
// workloads on its node. Previewing has no side effects.
type PreviewRequest struct {
	Policy    DRAExecutionPolicy `json:"policy"`
	Workloads []PreviewWorkload  `json:"workloads"`
}

// SkippedWorkload is a workload for which no plan could be compiled.
type SkippedWorkload struct {
	PodUID types.UID `json:"podUID"`
	Name   string    `json:"name"`
	Reason string    `json:"reason"`
}

// NodePreview is one Decision Maker's answer.
type NodePreview struct {
	Node string `json:"node"`
	// BindingsUsable reports whether the node-local claim bindings were
	// synced and fresh; when false every plan falls back.
	BindingsUsable bool              `json:"bindingsUsable"`
	Plans          []ExecutionPlan   `json:"plans"`
	Skipped        []SkippedWorkload `json:"skipped"`
	Warnings       []string          `json:"warnings,omitempty"`
}

// NodeError reports a node whose Decision Maker could not be asked.
type NodeError struct {
	Node  string `json:"node"`
	Error string `json:"error"`
}

// ClusterPreview aggregates the per-node previews of one policy.
type ClusterPreview struct {
	Policy DRAExecutionPolicy `json:"policy"`
	Nodes  []NodePreview      `json:"nodes"`
	Errors []NodeError        `json:"errors"`
}
