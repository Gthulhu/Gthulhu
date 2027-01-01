package service

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/Gthulhu/api/manager/domain"
	"github.com/Gthulhu/api/manager/errs"
)

type runtimeConfigDMAdapter interface {
	ApplyRuntimeConfig(ctx context.Context, decisionMaker *domain.DecisionMakerPod, config domain.RuntimeSchedulerConfig) error
	GetRuntimeConfigStatus(ctx context.Context, decisionMaker *domain.DecisionMakerPod) (domain.RuntimeConfigApplyResult, error)
}

type runtimeConfigRepository interface {
	UpsertNodeRuntimeConfig(ctx context.Context, cfg *domain.NodeRuntimeConfig) error
	QueryNodeRuntimeConfigs(ctx context.Context, opt *domain.QueryNodeRuntimeConfigOptions) error
}

func (svc *Service) ApplyRuntimeConfig(ctx context.Context, operator *domain.Claims, opt *domain.RuntimeConfigApplyOptions) ([]domain.RuntimeConfigApplyResult, error) {
	if svc.K8SAdapter == nil {
		return nil, domain.ErrNoClient
	}
	if opt == nil {
		return nil, errs.NewHTTPStatusError(http.StatusBadRequest, "invalid request", fmt.Errorf("runtime config options is nil"))
	}
	if opt.Config.ConfigVersion == "" {
		return nil, errs.NewHTTPStatusError(http.StatusBadRequest, "configVersion is required", nil)
	}
	opt.Config.Normalize()
	if err := opt.Config.Validate(); err != nil {
		return nil, errs.NewHTTPStatusError(http.StatusBadRequest, "invalid runtime config", err)
	}

	dmAdapter, ok := svc.DMAdapter.(runtimeConfigDMAdapter)
	if !ok {
		return nil, errs.NewHTTPStatusError(http.StatusNotImplemented, "decision maker runtime config adapter is not enabled", nil)
	}
	repo, _ := svc.Repo.(runtimeConfigRepository)
	updatedBy := ""
	if operator != nil {
		updatedBy = operator.UID
	}
	now := time.Now().UnixMilli()

	dmQueryOpt := &domain.QueryDecisionMakerPodsOptions{
		DecisionMakerLabel: domain.LabelSelector{Key: "app", Value: "decisionmaker"},
		NodeIDs:            opt.NodeIDs,
	}
	dms, err := svc.K8SAdapter.QueryDecisionMakerPods(ctx, dmQueryOpt)
	if err != nil {
		return nil, err
	}
	if len(dms) == 0 {
		if repo != nil && len(opt.NodeIDs) > 0 {
			results := make([]domain.RuntimeConfigApplyResult, 0, len(opt.NodeIDs))
			for _, nodeID := range opt.NodeIDs {
				result := persistUnreachableRuntimeConfig(ctx, repo, nodeID, opt.Config, updatedBy, now, "decision maker is not discovered")
				results = append(results, result)
			}
			svc.publishApplyResults(results, opt.Config.ConfigVersion)
			return results, nil
		}
		return nil, errs.NewHTTPStatusError(http.StatusNotFound, "no decision maker pods found", nil)
	}

	results := make([]domain.RuntimeConfigApplyResult, 0, len(dms))
	seenNodes := map[string]struct{}{}
	for _, dm := range dms {
		seenNodes[dm.NodeID] = struct{}{}
		result := domain.RuntimeConfigApplyResult{
			NodeID: dm.NodeID,
			Host:   dm.Host,
		}
		desired := &domain.NodeRuntimeConfig{
			NodeID:        dm.NodeID,
			ConfigVersion: opt.Config.ConfigVersion,
			Config:        opt.Config,
			UpdatedBy:     updatedBy,
			UpdatedAt:     now,
		}
		if repo != nil {
			if err := repo.UpsertNodeRuntimeConfig(ctx, desired); err != nil {
				result.Success = false
				result.Error = fmt.Sprintf("persist desired runtime config: %v", err)
				results = append(results, result)
				continue
			}
		}
		if dm.State != domain.NodeStateOnline {
			result.Success = false
			result.Error = "decision maker is offline"
			result.DesiredConfig = &desired.Config
			results = append(results, result)
			if repo != nil {
				desired.LastApplyResult = result
				_ = repo.UpsertNodeRuntimeConfig(ctx, desired)
			}
			continue
		}
		if err := dmAdapter.ApplyRuntimeConfig(ctx, dm, opt.Config); err != nil {
			result.Success = false
			result.Error = err.Error()
		} else {
			result.Success = true
		}
		result.ConfigVersion = opt.Config.ConfigVersion
		result.DesiredConfig = &desired.Config
		results = append(results, result)
		if repo != nil {
			desired.LastApplyResult = result
			_ = repo.UpsertNodeRuntimeConfig(ctx, desired)
		}
	}
	if repo != nil {
		for _, nodeID := range opt.NodeIDs {
			if _, ok := seenNodes[nodeID]; ok {
				continue
			}
			result := persistUnreachableRuntimeConfig(ctx, repo, nodeID, opt.Config, updatedBy, now, "decision maker is not discovered")
			results = append(results, result)
		}
	}
	svc.publishApplyResults(results, opt.Config.ConfigVersion)
	return results, nil
}

func persistUnreachableRuntimeConfig(ctx context.Context, repo runtimeConfigRepository, nodeID string, config domain.RuntimeSchedulerConfig, updatedBy string, updatedAt int64, errMsg string) domain.RuntimeConfigApplyResult {
	result := domain.RuntimeConfigApplyResult{
		NodeID:        nodeID,
		Success:       false,
		Error:         errMsg,
		ConfigVersion: config.ConfigVersion,
		DesiredConfig: &config,
		Drift:         true,
	}
	desired := &domain.NodeRuntimeConfig{
		NodeID:          nodeID,
		ConfigVersion:   config.ConfigVersion,
		Config:          config,
		UpdatedBy:       updatedBy,
		UpdatedAt:       updatedAt,
		LastApplyResult: result,
	}
	if err := repo.UpsertNodeRuntimeConfig(ctx, desired); err != nil {
		result.Error = fmt.Sprintf("persist desired runtime config: %v", err)
	}
	return result
}

func (svc *Service) GetRuntimeConfigStatus(ctx context.Context, nodeIDs []string) ([]domain.RuntimeConfigApplyResult, error) {
	observations, err := svc.collectRuntimeConfigStatus(ctx, nodeIDs)
	if err != nil {
		return nil, err
	}
	results := make([]domain.RuntimeConfigApplyResult, 0, len(observations))
	for _, observation := range observations {
		results = append(results, observation.Result)
	}
	return results, nil
}

func (svc *Service) collectRuntimeConfigStatus(ctx context.Context, nodeIDs []string) ([]runtimeConfigPollObservation, error) {
	if svc.K8SAdapter == nil {
		return nil, domain.ErrNoClient
	}

	dmAdapter, ok := svc.DMAdapter.(runtimeConfigDMAdapter)
	if !ok {
		return nil, errs.NewHTTPStatusError(http.StatusNotImplemented, "decision maker runtime config adapter is not enabled", nil)
	}

	dmQueryOpt := &domain.QueryDecisionMakerPodsOptions{
		DecisionMakerLabel: domain.LabelSelector{Key: "app", Value: "decisionmaker"},
		NodeIDs:            nodeIDs,
	}
	dms, err := svc.K8SAdapter.QueryDecisionMakerPods(ctx, dmQueryOpt)
	if err != nil {
		return nil, err
	}

	desiredByNode := map[string]*domain.NodeRuntimeConfig{}
	if repo, ok := svc.Repo.(runtimeConfigRepository); ok {
		queryOpt := &domain.QueryNodeRuntimeConfigOptions{NodeIDs: nodeIDs}
		if err := repo.QueryNodeRuntimeConfigs(ctx, queryOpt); err != nil {
			return nil, err
		}
		for _, desired := range queryOpt.Result {
			if desired == nil {
				continue
			}
			desiredByNode[desired.NodeID] = desired
		}
	}

	previouslyObserved := svc.snapshotObservedRuntimeNodes()
	observations := make([]runtimeConfigPollObservation, 0, len(dms)+len(desiredByNode))
	seenNodes := make(map[string]struct{}, len(dms))
	observedNodeIDs := make([]string, 0, len(dms))
	for _, dm := range dms {
		if dm == nil || dm.NodeID == "" {
			continue
		}
		seenNodes[dm.NodeID] = struct{}{}
		observedNodeIDs = append(observedNodeIDs, dm.NodeID)
	}
	svc.rememberObservedRuntimeNodes(observedNodeIDs)

	var mu sync.Mutex
	forEachDM(ctx, dms, runtimeConfigStatusTimeout, func(callCtx context.Context, dm *domain.DecisionMakerPod) {
		if dm == nil || dm.NodeID == "" {
			return
		}
		desired := desiredByNode[dm.NodeID]
		var observation runtimeConfigPollObservation
		if dm.State != domain.NodeStateOnline {
			result := domain.RuntimeConfigApplyResult{
				NodeID:  dm.NodeID,
				Host:    dm.Host,
				Success: false,
				Error:   "decision maker is offline",
			}
			attachDesiredRuntimeConfig(&result, desired)
			offline := false
			observation = runtimeConfigPollObservation{
				Result:       result,
				DMOnline:     &offline,
				DMError:      result.Error,
				StatusFailed: true,
			}
		} else {
			result, err := dmAdapter.GetRuntimeConfigStatus(callCtx, dm)
			if err != nil {
				if ctx.Err() != nil {
					// The overall poll/request deadline expired; this is an
					// unknown observation rather than a node failure.
					return
				}
				result := domain.RuntimeConfigApplyResult{
					NodeID:  dm.NodeID,
					Host:    dm.Host,
					Success: false,
					Error:   err.Error(),
				}
				attachDesiredRuntimeConfig(&result, desired)
				offline := false
				observation = runtimeConfigPollObservation{
					Result:       result,
					DMOnline:     &offline,
					DMError:      result.Error,
					StatusFailed: true,
				}
			} else {
				if result.NodeID == "" {
					result.NodeID = dm.NodeID
				}
				if result.Host == "" {
					result.Host = dm.Host
				}
				attachDesiredRuntimeConfig(&result, desired)
				online := true
				observation = runtimeConfigPollObservation{
					Result:   result,
					DMOnline: &online,
				}
			}
		}
		mu.Lock()
		observations = append(observations, observation)
		mu.Unlock()
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	missingNodes := make(map[string]struct{}, len(desiredByNode)+len(nodeIDs)+len(previouslyObserved))
	for nodeID := range desiredByNode {
		missingNodes[nodeID] = struct{}{}
	}
	for _, nodeID := range nodeIDs {
		if nodeID != "" {
			missingNodes[nodeID] = struct{}{}
		}
	}
	for nodeID := range previouslyObserved {
		if len(nodeIDs) == 0 || slices.Contains(nodeIDs, nodeID) {
			missingNodes[nodeID] = struct{}{}
		}
	}
	for nodeID := range missingNodes {
		if _, ok := seenNodes[nodeID]; ok {
			continue
		}
		desired := desiredByNode[nodeID]
		result := domain.RuntimeConfigApplyResult{
			NodeID:  nodeID,
			Success: false,
			Error:   "decision maker is not discovered",
		}
		attachDesiredRuntimeConfig(&result, desired)
		offline := false
		observations = append(observations, runtimeConfigPollObservation{
			Result:       result,
			DMOnline:     &offline,
			DMError:      result.Error,
			StatusFailed: true,
		})
	}

	sortRuntimeConfigObservations(observations)
	return observations, nil
}

// appendMissingNodeObservations adds offline observations for Kubernetes nodes
// whose Decision Maker pod is absent from the poll result.
func appendMissingNodeObservations(observations []runtimeConfigPollObservation, nodes []*domain.Node) []runtimeConfigPollObservation {
	seen := make(map[string]struct{}, len(observations))
	for _, observation := range observations {
		if observation.Result.NodeID != "" {
			seen[observation.Result.NodeID] = struct{}{}
		}
	}
	for _, node := range nodes {
		if node == nil || node.Name == "" {
			continue
		}
		if _, ok := seen[node.Name]; ok {
			continue
		}
		result := domain.RuntimeConfigApplyResult{
			NodeID:  node.Name,
			Success: false,
			Error:   "decision maker is not discovered",
		}
		offline := false
		observations = append(observations, runtimeConfigPollObservation{
			Result:       result,
			DMOnline:     &offline,
			DMError:      result.Error,
			StatusFailed: true,
		})
		seen[node.Name] = struct{}{}
	}
	sortRuntimeConfigObservations(observations)
	return observations
}

func (svc *Service) snapshotObservedRuntimeNodes() map[string]struct{} {
	if svc == nil {
		return nil
	}
	state := svc.eventStateRef()
	state.observedRuntimeNodesMu.Lock()
	defer state.observedRuntimeNodesMu.Unlock()
	out := make(map[string]struct{}, len(state.observedRuntimeNodes))
	for nodeID := range state.observedRuntimeNodes {
		out[nodeID] = struct{}{}
	}
	return out
}

func (svc *Service) rememberObservedRuntimeNodes(nodeIDs []string) {
	if svc == nil || len(nodeIDs) == 0 {
		return
	}
	state := svc.eventStateRef()
	state.observedRuntimeNodesMu.Lock()
	defer state.observedRuntimeNodesMu.Unlock()
	if state.observedRuntimeNodes == nil {
		state.observedRuntimeNodes = map[string]struct{}{}
	}
	for _, nodeID := range nodeIDs {
		if nodeID != "" {
			state.observedRuntimeNodes[nodeID] = struct{}{}
		}
	}
}

func attachDesiredRuntimeConfig(result *domain.RuntimeConfigApplyResult, desired *domain.NodeRuntimeConfig) {
	if result == nil || desired == nil {
		return
	}
	desiredConfig := desired.Config
	result.DesiredConfig = &desiredConfig
	if result.Config == nil {
		result.Drift = true
		return
	}
	appliedConfig := *result.Config
	desiredConfig.Normalize()
	appliedConfig.Normalize()
	result.Drift = !reflect.DeepEqual(desiredConfig, appliedConfig)
}
