package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	cache "github.com/Code-Hex/go-generics-cache"
	"github.com/Gthulhu/api/config"
	dmdomain "github.com/Gthulhu/api/decisionmaker/domain"
	dmrest "github.com/Gthulhu/api/decisionmaker/rest"
	"github.com/Gthulhu/api/manager/domain"
	"github.com/Gthulhu/api/pkg/executionpolicy"
	"github.com/Gthulhu/api/pkg/logger"
)

func NewDecisionMakerClient(keyConfig config.KeyConfig, mtlsCfg config.MTLSConfig) (domain.DecisionMakerAdapter, error) {
	httpClient := http.DefaultClient

	if mtlsCfg.Enable {
		cert, err := tls.X509KeyPair([]byte(mtlsCfg.CertPem.Value()), []byte(mtlsCfg.KeyPem.Value()))
		if err != nil {
			return nil, fmt.Errorf("load mTLS client certificate: %w", err)
		}

		caPool := x509.NewCertPool()
		if !caPool.AppendCertsFromPEM([]byte(mtlsCfg.CAPem.Value())) {
			return nil, fmt.Errorf("parse mTLS CA certificate")
		}

		tlsCfg := &tls.Config{
			Certificates: []tls.Certificate{cert},
			RootCAs:      caPool,
			MinVersion:   tls.VersionTLS12,
			ServerName:   mtlsCfg.ServerName,
		}

		defaultTransport, ok := http.DefaultTransport.(*http.Transport)
		if !ok {
			return nil, fmt.Errorf("unexpected default transport type %T", http.DefaultTransport)
		}
		mtlsTransport := defaultTransport.Clone()
		mtlsTransport.TLSClientConfig = tlsCfg

		httpClient = &http.Client{
			Transport: mtlsTransport,
		}
	}

	return &DecisionMakerClient{
		Client:         httpClient,
		mtlsEnabled:    mtlsCfg.Enable,
		tokenPublicKey: keyConfig.DMPublicKeyPem.Value(),
		clientID:       keyConfig.ClientID,
		tokenCache:     cache.New[string, string](),
	}, nil
}

type DecisionMakerClient struct {
	*http.Client

	mtlsEnabled    bool
	tokenPublicKey string
	clientID       string
	tokenCache     *cache.Cache[string, string]
}

// scheme returns "https" when mTLS is enabled, "http" otherwise.
func (dm *DecisionMakerClient) scheme() string {
	if dm.mtlsEnabled {
		return "https"
	}
	return "http"
}

func (dm *DecisionMakerClient) SendSchedulingIntent(ctx context.Context, decisionMaker *domain.DecisionMakerPod, intents []*domain.ScheduleIntent) error {
	token, err := dm.GetToken(ctx, decisionMaker)
	if err != nil {
		return err
	}

	logger.Logger(ctx).Debug().Msgf("Sending %d scheduling intents to decision maker pod (host:%s nodeID:%s port:%d)", len(intents), decisionMaker.Host, decisionMaker.NodeID, decisionMaker.Port)

	reqPayload := dmrest.HandleIntentsRequest{
		Intents: make([]dmrest.Intent, 0, len(intents)),
	}
	for _, intent := range intents {
		reqPayload.Intents = append(reqPayload.Intents, dmrest.Intent{
			PodName:       intent.PodName,
			PodID:         intent.PodID,
			NodeID:        intent.NodeID,
			K8sNamespace:  intent.K8sNamespace,
			CommandRegex:  intent.CommandRegex,
			Priority:      intent.Priority,
			ExecutionTime: intent.ExecutionTime,
			PodLabels:     intent.PodLabels,
		})
	}

	jsonBody, err := json.Marshal(reqPayload)
	if err != nil {
		return err
	}
	endpoint := dm.scheme() + "://" + decisionMaker.Host + ":" + strconv.Itoa(decisionMaker.Port) + "/api/v1/intents"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewBuffer(jsonBody))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := dm.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("decision maker %s returned non-OK status: %s", decisionMaker, resp.Status)
	}
	return nil
}

func (dm *DecisionMakerClient) GetIntentMerkleRoot(ctx context.Context, decisionMaker *domain.DecisionMakerPod) (string, error) {
	token, err := dm.GetToken(ctx, decisionMaker)
	if err != nil {
		return "", err
	}

	endpoint := dm.scheme() + "://" + decisionMaker.Host + ":" + strconv.Itoa(decisionMaker.Port) + "/api/v1/intents/merkle"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := dm.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("decision maker %s returned non-OK status: %s", decisionMaker, resp.Status)
	}

	var merkleResp dmrest.SuccessResponse[dmrest.MerkleRootResponse]
	decoder := json.NewDecoder(resp.Body)
	if err := decoder.Decode(&merkleResp); err != nil {
		return "", err
	}
	if merkleResp.Data == nil {
		return "", fmt.Errorf("decision maker %s returned empty merkle root", decisionMaker)
	}
	return merkleResp.Data.RootHash, nil
}

func (dm *DecisionMakerClient) GetToken(ctx context.Context, decisionMaker *domain.DecisionMakerPod) (string, error) {
	if token, ok := dm.tokenCache.Get(decisionMaker.NodeID); ok {
		return token, nil
	}

	req := dmrest.TokenRequest{
		PublicKey: dm.tokenPublicKey,
		ClientID:  dm.clientID,
	}
	jsonBody, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	endpoint := dm.scheme() + "://" + net.JoinHostPort(decisionMaker.Host, strconv.Itoa(decisionMaker.Port)) + "/api/v1/auth/token"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewBuffer(jsonBody))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := dm.Client.Do(httpReq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("decision maker %s returned non-OK status: %s", decisionMaker, resp.Status)
	}
	var tokenResp dmrest.SuccessResponse[dmrest.TokenResponse]
	decoder := json.NewDecoder(resp.Body)
	err = decoder.Decode(&tokenResp)
	if err != nil {
		return "", err
	}
	if tokenResp.Data == nil || tokenResp.Data.Token == "" {
		return "", fmt.Errorf("decision maker %s returned no token", decisionMaker)
	}

	ttl := time.Now().Unix() - tokenResp.Data.ExpiredAt - 60

	dm.tokenCache.Set(decisionMaker.NodeID, tokenResp.Data.Token, cache.WithExpiration(time.Duration(ttl)*time.Second))
	return tokenResp.Data.Token, nil
}

func (dm *DecisionMakerClient) DeleteSchedulingIntents(ctx context.Context, decisionMaker *domain.DecisionMakerPod, req *domain.DeleteIntentsRequest) error {
	token, err := dm.GetToken(ctx, decisionMaker)
	if err != nil {
		return err
	}

	logger.Logger(ctx).Debug().Msgf("Deleting scheduling intents from decision maker pod (host:%s nodeID:%s port:%d)", decisionMaker.Host, decisionMaker.NodeID, decisionMaker.Port)

	// If All is true, delete all intents; otherwise delete by PodIDs one by one
	if req.All {
		deleteReq := dmrest.DeleteIntentRequest{
			All: true,
		}
		jsonBody, err := json.Marshal(deleteReq)
		if err != nil {
			return err
		}
		endpoint := dm.scheme() + "://" + decisionMaker.Host + ":" + strconv.Itoa(decisionMaker.Port) + "/api/v1/intents"
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, bytes.NewBuffer(jsonBody))
		if err != nil {
			return err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Authorization", "Bearer "+token)
		resp, err := dm.Client.Do(httpReq)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("decision maker %s returned non-OK status: %s", decisionMaker, resp.Status)
		}
		return nil
	}

	// Delete intents by PodID
	for _, podID := range req.PodIDs {
		deleteReq := dmrest.DeleteIntentRequest{
			PodID: podID,
		}
		jsonBody, err := json.Marshal(deleteReq)
		if err != nil {
			return err
		}
		endpoint := dm.scheme() + "://" + decisionMaker.Host + ":" + strconv.Itoa(decisionMaker.Port) + "/api/v1/intents"
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, bytes.NewBuffer(jsonBody))
		if err != nil {
			return err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Authorization", "Bearer "+token)
		resp, err := dm.Client.Do(httpReq)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("decision maker %s returned non-OK status for podID %s: %s", decisionMaker, podID, resp.Status)
		}
	}

	return nil
}

func (dm *DecisionMakerClient) SendNodeSchedulingPolicies(ctx context.Context, decisionMaker *domain.DecisionMakerPod, intents []*domain.NodeSchedulingIntent) error {
	token, err := dm.GetToken(ctx, decisionMaker)
	if err != nil {
		return err
	}

	logger.Logger(ctx).Debug().Msgf("Sending %d node scheduling intents to decision maker pod (host:%s nodeID:%s port:%d)", len(intents), decisionMaker.Host, decisionMaker.NodeID, decisionMaker.Port)

	reqPayload := dmrest.HandleNodePoliciesRequest{
		Policies: make([]dmrest.NodePolicy, 0, len(intents)),
	}
	for _, intent := range intents {
		reqPayload.Policies = append(reqPayload.Policies, dmrest.NodePolicy{
			PolicyID:      intent.PolicyID.Hex(),
			NodeID:        intent.NodeID,
			Node:          intent.NodeID, // Manager uses the Kubernetes node name as its node ID.
			Generation:    intent.Generation,
			CommandRegex:  intent.CommandRegex,
			Priority:      intent.Priority,
			ExecutionTime: intent.ExecutionTime,
		})
	}

	jsonBody, err := json.Marshal(reqPayload)
	if err != nil {
		return err
	}
	endpoint := dm.scheme() + "://" + decisionMaker.Host + ":" + strconv.Itoa(decisionMaker.Port) + "/api/v1/node-intents"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewBuffer(jsonBody))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := dm.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("decision maker %s returned non-OK status: %s", decisionMaker, resp.Status)
	}
	return nil
}

// PreviewExecutionPlans asks the Decision Maker to compile a policy for Pods
// on its node.
func (dm *DecisionMakerClient) PreviewExecutionPlans(ctx context.Context, decisionMaker *domain.DecisionMakerPod, payload executionpolicy.PreviewRequest) (*executionpolicy.NodePreview, error) {
	token, err := dm.GetToken(ctx, decisionMaker)
	if err != nil {
		return nil, err
	}
	jsonBody, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	endpoint := dm.scheme() + "://" + decisionMaker.Host + ":" + strconv.Itoa(decisionMaker.Port) + "/api/v1/execution-plans/preview"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewBuffer(jsonBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := dm.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("decision maker %s returned %s: %s", decisionMaker, resp.Status, strings.TrimSpace(string(body)))
	}
	var result struct {
		Data *executionpolicy.NodePreview `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode execution plan preview: %w", err)
	}
	if result.Data == nil {
		return nil, fmt.Errorf("decision maker %s returned an empty execution plan preview", decisionMaker)
	}
	return result.Data, nil
}

// SendExecutionPolicies replaces the Decision Maker's DRAExecutionPolicy set.
func (dm *DecisionMakerClient) SendExecutionPolicies(ctx context.Context, decisionMaker *domain.DecisionMakerPod, set executionpolicy.NodePolicySet) error {
	token, err := dm.GetToken(ctx, decisionMaker)
	if err != nil {
		return err
	}
	jsonBody, err := json.Marshal(set)
	if err != nil {
		return err
	}
	endpoint := dm.scheme() + "://" + decisionMaker.Host + ":" + strconv.Itoa(decisionMaker.Port) + "/api/v1/execution-policies"
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, bytes.NewBuffer(jsonBody))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := dm.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("decision maker %s rejected execution policies: %s: %s", decisionMaker, resp.Status, strings.TrimSpace(string(body)))
	}
	return nil
}

// SendClaimBindings replaces the Decision Maker's node-local ResourceClaim
// binding snapshot.
func (dm *DecisionMakerClient) SendClaimBindings(ctx context.Context, decisionMaker *domain.DecisionMakerPod, snapshot dmdomain.ClaimBindingSnapshot) error {
	token, err := dm.GetToken(ctx, decisionMaker)
	if err != nil {
		return err
	}
	jsonBody, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	endpoint := dm.scheme() + "://" + decisionMaker.Host + ":" + strconv.Itoa(decisionMaker.Port) + "/api/v1/claim-bindings"
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, bytes.NewBuffer(jsonBody))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := dm.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("decision maker %s returned non-OK status for claim bindings: %s", decisionMaker, resp.Status)
	}
	return nil
}

func (dm *DecisionMakerClient) PreviewNodeSchedulingPolicy(ctx context.Context, decisionMaker *domain.DecisionMakerPod, payload dmdomain.NodePolicyPreviewRequest) (*dmdomain.NodePolicyPreview, error) {
	token, err := dm.GetToken(ctx, decisionMaker)
	if err != nil {
		return nil, err
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	endpoint := dm.scheme() + "://" + net.JoinHostPort(decisionMaker.Host, strconv.Itoa(decisionMaker.Port)) + "/api/v1/node-scheduling-policies/preview"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := dm.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("decision maker %s returned non-OK status: %s", decisionMaker, resp.Status)
	}

	var result dmrest.SuccessResponse[dmdomain.NodePolicyPreview]
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}
	if !result.Success || result.Data == nil {
		return nil, fmt.Errorf("decision maker %s returned no successful preview", decisionMaker)
	}
	return result.Data, nil
}

func (dm *DecisionMakerClient) GetNodePolicyMerkleRoot(ctx context.Context, decisionMaker *domain.DecisionMakerPod) (string, error) {
	token, err := dm.GetToken(ctx, decisionMaker)
	if err != nil {
		return "", err
	}

	endpoint := dm.scheme() + "://" + decisionMaker.Host + ":" + strconv.Itoa(decisionMaker.Port) + "/api/v1/node-intents/merkle"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := dm.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("decision maker %s returned non-OK status: %s", decisionMaker, resp.Status)
	}

	var merkleResp dmrest.SuccessResponse[dmrest.MerkleRootResponse]
	decoder := json.NewDecoder(resp.Body)
	if err := decoder.Decode(&merkleResp); err != nil {
		return "", err
	}
	if merkleResp.Data == nil {
		return "", fmt.Errorf("decision maker %s returned empty merkle root", decisionMaker)
	}
	return merkleResp.Data.RootHash, nil
}

func (dm *DecisionMakerClient) DeleteNodeSchedulingIntents(ctx context.Context, decisionMaker *domain.DecisionMakerPod, req *domain.DeleteNodeIntentsRequest) error {
	token, err := dm.GetToken(ctx, decisionMaker)
	if err != nil {
		return err
	}

	logger.Logger(ctx).Debug().Msgf("Deleting node scheduling intents from decision maker pod (host:%s nodeID:%s port:%d)", decisionMaker.Host, decisionMaker.NodeID, decisionMaker.Port)

	deleteReq := dmrest.DeleteNodePolicyRequest{
		PolicyID: req.PolicyID,
		All:      req.All,
	}
	jsonBody, err := json.Marshal(deleteReq)
	if err != nil {
		return err
	}
	endpoint := dm.scheme() + "://" + decisionMaker.Host + ":" + strconv.Itoa(decisionMaker.Port) + "/api/v1/node-intents"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, bytes.NewBuffer(jsonBody))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+token)
	resp, err := dm.Client.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("decision maker %s returned non-OK status: %s", decisionMaker, resp.Status)
	}
	return nil
}

func (dm *DecisionMakerClient) GetPodPIDMapping(ctx context.Context, decisionMaker *domain.DecisionMakerPod) (*domain.PodPIDMappingResponse, error) {
	token, err := dm.GetToken(ctx, decisionMaker)
	if err != nil {
		return nil, err
	}

	endpoint := dm.scheme() + "://" + decisionMaker.Host + ":" + strconv.Itoa(decisionMaker.Port) + "/api/v1/pods/pids"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := dm.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("decision maker %s returned non-OK status: %s", decisionMaker, resp.Status)
	}

	var podPIDResp dmrest.SuccessResponse[dmrest.GetPodsPIDsResponse]
	decoder := json.NewDecoder(resp.Body)
	if err := decoder.Decode(&podPIDResp); err != nil {
		return nil, err
	}
	if podPIDResp.Data == nil {
		return nil, fmt.Errorf("decision maker %s returned empty pod-pid mapping", decisionMaker)
	}

	// Convert dmrest types to domain types
	result := &domain.PodPIDMappingResponse{
		Timestamp: podPIDResp.Data.Timestamp,
		NodeName:  podPIDResp.Data.NodeName,
		NodeID:    podPIDResp.Data.NodeID,
		Pods:      make([]domain.PodPIDInfo, 0, len(podPIDResp.Data.Pods)),
	}
	for _, pod := range podPIDResp.Data.Pods {
		podInfo := domain.PodPIDInfo{
			PodUID:    pod.PodUID,
			PodID:     pod.PodID,
			Processes: make([]domain.PodProcess, 0, len(pod.Processes)),
		}
		for _, proc := range pod.Processes {
			podInfo.Processes = append(podInfo.Processes, domain.PodProcess{
				PID:         proc.PID,
				Command:     proc.Command,
				PPID:        proc.PPID,
				ContainerID: proc.ContainerID,
			})
		}
		result.Pods = append(result.Pods, podInfo)
	}

	return result, nil
}

func (dm *DecisionMakerClient) ApplyRuntimeConfig(ctx context.Context, decisionMaker *domain.DecisionMakerPod, config domain.RuntimeSchedulerConfig) error {
	token, err := dm.GetToken(ctx, decisionMaker)
	if err != nil {
		return err
	}

	type applyRuntimeConfigRequest struct {
		ConfigVersion     string `json:"configVersion,omitempty"`
		Mode              string `json:"mode,omitempty"`
		SchedulerName     string `json:"schedulerName,omitempty"`
		SliceNsDefault    uint64 `json:"sliceNsDefault,omitempty"`
		SliceNsMin        uint64 `json:"sliceNsMin,omitempty"`
		KernelMode        bool   `json:"kernelMode,omitempty"`
		MaxTimeWatchdog   bool   `json:"maxTimeWatchdog,omitempty"`
		EarlyProcessing   bool   `json:"earlyProcessing,omitempty"`
		BuiltinIdle       bool   `json:"builtinIdle,omitempty"`
		SchedulerEnabled  bool   `json:"schedulerEnabled"`
		MonitoringEnabled bool   `json:"monitoringEnabled"`
	}

	reqPayload := applyRuntimeConfigRequest{
		ConfigVersion:     config.ConfigVersion,
		Mode:              config.Mode,
		SchedulerName:     config.SchedulerName,
		SliceNsDefault:    config.SliceNsDefault,
		SliceNsMin:        config.SliceNsMin,
		KernelMode:        config.KernelMode,
		MaxTimeWatchdog:   config.MaxTimeWatchdog,
		EarlyProcessing:   config.EarlyProcessing,
		BuiltinIdle:       config.BuiltinIdle,
		SchedulerEnabled:  config.SchedulerEnabled,
		MonitoringEnabled: config.MonitoringEnabled,
	}

	jsonBody, err := json.Marshal(reqPayload)
	if err != nil {
		return err
	}

	endpoint := dm.scheme() + "://" + decisionMaker.Host + ":" + strconv.Itoa(decisionMaker.Port) + "/api/v1/runtime-config"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewBuffer(jsonBody))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := dm.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("decision maker %s returned non-OK status: %s", decisionMaker, resp.Status)
	}

	return nil
}

func (dm *DecisionMakerClient) GetRuntimeConfigStatus(ctx context.Context, decisionMaker *domain.DecisionMakerPod) (domain.RuntimeConfigApplyResult, error) {
	token, err := dm.GetToken(ctx, decisionMaker)
	if err != nil {
		return domain.RuntimeConfigApplyResult{}, err
	}

	endpoint := dm.scheme() + "://" + decisionMaker.Host + ":" + strconv.Itoa(decisionMaker.Port) + "/api/v1/runtime-config"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return domain.RuntimeConfigApplyResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := dm.Client.Do(req)
	if err != nil {
		return domain.RuntimeConfigApplyResult{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return domain.RuntimeConfigApplyResult{}, fmt.Errorf("decision maker %s returned non-OK status: %s", decisionMaker, resp.Status)
	}

	type runtimeConfigStatusResponse struct {
		Success bool `json:"success"`
		Data    *struct {
			ConfigVersion     string `json:"configVersion,omitempty"`
			Applied           bool   `json:"applied"`
			AppliedAt         string `json:"appliedAt,omitempty"`
			RestartCount      int64  `json:"restartCount,omitempty"`
			LastError         string `json:"lastError,omitempty"`
			ConfigAvailable   bool   `json:"configAvailable"`
			Mode              string `json:"mode,omitempty"`
			SchedulerName     string `json:"schedulerName,omitempty"`
			SliceNsDefault    uint64 `json:"sliceNsDefault,omitempty"`
			SliceNsMin        uint64 `json:"sliceNsMin,omitempty"`
			KernelMode        *bool  `json:"kernelMode,omitempty"`
			MaxTimeWatchdog   *bool  `json:"maxTimeWatchdog,omitempty"`
			EarlyProcessing   *bool  `json:"earlyProcessing,omitempty"`
			BuiltinIdle       *bool  `json:"builtinIdle,omitempty"`
			SchedulerEnabled  *bool  `json:"schedulerEnabled,omitempty"`
			MonitoringEnabled *bool  `json:"monitoringEnabled,omitempty"`

			ForcedEEVDFFallback *bool `json:"forcedEEVDFFallback,omitempty"`
		} `json:"data,omitempty"`
	}

	var statusResp runtimeConfigStatusResponse
	if err := json.NewDecoder(resp.Body).Decode(&statusResp); err != nil {
		return domain.RuntimeConfigApplyResult{}, err
	}

	if !statusResp.Success {
		return domain.RuntimeConfigApplyResult{}, fmt.Errorf("decision maker %s returned unsuccessful status response", decisionMaker)
	}

	result := domain.RuntimeConfigApplyResult{
		NodeID: decisionMaker.NodeID,
		Host:   decisionMaker.Host,
	}
	if statusResp.Data != nil {
		result.ConfigVersion = statusResp.Data.ConfigVersion
		result.AppliedAt = statusResp.Data.AppliedAt
		result.RestartCount = statusResp.Data.RestartCount
		result.ForcedEEVDFFallback = statusResp.Data.ForcedEEVDFFallback
		result.LastError = statusResp.Data.LastError
		result.Success = statusResp.Data.Applied
		if !statusResp.Data.Applied {
			if statusResp.Data.LastError != "" {
				result.Error = statusResp.Data.LastError
			} else {
				result.Error = "runtime config not applied yet"
			}
		}
		if statusResp.Data.ConfigAvailable {
			result.Config = &domain.RuntimeSchedulerConfig{
				ConfigVersion:  statusResp.Data.ConfigVersion,
				Mode:           statusResp.Data.Mode,
				SchedulerName:  statusResp.Data.SchedulerName,
				SliceNsDefault: statusResp.Data.SliceNsDefault,
				SliceNsMin:     statusResp.Data.SliceNsMin,
			}
			if statusResp.Data.KernelMode != nil {
				result.Config.KernelMode = *statusResp.Data.KernelMode
			}
			if statusResp.Data.MaxTimeWatchdog != nil {
				result.Config.MaxTimeWatchdog = *statusResp.Data.MaxTimeWatchdog
			}
			if statusResp.Data.EarlyProcessing != nil {
				result.Config.EarlyProcessing = *statusResp.Data.EarlyProcessing
			}
			if statusResp.Data.BuiltinIdle != nil {
				result.Config.BuiltinIdle = *statusResp.Data.BuiltinIdle
			}
			if statusResp.Data.SchedulerEnabled != nil {
				result.Config.SchedulerEnabled = *statusResp.Data.SchedulerEnabled
			}
			if statusResp.Data.MonitoringEnabled != nil {
				result.Config.MonitoringEnabled = *statusResp.Data.MonitoringEnabled
			}
		}
	} else {
		result.Error = "runtime config not applied yet"
	}

	return result, nil
}
