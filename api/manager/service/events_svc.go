package service

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/Gthulhu/api/manager/domain"
	"github.com/Gthulhu/api/manager/errs"
	"github.com/Gthulhu/api/manager/events"
	"github.com/Gthulhu/api/pkg/logger"
	"go.mongodb.org/mongo-driver/v2/bson"
)

const runtimeConfigStatusTimeout = 5 * time.Second

type serviceEventState struct {
	mu           sync.Mutex
	broker       *events.Broker
	applyMu      sync.Mutex
	lastOutcomes map[string]string

	observedRuntimeNodesMu sync.Mutex
	observedRuntimeNodes   map[string]struct{}
}

var serviceEventStateInitMu sync.Mutex

func (svc *Service) eventStateRef() *serviceEventState {
	serviceEventStateInitMu.Lock()
	defer serviceEventStateInitMu.Unlock()
	if svc.eventState == nil {
		svc.eventState = &serviceEventState{}
	}
	return svc.eventState
}

type runtimeConfigPollObservation struct {
	Result       domain.RuntimeConfigApplyResult
	DMOnline     *bool
	DMError      string
	StatusFailed bool
}

// PollEvents implements events.Source. It queries Kubernetes nodes and every
// node's runtime-config status in parallel so one slow node cannot stall the
// others or the poller.
func (svc *Service) PollEvents(ctx context.Context) events.PollData {
	var data events.PollData
	if svc.K8SAdapter == nil {
		return data
	}

	var (
		wg           sync.WaitGroup
		nodes        []*domain.Node
		nodesErr     error
		query        runtimeConfigQuery
		schedulerErr error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		nodeCtx, cancel := context.WithTimeout(ctx, runtimeConfigStatusTimeout)
		defer cancel()
		nodes, nodesErr = svc.K8SAdapter.ListNodes(nodeCtx)
	}()
	go func() {
		defer wg.Done()
		query, schedulerErr = svc.queryRuntimeConfigs(ctx, nil)
	}()
	wg.Wait()

	if nodesErr != nil {
		logger.Logger(ctx).Warn().Err(nodesErr).Msg("event poller: failed to list Kubernetes nodes")
	} else {
		data.Nodes = nodes
		data.NodesKnown = true
	}
	if schedulerErr != nil {
		logger.Logger(ctx).Warn().Err(schedulerErr).Msg("event poller: failed to collect runtime config status")
	} else {
		observations, err := svc.observeRuntimeConfigStatus(ctx, query, true, nodes, nodesErr == nil)
		if err != nil {
			logger.Logger(ctx).Warn().Err(err).Msg("event poller: failed to collect runtime config status")
		} else {
			data.Scheduler = make([]events.SchedulerObservation, 0, len(observations))
			for _, observation := range observations {
				data.Scheduler = append(data.Scheduler, events.SchedulerObservation{
					Result:       observation.Result,
					DMOnline:     observation.DMOnline,
					DMError:      observation.DMError,
					StatusFailed: observation.StatusFailed,
				})
			}
			data.SchedulerKnown = true
		}
	}
	return data
}

// StreamEvents authenticates the SSE stream for claims and serves it until the
// client disconnects, access is revoked, or the broker shuts down.
func (svc *Service) StreamEvents(ctx context.Context, claims *domain.Claims, w http.ResponseWriter) error {
	if claims == nil {
		return errs.NewHTTPStatusError(http.StatusUnauthorized, "unauthorized", errors.New("missing claims"))
	}
	uid, err := claims.GetBsonObjectUID()
	if err != nil {
		return errs.NewHTTPStatusError(http.StatusUnauthorized, "unauthorized", err)
	}
	state, err := svc.loadStreamAuthorization(ctx, uid)
	if err != nil {
		return err
	}
	if !state.exists || state.tokenVersion != claims.TokenVersion {
		return errs.NewHTTPStatusError(http.StatusUnauthorized, "token revoked", errors.New("token version mismatch"))
	}

	expectedVersion := claims.TokenVersion
	session := events.Session{
		Permissions: state.permissions,
		Recheck: func(recheckCtx context.Context) (events.RecheckResult, error) {
			next, err := svc.loadStreamAuthorization(recheckCtx, uid)
			if err != nil {
				return events.RecheckResult{}, err
			}
			if !next.exists || next.tokenVersion != expectedVersion {
				return events.RecheckResult{Valid: false}, nil
			}
			return events.RecheckResult{Valid: true, Permissions: next.permissions}, nil
		},
	}
	return svc.ensureEventBroker().Serve(ctx, w, session)
}

// CloseEvents closes all open event streams and stops the poller. It is called
// before the HTTP server shuts down so active SSE requests do not block it.
func (svc *Service) CloseEvents() {
	if svc == nil {
		return
	}
	state := svc.eventStateRef()
	state.mu.Lock()
	broker := state.broker
	state.mu.Unlock()
	if broker != nil {
		broker.Close()
	}
}

func (svc *Service) ensureEventBroker() *events.Broker {
	if svc == nil {
		return nil
	}
	state := svc.eventStateRef()
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.broker == nil {
		state.broker = events.NewBroker(svc, svc.EventOptions)
	}
	return state.broker
}

func (svc *Service) getEventBroker() *events.Broker {
	if svc == nil {
		return nil
	}
	state := svc.eventStateRef()
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.broker
}

type streamAuthorization struct {
	exists       bool
	tokenVersion int64
	permissions  map[domain.PermissionKey]bool
}

func (svc *Service) loadStreamAuthorization(ctx context.Context, uid bson.ObjectID) (streamAuthorization, error) {
	if svc.Repo == nil {
		return streamAuthorization{}, errors.New("repository is nil")
	}
	queryOpt := &domain.QueryUserOptions{IDs: []bson.ObjectID{uid}}
	if err := svc.Repo.QueryUsers(ctx, queryOpt); err != nil {
		return streamAuthorization{}, err
	}
	if len(queryOpt.Result) == 0 || queryOpt.Result[0] == nil {
		return streamAuthorization{exists: false}, nil
	}
	user := queryOpt.Result[0]
	permissions := make(map[domain.PermissionKey]bool)
	if user.Status != domain.UserStatusInactive {
		roles, err := svc.getRolesByNames(ctx, user.Roles)
		if err != nil {
			return streamAuthorization{}, err
		}
		for _, role := range roles {
			if role == nil {
				continue
			}
			for _, policy := range role.Policies {
				if policy.PermissionKey != "" {
					permissions[policy.PermissionKey] = true
				}
			}
		}
	}
	return streamAuthorization{
		exists:       true,
		tokenVersion: user.TokenVersion,
		permissions:  permissions,
	}, nil
}

func (svc *Service) publishEvent(event events.Event) {
	broker := svc.getEventBroker()
	if broker == nil {
		return
	}
	broker.Publish(event)
}

func (svc *Service) publishResourceChanged(resource string) {
	event, ok := events.NewResourceChangedEvent(resource)
	if !ok {
		logger.Logger(context.Background()).Warn().Msgf("unknown event resource %q", resource)
		return
	}
	svc.publishEvent(event)
}

func (svc *Service) publishApplyResults(results []domain.RuntimeConfigApplyResult, fallbackVersion string) {
	for _, result := range results {
		if !svc.markApplyOutcome(result.NodeID, applyOutcomeKey(result, fallbackVersion)) {
			continue
		}
		svc.publishApplyResult(result, fallbackVersion)
	}
}

func (svc *Service) publishApplyResult(result domain.RuntimeConfigApplyResult, fallbackVersion string) {
	configVersion := result.ConfigVersion
	if configVersion == "" {
		configVersion = fallbackVersion
	}
	if result.Success {
		svc.publishEvent(events.NewRuntimeConfigAppliedEvent(result.NodeID, configVersion))
		return
	}
	errMsg := result.Error
	if errMsg == "" {
		errMsg = result.LastError
	}
	svc.publishEvent(events.NewRuntimeConfigFailedEvent(result.NodeID, configVersion, errMsg))
}

func (svc *Service) publishApplyResultIfChanged(previous, result domain.RuntimeConfigApplyResult, fallbackVersion string) {
	if applyOutcomeKey(previous, fallbackVersion) == applyOutcomeKey(result, fallbackVersion) {
		svc.recordApplyOutcome(result.NodeID, applyOutcomeKey(result, fallbackVersion))
		return
	}
	svc.recordApplyOutcome(result.NodeID, applyOutcomeKey(result, fallbackVersion))
	svc.publishApplyResult(result, fallbackVersion)
}

func applyOutcomeKey(result domain.RuntimeConfigApplyResult, fallbackVersion string) string {
	configVersion := result.ConfigVersion
	if configVersion == "" {
		configVersion = fallbackVersion
	}
	if result.Success {
		return "success|" + configVersion
	}
	errMsg := result.Error
	if errMsg == "" {
		errMsg = result.LastError
	}
	return "failed|" + configVersion + "|" + errMsg
}

func (svc *Service) markApplyOutcome(nodeID, outcome string) bool {
	state := svc.eventStateRef()
	state.applyMu.Lock()
	defer state.applyMu.Unlock()
	if state.lastOutcomes == nil {
		state.lastOutcomes = map[string]string{}
	}
	if previous, ok := state.lastOutcomes[nodeID]; ok && previous == outcome {
		return false
	}
	state.lastOutcomes[nodeID] = outcome
	return true
}

func (svc *Service) recordApplyOutcome(nodeID, outcome string) {
	state := svc.eventStateRef()
	state.applyMu.Lock()
	defer state.applyMu.Unlock()
	if state.lastOutcomes == nil {
		state.lastOutcomes = map[string]string{}
	}
	state.lastOutcomes[nodeID] = outcome
}

func sortRuntimeConfigObservations(observations []runtimeConfigPollObservation) {
	sort.SliceStable(observations, func(i, j int) bool {
		return observations[i].Result.NodeID < observations[j].Result.NodeID
	})
}
