package events

import (
	"testing"

	"github.com/Gthulhu/api/manager/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func boolPtr(b bool) *bool { return &b }

func strPtr(s string) *string { return &s }

func schedulerObservation(nodeID string, result domain.RuntimeConfigApplyResult) SchedulerObservation {
	result.NodeID = nodeID
	online := true
	return SchedulerObservation{Result: result, DMOnline: &online}
}

func eventsOfType(events []Event, eventType string) []Event {
	out := make([]Event, 0)
	for _, event := range events {
		if event.Type == eventType {
			out = append(out, event)
		}
	}
	return out
}

func TestTrackerBaselineAndUnchangedPollsProduceNoEvents(t *testing.T) {
	tracker := NewTracker()
	node := &domain.Node{Name: "node-a", Status: "Ready"}
	result := domain.RuntimeConfigApplyResult{
		NodeID:              "node-a",
		Success:             true,
		RestartCount:        4,
		LastError:           "old error",
		ForcedEEVDFFallback: boolPtr(true),
	}
	poll := PollData{
		Nodes:          []*domain.Node{node},
		NodesKnown:     true,
		Scheduler:      []SchedulerObservation{schedulerObservation("node-a", result)},
		SchedulerKnown: true,
	}
	assert.Empty(t, tracker.Update(observationsFromPollData(poll)))
	assert.Empty(t, tracker.Update(observationsFromPollData(poll)))
}

func TestTrackerRestartChangeEmitsOneEventWithLatestCount(t *testing.T) {
	tracker := NewTracker()
	base := domain.RuntimeConfigApplyResult{NodeID: "node-a", Success: true, RestartCount: 2}
	tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{schedulerObservation("node-a", base)},
		SchedulerKnown: true,
	}))

	changed := base
	changed.RestartCount = 9
	changed.LastError = "scheduler child exited unexpectedly (exit status 1), retry in 8s"
	events := tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{schedulerObservation("node-a", changed)},
		SchedulerKnown: true,
	}))
	require.Len(t, eventsOfType(events, EventSchedulerStatus), 1)
	restarted := eventsOfType(events, EventSchedulerRestarted)
	require.Len(t, restarted, 1)
	assert.Equal(t, SeverityWarning, restarted[0].Severity)
	assert.Equal(t, domain.SchedulerConfigRead, restarted[0].Permission)
	data, ok := restarted[0].Data.(SchedulerRestartedData)
	require.True(t, ok)
	assert.Equal(t, int64(9), data.RestartCount)
	assert.Equal(t, changed.LastError, data.LastError)

	// Same count/status next poll is silent.
	assert.Empty(t, tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{schedulerObservation("node-a", changed)},
		SchedulerKnown: true,
	})))
}

func TestTrackerSchedulerUnavailableOnTransitionOnly(t *testing.T) {
	tracker := NewTracker()
	base := domain.RuntimeConfigApplyResult{NodeID: "node-a", Success: true}
	tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{schedulerObservation("node-a", base)},
		SchedulerKnown: true,
	}))

	unavailable := base
	unavailable.Success = false
	unavailable.Error = "sched_ext is unsupported on this kernel"
	unavailable.LastError = "sched_ext is unsupported on this kernel"
	events := tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{schedulerObservation("node-a", unavailable)},
		SchedulerKnown: true,
	}))
	require.Len(t, eventsOfType(events, EventSchedulerUnavailable), 1)
	data := eventsOfType(events, EventSchedulerUnavailable)[0].Data.(SchedulerUnavailableData)
	assert.Equal(t, unavailable.LastError, data.LastError)

	// Same unavailable state is not emitted again.
	assert.Empty(t, tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{schedulerObservation("node-a", unavailable)},
		SchedulerKnown: true,
	})))
}

func TestTrackerFallbackTransitionsAndAbsentField(t *testing.T) {
	tracker := NewTracker()
	base := domain.RuntimeConfigApplyResult{NodeID: "node-a", Success: true}
	tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{schedulerObservation("node-a", base)},
		SchedulerKnown: true,
	}))

	// Absent remains unknown and never emits.
	absent := base
	assert.Empty(t, tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{schedulerObservation("node-a", absent)},
		SchedulerKnown: true,
	})))

	active := base
	active.ForcedEEVDFFallback = boolPtr(true)
	active.LastError = "could not verify withdrawal"
	events := tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{schedulerObservation("node-a", active)},
		SchedulerKnown: true,
	}))
	fallbackEvents := eventsOfType(events, EventSchedulerFallback)
	require.Len(t, fallbackEvents, 1)
	assert.Equal(t, SeverityError, fallbackEvents[0].Severity)
	data := fallbackEvents[0].Data.(SchedulerFallbackData)
	assert.True(t, data.Active)
	assert.Equal(t, active.LastError, data.Reason)

	// Absent field must not reset the remembered true value or emit.
	events = tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{schedulerObservation("node-a", base)},
		SchedulerKnown: true,
	}))
	assert.Empty(t, eventsOfType(events, EventSchedulerFallback))
	// Explicit true again is unchanged.
	activeChanged := active
	activeChanged.LastError = "still falling back"
	events = tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{schedulerObservation("node-a", activeChanged)},
		SchedulerKnown: true,
	}))
	assert.Empty(t, eventsOfType(events, EventSchedulerFallback))

	cleared := base
	cleared.ForcedEEVDFFallback = boolPtr(false)
	events = tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{schedulerObservation("node-a", cleared)},
		SchedulerKnown: true,
	}))
	fallbackEvents = eventsOfType(events, EventSchedulerFallback)
	require.Len(t, fallbackEvents, 1)
	assert.Equal(t, SeveritySuccess, fallbackEvents[0].Severity)
	assert.False(t, fallbackEvents[0].Data.(SchedulerFallbackData).Active)
}

func TestTrackerFallbackBaselineDoesNotEmit(t *testing.T) {
	tracker := NewTracker()
	base := domain.RuntimeConfigApplyResult{
		NodeID:              "node-a",
		Success:             true,
		ForcedEEVDFFallback: boolPtr(true),
		LastError:           "fallback",
	}
	assert.Empty(t, tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{schedulerObservation("node-a", base)},
		SchedulerKnown: true,
	})))
}

func TestTrackerDecisionMakerConnectionTransitions(t *testing.T) {
	tracker := NewTracker()
	base := domain.RuntimeConfigApplyResult{NodeID: "node-a", Success: true}
	online := true
	tracker.Update(observationsFromPollData(PollData{
		Scheduler: []SchedulerObservation{{
			Result:   base,
			DMOnline: &online,
		}},
		SchedulerKnown: true,
	}))

	offline := false
	events := tracker.Update(observationsFromPollData(PollData{
		Scheduler: []SchedulerObservation{{
			Result:   base,
			DMOnline: &offline,
			DMError:  "decision maker is offline",
		}},
		SchedulerKnown: true,
	}))
	connectionEvents := eventsOfType(events, EventDecisionMakerConnection)
	require.Len(t, connectionEvents, 1)
	assert.Equal(t, SeverityWarning, connectionEvents[0].Severity)
	data := connectionEvents[0].Data.(DecisionMakerConnectionData)
	assert.False(t, data.Online)
	assert.Equal(t, "decision maker is offline", data.Error)

	// Unknown DM state (nil) does not emit or reset.
	assert.Empty(t, tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{{Result: base}},
		SchedulerKnown: true,
	})))

	events = tracker.Update(observationsFromPollData(PollData{
		Scheduler: []SchedulerObservation{{
			Result:   base,
			DMOnline: &online,
		}},
		SchedulerKnown: true,
	}))
	connectionEvents = eventsOfType(events, EventDecisionMakerConnection)
	require.Len(t, connectionEvents, 1)
	assert.Equal(t, SeveritySuccess, connectionEvents[0].Severity)
	assert.True(t, connectionEvents[0].Data.(DecisionMakerConnectionData).Online)
}

func TestTrackerNodeReadinessTransitions(t *testing.T) {
	tracker := NewTracker()
	tracker.Update([]NodeObservation{{NodeID: "node-a", NodeStatus: strPtr("Ready")}})
	assert.Empty(t, tracker.Update([]NodeObservation{{NodeID: "node-a", NodeStatus: strPtr("Ready")}}))

	events := tracker.Update([]NodeObservation{{NodeID: "node-a", NodeStatus: strPtr("NotReady")}})
	readiness := eventsOfType(events, EventNodeReadiness)
	require.Len(t, readiness, 1)
	assert.Equal(t, SeverityWarning, readiness[0].Severity)
	assert.Equal(t, domain.PodPIDMappingRead, readiness[0].Permission)
	assert.Equal(t, "NotReady", readiness[0].Data.(NodeReadinessData).Status)

	events = tracker.Update([]NodeObservation{{NodeID: "node-a", NodeStatus: strPtr("Ready")}})
	readiness = eventsOfType(events, EventNodeReadiness)
	require.Len(t, readiness, 1)
	assert.Equal(t, SeveritySuccess, readiness[0].Severity)
	assert.Equal(t, "Ready", readiness[0].Data.(NodeReadinessData).Status)
}

func TestTrackerNewNodeAfterPollerStartedBaselinesSilently(t *testing.T) {
	tracker := NewTracker()
	tracker.Update([]NodeObservation{{NodeID: "node-a", NodeStatus: strPtr("Ready")}})

	// A node first seen later starts from a baseline: no restart, fallback,
	// unavailability, DM or readiness toasts.
	result := domain.RuntimeConfigApplyResult{
		NodeID:              "node-b",
		Success:             false,
		Error:               "sched_ext is unavailable",
		LastError:           "sched_ext is unavailable",
		RestartCount:        7,
		ForcedEEVDFFallback: boolPtr(true),
	}
	offline := false
	events := tracker.Update([]NodeObservation{{
		NodeID:     "node-b",
		Scheduler:  &result,
		DMOnline:   &offline,
		DMError:    "offline",
		NodeStatus: strPtr("NotReady"),
	}})
	assert.Empty(t, events)
}

func TestTrackerSchedulerStatusCarriesFullResult(t *testing.T) {
	tracker := NewTracker()
	base := domain.RuntimeConfigApplyResult{NodeID: "node-a", Success: true, ConfigVersion: "v1"}
	tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{schedulerObservation("node-a", base)},
		SchedulerKnown: true,
	}))
	updated := base
	updated.ConfigVersion = "v2"
	events := tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{schedulerObservation("node-a", updated)},
		SchedulerKnown: true,
	}))
	statuses := eventsOfType(events, EventSchedulerStatus)
	require.Len(t, statuses, 1)
	assert.Equal(t, SeverityInfo, statuses[0].Severity)
	assert.Equal(t, updated, statuses[0].Data)
}

func TestPollDataSnapshotForHonorsPermissions(t *testing.T) {
	data := PollData{
		Nodes:          []*domain.Node{{Name: "node-a", Status: "Ready"}},
		NodesKnown:     true,
		Scheduler:      []SchedulerObservation{schedulerObservation("node-a", domain.RuntimeConfigApplyResult{NodeID: "node-a", Success: true})},
		SchedulerKnown: true,
	}

	admin := data.SnapshotFor(map[domain.PermissionKey]bool{
		domain.PodPIDMappingRead:   true,
		domain.SchedulerConfigRead: true,
	})
	require.NotNil(t, admin.Nodes)
	require.NotNil(t, admin.Scheduler)
	assert.Len(t, *admin.Nodes, 1)
	assert.Len(t, *admin.Scheduler, 1)

	nodeOnly := data.SnapshotFor(map[domain.PermissionKey]bool{domain.PodPIDMappingRead: true})
	require.NotNil(t, nodeOnly.Nodes)
	assert.Nil(t, nodeOnly.Scheduler)

	schedulerOnly := data.SnapshotFor(map[domain.PermissionKey]bool{domain.SchedulerConfigRead: true})
	assert.Nil(t, schedulerOnly.Nodes)
	require.NotNil(t, schedulerOnly.Scheduler)

	none := data.SnapshotFor(nil)
	assert.Nil(t, none.Nodes)
	assert.Nil(t, none.Scheduler)
}

func TestResourcePermissionMapping(t *testing.T) {
	cases := map[string]domain.PermissionKey{
		ResourceStrategies:             domain.ScheduleStrategyRead,
		ResourceIntents:                domain.ScheduleIntentRead,
		ResourceNodeSchedulingPolicies: domain.NodeSchedulingPolicyRead,
		ResourceNodeSchedulingIntents:  domain.NodeSchedulingIntentRead,
		ResourcePodSchedulingMetrics:   domain.PSMRead,
	}
	for resource, expected := range cases {
		event, ok := NewResourceChangedEvent(resource)
		require.True(t, ok, resource)
		assert.Equal(t, EventResourceChanged, event.Type)
		assert.Equal(t, expected, event.Permission)
		assert.Equal(t, ResourceChangedData{Resource: resource}, event.Data)
	}
	_, ok := NewResourceChangedEvent("unknown")
	assert.False(t, ok)
}

func TestTrackerPreservesRestartBaselineAcrossFailedStatusQueries(t *testing.T) {
	tracker := NewTracker()
	online := true
	offline := false
	base := domain.RuntimeConfigApplyResult{NodeID: "node-a", Success: true, RestartCount: 4}
	tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{{Result: base, DMOnline: &online}},
		SchedulerKnown: true,
	}))

	synthetic := domain.RuntimeConfigApplyResult{
		NodeID:  "node-a",
		Host:    "10.0.0.1",
		Success: false,
		Error:   "decision maker is offline",
	}
	events := tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{{Result: synthetic, DMOnline: &offline, DMError: "decision maker is offline"}},
		SchedulerKnown: true,
	}))
	require.Len(t, eventsOfType(events, EventSchedulerStatus), 1)
	require.Len(t, eventsOfType(events, EventDecisionMakerConnection), 1)
	assert.Empty(t, eventsOfType(events, EventSchedulerRestarted))
	assert.Empty(t, eventsOfType(events, EventSchedulerUnavailable))

	// Reconnection with the unchanged real count must not be a false restart,
	// but the full status update is still published.
	events = tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{{Result: base, DMOnline: &online}},
		SchedulerKnown: true,
	}))
	require.Len(t, eventsOfType(events, EventSchedulerStatus), 1)
	require.Len(t, eventsOfType(events, EventDecisionMakerConnection), 1)
	assert.Empty(t, eventsOfType(events, EventSchedulerRestarted))
	assert.Empty(t, eventsOfType(events, EventSchedulerUnavailable))

	// A genuine restart after recovery is still detected against the preserved
	// baseline.
	restarted := base
	restarted.RestartCount = 5
	events = tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{{Result: restarted, DMOnline: &online}},
		SchedulerKnown: true,
	}))
	restarts := eventsOfType(events, EventSchedulerRestarted)
	require.Len(t, restarts, 1)
	assert.Equal(t, int64(5), restarts[0].Data.(SchedulerRestartedData).RestartCount)
}

func TestTrackerPreservesUnavailableBaselineAcrossFailedStatusQueries(t *testing.T) {
	tracker := NewTracker()
	online := true
	offline := false
	available := domain.RuntimeConfigApplyResult{NodeID: "node-a", Success: true}
	tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{{Result: available, DMOnline: &online}},
		SchedulerKnown: true,
	}))

	synthetic := domain.RuntimeConfigApplyResult{
		NodeID:  "node-a",
		Success: false,
		Error:   "decision maker is offline",
	}
	events := tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{{Result: synthetic, DMOnline: &offline, DMError: "decision maker is offline"}},
		SchedulerKnown: true,
	}))
	assert.Empty(t, eventsOfType(events, EventSchedulerUnavailable))

	events = tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{{Result: available, DMOnline: &online}},
		SchedulerKnown: true,
	}))
	assert.Empty(t, eventsOfType(events, EventSchedulerUnavailable))

	// A real unavailability transition after recovery still emits once.
	unavailable := available
	unavailable.Success = false
	unavailable.Error = "sched_ext is unsupported on this kernel"
	unavailable.LastError = "sched_ext is unsupported on this kernel"
	events = tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{{Result: unavailable, DMOnline: &online}},
		SchedulerKnown: true,
	}))
	require.Len(t, eventsOfType(events, EventSchedulerUnavailable), 1)
}

func TestTrackerFailedStatusQueryWithoutBaselineDoesNotEmitOnRecovery(t *testing.T) {
	tracker := NewTracker()
	online := true
	offline := false
	synthetic := domain.RuntimeConfigApplyResult{
		NodeID:  "node-a",
		Success: false,
		Error:   "decision maker is offline",
	}
	assert.Empty(t, tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{{Result: synthetic, DMOnline: &offline}},
		SchedulerKnown: true,
	})))

	real := domain.RuntimeConfigApplyResult{
		NodeID:              "node-a",
		Success:             false,
		Error:               "sched_ext is unavailable",
		LastError:           "sched_ext is unavailable",
		RestartCount:        7,
		ForcedEEVDFFallback: boolPtr(true),
	}
	events := tracker.Update(observationsFromPollData(PollData{
		Scheduler:      []SchedulerObservation{{Result: real, DMOnline: &online}},
		SchedulerKnown: true,
	}))
	require.Len(t, eventsOfType(events, EventSchedulerStatus), 1)
	assert.Empty(t, eventsOfType(events, EventSchedulerRestarted))
	assert.Empty(t, eventsOfType(events, EventSchedulerUnavailable))
	assert.Empty(t, eventsOfType(events, EventSchedulerFallback))
}

func TestTrackerExplicitStatusFailedFlagPreservesBaseline(t *testing.T) {
	tracker := NewTracker()
	online := true
	base := domain.RuntimeConfigApplyResult{NodeID: "node-a", Success: true, RestartCount: 3}
	tracker.Update([]NodeObservation{{NodeID: "node-a", Scheduler: &base, DMOnline: &online}})

	synthetic := domain.RuntimeConfigApplyResult{NodeID: "node-a", Success: false, Error: "status query failed"}
	events := tracker.Update([]NodeObservation{{
		NodeID:       "node-a",
		Scheduler:    &synthetic,
		DMOnline:     &online,
		StatusFailed: true,
		DMError:      "status query failed",
	}})
	assert.Empty(t, eventsOfType(events, EventSchedulerRestarted))
	assert.Empty(t, eventsOfType(events, EventSchedulerUnavailable))

	events = tracker.Update([]NodeObservation{{NodeID: "node-a", Scheduler: &base, DMOnline: &online}})
	assert.Empty(t, eventsOfType(events, EventSchedulerRestarted))
}
