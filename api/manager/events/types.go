package events

import "github.com/Gthulhu/api/manager/domain"

// Event type names sent in the SSE "event:" field.
const (
	EventSnapshot                = "snapshot"
	EventSchedulerStatus         = "scheduler.status"
	EventSchedulerRestarted      = "scheduler.restarted"
	EventSchedulerUnavailable    = "scheduler.unavailable"
	EventSchedulerFallback       = "scheduler.fallback"
	EventDecisionMakerConnection = "decision_maker.connection"
	EventNodeReadiness           = "node.readiness"
	EventRuntimeConfigApplied    = "runtime_config.applied"
	EventRuntimeConfigFailed     = "runtime_config.failed"
	EventResourceChanged         = "resource.changed"
)

// Event severities sent in the JSON envelope.
const (
	SeverityInfo    = "info"
	SeveritySuccess = "success"
	SeverityWarning = "warning"
	SeverityError   = "error"
)

// EventVersion is the schema version included in every event envelope.
const EventVersion = 1

// Resource names used by resource.changed events.
const (
	ResourceStrategies             = "strategies"
	ResourceIntents                = "intents"
	ResourceNodeSchedulingPolicies = "node-scheduling-policies"
	ResourceNodeSchedulingIntents  = "node-scheduling-intents"
	ResourcePodSchedulingMetrics   = "pod-scheduling-metrics"
)

// Envelope is the JSON payload sent in the SSE "data:" field.
type Envelope struct {
	V        int    `json:"v"`
	Time     string `json:"time"`
	Severity string `json:"severity"`
	NodeID   string `json:"nodeId,omitempty"`
	Data     any    `json:"data"`
}

// Event is an internal event before it is wrapped in an envelope and fanned out.
type Event struct {
	Type       string
	Severity   string
	NodeID     string
	Permission domain.PermissionKey
	Data       any
}

// SnapshotData is the payload of a snapshot event. A section is only present
// when the receiving user has the matching read permission.
type SnapshotData struct {
	Nodes     *[]*domain.Node                    `json:"nodes,omitempty"`
	Scheduler *[]domain.RuntimeConfigApplyResult `json:"scheduler,omitempty"`
}

type SchedulerRestartedData struct {
	RestartCount int64  `json:"restartCount"`
	LastError    string `json:"lastError"`
}

type SchedulerUnavailableData struct {
	LastError string `json:"lastError"`
}

type SchedulerFallbackData struct {
	Active bool   `json:"active"`
	Reason string `json:"reason"`
}

type DecisionMakerConnectionData struct {
	Online bool   `json:"online"`
	Error  string `json:"error"`
}

type NodeReadinessData struct {
	Status string `json:"status"`
}

type RuntimeConfigAppliedData struct {
	ConfigVersion string `json:"configVersion"`
}

type RuntimeConfigFailedData struct {
	ConfigVersion string `json:"configVersion"`
	Error         string `json:"error"`
}

type ResourceChangedData struct {
	Resource string `json:"resource"`
}

// ResourcePermission returns the read permission required for a resource.changed event.
func ResourcePermission(resource string) (domain.PermissionKey, bool) {
	switch resource {
	case ResourceStrategies:
		return domain.ScheduleStrategyRead, true
	case ResourceIntents:
		return domain.ScheduleIntentRead, true
	case ResourceNodeSchedulingPolicies:
		return domain.NodeSchedulingPolicyRead, true
	case ResourceNodeSchedulingIntents:
		return domain.NodeSchedulingIntentRead, true
	case ResourcePodSchedulingMetrics:
		return domain.PSMRead, true
	default:
		return "", false
	}
}

// NewResourceChangedEvent builds a resource.changed event. Unknown resources
// are ignored so callers cannot accidentally broadcast an unfiltered event.
func NewResourceChangedEvent(resource string) (Event, bool) {
	permission, ok := ResourcePermission(resource)
	if !ok {
		return Event{}, false
	}
	return Event{
		Type:       EventResourceChanged,
		Severity:   SeverityInfo,
		Permission: permission,
		Data:       ResourceChangedData{Resource: resource},
	}, true
}

func NewRuntimeConfigAppliedEvent(nodeID, configVersion string) Event {
	return Event{
		Type:       EventRuntimeConfigApplied,
		Severity:   SeverityInfo,
		NodeID:     nodeID,
		Permission: domain.SchedulerConfigRead,
		Data:       RuntimeConfigAppliedData{ConfigVersion: configVersion},
	}
}

func NewRuntimeConfigFailedEvent(nodeID, configVersion, errMsg string) Event {
	return Event{
		Type:       EventRuntimeConfigFailed,
		Severity:   SeverityError,
		NodeID:     nodeID,
		Permission: domain.SchedulerConfigRead,
		Data:       RuntimeConfigFailedData{ConfigVersion: configVersion, Error: errMsg},
	}
}
