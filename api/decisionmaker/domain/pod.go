package domain

import "time"

// PodProcess represents a process information within a pod
type PodProcess struct {
	PID         int    `json:"pid"`
	Command     string `json:"command"`
	PPID        int    `json:"ppid,omitempty"`
	ContainerID string `json:"container_id,omitempty"`
	// StartTime is /proc/<pid>/stat field 22 (clock ticks since boot). With
	// PID it identifies one task instance across PID reuse.
	StartTime uint64 `json:"start_time,omitempty"`
}

// PodInfo represents pod information with associated processes
type PodInfo struct {
	PodUID    string       `json:"pod_uid"`
	PodID     string       `json:"pod_id,omitempty"`
	Processes []PodProcess `json:"processes"`
}

type Intent struct {
	IntentID      string            `json:"intentID,omitempty"`
	PodName       string            `json:"podName,omitempty"`
	PodID         string            `json:"podID,omitempty"`
	NodeID        string            `json:"nodeID,omitempty"`
	K8sNamespace  string            `json:"k8sNamespace,omitempty"`
	CommandRegex  string            `json:"commandRegex,omitempty"`
	Priority      int               `json:"priority,omitempty"`
	ExecutionTime int64             `json:"executionTime,omitempty"`
	PodLabels     map[string]string `json:"podLabels,omitempty"`
}

type SchedulingIntents struct {
	Priority        int              `json:"priority"`                // Priority level (1..9 preemptive, 10..20 decreasing vtime discount, lower positive value is stronger; 0 = none)
	ExecutionTime   uint64           `json:"execution_time"`          // Time slice for this process in nanoseconds
	PID             int              `json:"pid,omitempty"`           // Linux task ID (TID); named PID for wire compatibility
	Selectors       []LabelSelector  `json:"selectors,omitempty"`     // Label selectors to match pods
	CommandRegex    string           `json:"command_regex,omitempty"` // Regex to match process command
	NodePolicyMatch *NodePolicyMatch `json:"nodePolicyMatch,omitempty"`
	// StartTime is the start time (/proc/<tid>/stat field 22) of the task
	// PID resolved to. The scheduler applies the strategy only while the
	// TID still has this start time, so a reused TID never inherits it.
	// Zero means unknown.
	StartTime uint64 `json:"startTime,omitempty"`
	// ExecutionPlanMatch is the provenance of a strategy derived from a
	// DRAExecutionPolicy plan (Claim2Core Phase 4).
	ExecutionPlanMatch *ExecutionPlanMatch `json:"executionPlanMatch,omitempty"`
}

// ExecutionPlanMatch explains which plan, role and allocation produced a
// strategy, so the scheduler can log it with its readback.
type ExecutionPlanMatch struct {
	PolicyNamespace  string `json:"policyNamespace"`
	PolicyName       string `json:"policyName"`
	PolicyGeneration int64  `json:"policyGeneration"`
	PodUID           string `json:"podUID"`
	Role             string `json:"role"`
	ExecutionClass   string `json:"executionClass"`
	Adapter          string `json:"adapter"`
	Reason           string `json:"reason"`
	// Claims lists "<claimUID>@<generation>:<driver>/<pool>/<device>".
	Claims         []string   `json:"claims"`
	BoostExpiresAt *time.Time `json:"boostExpiresAt,omitempty"`
	// ControllerRule and ControllerClamped record the Phase 6 runtime
	// controller decision that produced the effective priority/slice.
	ControllerRule    string `json:"controllerRule,omitempty"`
	ControllerClamped bool   `json:"controllerClamped,omitempty"`
}

type LabelSelector struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// StrategyRemoval explains why a plan-derived strategy that was published
// before is no longer published. The scheduler uses it as the removal reason
// and to measure the time from release to verified removal.
type StrategyRemoval struct {
	PID        int       `json:"pid"`
	StartTime  uint64    `json:"startTime,omitempty"`
	Reason     string    `json:"reason"`
	Detail     string    `json:"detail,omitempty"`
	ReleasedAt time.Time `json:"releasedAt"`
	// RecordedAt is when the Decision Maker recorded the withdrawal; the
	// record is retained relative to it (ReleasedAt can be much earlier,
	// e.g. an expiry noticed after a polling gap).
	RecordedAt time.Time           `json:"recordedAt"`
	Match      *ExecutionPlanMatch `json:"executionPlanMatch,omitempty"`
}

// Removal reasons for plan-derived strategies.
const (
	RemovalClaimReleased = "claim_released"
	RemovalPodDeleted    = "pod_deleted"
	RemovalPolicyDeleted = "policy_deleted"
	RemovalPlanFallback  = "plan_fallback"
	// RemovalBindingsUnusable: the claim bindings are not synced or stale,
	// so every plan on the node fails closed.
	RemovalBindingsUnusable  = "bindings_unusable"
	RemovalAwaitingPreview   = "awaiting_preview"
	RemovalBoostExpired      = "boost_expired"
	RemovalTaskUnassigned    = "task_unassigned"
	RemovalControllerDeboost = "controller_deboost"
)
