package events

import (
	"reflect"
	"sort"
	"strings"

	"github.com/Gthulhu/api/manager/domain"
)

// SchedulerObservation is one node's runtime-config status plus what the
// poller learned about the Decision Maker connection itself.
type SchedulerObservation struct {
	Result   domain.RuntimeConfigApplyResult
	DMOnline *bool
	DMError  string
	// StatusFailed marks a synthetic result produced when the node's runtime
	// status query failed. It must not reset the last-known scheduler baseline.
	StatusFailed bool
}

// PollData is the result of one poll. A section is marked known only when the
// corresponding query succeeded; unknown sections are not diffed.
type PollData struct {
	Nodes          []*domain.Node
	NodesKnown     bool
	Scheduler      []SchedulerObservation
	SchedulerKnown bool
}

// SnapshotFor filters the current poll data to the sections a user may read.
func (d PollData) SnapshotFor(permissions map[domain.PermissionKey]bool) SnapshotData {
	var out SnapshotData
	if permissions[domain.PodPIDMappingRead] {
		nodes := make([]*domain.Node, 0, len(d.Nodes))
		if d.NodesKnown {
			nodes = append(nodes, d.Nodes...)
		}
		out.Nodes = &nodes
	}
	if permissions[domain.SchedulerConfigRead] {
		scheduler := make([]domain.RuntimeConfigApplyResult, 0, len(d.Scheduler))
		if d.SchedulerKnown {
			for _, observation := range d.Scheduler {
				scheduler = append(scheduler, observation.Result)
			}
		}
		out.Scheduler = &scheduler
	}
	return out
}

// NodeObservation combines all state observed for one node in a poll.
type NodeObservation struct {
	NodeID       string
	Scheduler    *domain.RuntimeConfigApplyResult
	DMOnline     *bool
	DMError      string
	StatusFailed bool
	NodeStatus   *string
}

type nodeState struct {
	hasResult bool
	result    domain.RuntimeConfigApplyResult

	unavailable             bool
	schedulerBaselineKnown  bool
	schedulerBaselineResult domain.RuntimeConfigApplyResult
	fallbackKnown           bool
	fallbackValue           bool

	dmKnown  bool
	dmOnline bool

	readinessKnown bool
	readiness      string
}

// Tracker diffs per-node observations between polls. Nodes (and fields) seen
// for the first time only establish a baseline so reconnects and newly added
// nodes never produce a burst of historical toasts.
type Tracker struct {
	nodes map[string]*nodeState
}

func NewTracker() *Tracker {
	return &Tracker{nodes: map[string]*nodeState{}}
}

// Update applies observations and returns events for state changes. The input
// order does not affect the output; events are emitted in node ID order.
func (t *Tracker) Update(observations []NodeObservation) []Event {
	if t.nodes == nil {
		t.nodes = map[string]*nodeState{}
	}
	// Merge duplicate node observations (for example a node list and a
	// scheduler status entry for the same node) into a single observation.
	merged := make(map[string]*NodeObservation, len(observations))
	for _, obs := range observations {
		if obs.NodeID == "" {
			continue
		}
		existing := merged[obs.NodeID]
		if existing == nil {
			copyObs := obs
			merged[obs.NodeID] = &copyObs
			continue
		}
		if obs.Scheduler != nil {
			existing.Scheduler = obs.Scheduler
			existing.StatusFailed = obs.StatusFailed
		} else if obs.StatusFailed {
			existing.StatusFailed = true
		}
		if obs.DMOnline != nil {
			existing.DMOnline = obs.DMOnline
			existing.DMError = obs.DMError
		}
		if obs.NodeStatus != nil {
			existing.NodeStatus = obs.NodeStatus
		}
	}

	ids := make([]string, 0, len(merged))
	for id := range merged {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	events := make([]Event, 0)
	for _, id := range ids {
		obs := merged[id]
		state := t.nodes[id]
		if state == nil {
			state = &nodeState{}
			t.nodes[id] = state
			t.baseline(state, obs)
			continue
		}
		events = append(events, t.updateNode(state, obs)...)
	}
	return events
}

func (t *Tracker) baseline(state *nodeState, obs *NodeObservation) {
	if obs.Scheduler != nil {
		result := *obs.Scheduler
		state.hasResult = true
		state.result = result
		if !statusQueryFailed(obs) {
			state.schedulerBaselineKnown = true
			state.schedulerBaselineResult = result
			state.unavailable = isSchedulerUnavailable(result)
			if result.ForcedEEVDFFallback != nil {
				state.fallbackKnown = true
				state.fallbackValue = *result.ForcedEEVDFFallback
			}
		}
	}
	if obs.DMOnline != nil {
		state.dmKnown = true
		state.dmOnline = *obs.DMOnline
	}
	if obs.NodeStatus != nil {
		state.readinessKnown = true
		state.readiness = *obs.NodeStatus
	}
}

func (t *Tracker) updateNode(state *nodeState, obs *NodeObservation) []Event {
	events := make([]Event, 0)

	if obs.Scheduler != nil {
		result := *obs.Scheduler
		failed := statusQueryFailed(obs)
		if !state.hasResult {
			state.hasResult = true
			state.result = result
			if !failed {
				state.schedulerBaselineKnown = true
				state.schedulerBaselineResult = result
				state.unavailable = isSchedulerUnavailable(result)
				if result.ForcedEEVDFFallback != nil {
					state.fallbackKnown = true
					state.fallbackValue = *result.ForcedEEVDFFallback
				}
			}
		} else {
			previous := state.result
			changed := schedulerResultChanged(previous, result)
			if changed {
				events = append(events, Event{
					Type:       EventSchedulerStatus,
					Severity:   SeverityInfo,
					NodeID:     obs.NodeID,
					Permission: domain.SchedulerConfigRead,
					Data:       result,
				})
			}
			// A failed status query yields a synthetic result (zero restart
			// count and no scheduler error). Publish its full status, but keep
			// the last-known scheduler baselines so recovery does not report a
			// false restart or unavailability transition.
			if !failed {
				if !state.schedulerBaselineKnown {
					state.schedulerBaselineKnown = true
					state.schedulerBaselineResult = result
					state.unavailable = isSchedulerUnavailable(result)
					if result.ForcedEEVDFFallback != nil {
						state.fallbackKnown = true
						state.fallbackValue = *result.ForcedEEVDFFallback
					}
				} else {
					restarted := result.RestartCount > state.schedulerBaselineResult.RestartCount
					newlyUnavailable := !state.unavailable && isSchedulerUnavailable(result)

					if restarted {
						events = append(events, Event{
							Type:       EventSchedulerRestarted,
							Severity:   SeverityWarning,
							NodeID:     obs.NodeID,
							Permission: domain.SchedulerConfigRead,
							Data: SchedulerRestartedData{
								RestartCount: result.RestartCount,
								LastError:    result.LastError,
							},
						})
					}
					if newlyUnavailable {
						lastError := result.LastError
						if lastError == "" {
							lastError = result.Error
						}
						events = append(events, Event{
							Type:       EventSchedulerUnavailable,
							Severity:   SeverityError,
							NodeID:     obs.NodeID,
							Permission: domain.SchedulerConfigRead,
							Data:       SchedulerUnavailableData{LastError: lastError},
						})
					}
					state.unavailable = isSchedulerUnavailable(result)
					state.schedulerBaselineResult = result

					if result.ForcedEEVDFFallback != nil {
						active := *result.ForcedEEVDFFallback
						emitFallback := false
						if !state.fallbackKnown {
							state.fallbackKnown = true
							state.fallbackValue = active
							// The value was previously unknown. Entering fallback is a
							// problem and should be announced; an explicit false just
							// establishes the baseline.
							emitFallback = active
						} else if active != state.fallbackValue {
							emitFallback = true
							state.fallbackValue = active
						}
						if emitFallback {
							reason := result.LastError
							if reason == "" {
								reason = result.Error
							}
							severity := SeveritySuccess
							if active {
								severity = SeverityError
							}
							events = append(events, Event{
								Type:       EventSchedulerFallback,
								Severity:   severity,
								NodeID:     obs.NodeID,
								Permission: domain.SchedulerConfigRead,
								Data:       SchedulerFallbackData{Active: active, Reason: reason},
							})
						}
					}
					// An absent forcedEEVDFFallback means unknown: leave the
					// remembered value untouched and emit nothing.
				}
			}
			state.result = result
		}
	}

	if obs.DMOnline != nil {
		online := *obs.DMOnline
		if !state.dmKnown {
			state.dmKnown = true
			state.dmOnline = online
		} else if online != state.dmOnline {
			severity := SeveritySuccess
			errMsg := ""
			if !online {
				severity = SeverityWarning
				errMsg = obs.DMError
			}
			events = append(events, Event{
				Type:       EventDecisionMakerConnection,
				Severity:   severity,
				NodeID:     obs.NodeID,
				Permission: domain.SchedulerConfigRead,
				Data:       DecisionMakerConnectionData{Online: online, Error: errMsg},
			})
			state.dmOnline = online
		}
	}

	if obs.NodeStatus != nil {
		status := *obs.NodeStatus
		if !state.readinessKnown {
			state.readinessKnown = true
			state.readiness = status
		} else if status != state.readiness {
			severity := SeverityWarning
			if status == "Ready" {
				severity = SeveritySuccess
			}
			events = append(events, Event{
				Type:       EventNodeReadiness,
				Severity:   severity,
				NodeID:     obs.NodeID,
				Permission: domain.PodPIDMappingRead,
				Data:       NodeReadinessData{Status: status},
			})
			state.readiness = status
		}
	}

	return events
}

func statusQueryFailed(obs *NodeObservation) bool {
	if obs == nil {
		return false
	}
	if obs.StatusFailed {
		return true
	}
	return obs.DMOnline != nil && !*obs.DMOnline
}

func isSchedulerUnavailable(result domain.RuntimeConfigApplyResult) bool {
	text := strings.ToLower(strings.TrimSpace(result.LastError + " " + result.Error))
	if text == "" {
		return false
	}
	if strings.Contains(text, "sched_ext") {
		for _, marker := range []string{"unavailable", "unsupported", "not started", "not starting", "disabled"} {
			if strings.Contains(text, marker) {
				return true
			}
		}
	}
	for _, marker := range []string{
		"scheduler not started",
		"scheduler is not running",
		"scheduler has not started",
		"not starting scheduler",
	} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func schedulerResultChanged(previous, current domain.RuntimeConfigApplyResult) bool {
	if reflect.DeepEqual(previous, current) {
		return false
	}
	// A missing forcedEEVDFFallback means unknown, not a state change. Do not
	// produce even a silent status event when that field only disappeared.
	if current.ForcedEEVDFFallback == nil && previous.ForcedEEVDFFallback != nil {
		withoutFallback := previous
		withoutFallback.ForcedEEVDFFallback = nil
		if reflect.DeepEqual(withoutFallback, current) {
			return false
		}
	}
	return true
}
