// SPDX-FileCopyrightText: 2025 Gthulhu Team
//
// SPDX-License-Identifier: Apache-2.0

// Package client provides an HTTP client for the Gthulhu API server.
// It handles JWT-based authentication and exposes methods that correspond
// to each API endpoint (strategies, metrics, pods, auth).
package client

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Client is the Gthulhu API client.
type Client struct {
	baseURL    string
	httpClient *http.Client

	// JWT authentication state
	token          string
	refreshToken   string
	tokenExpiresAt time.Time
	authEnabled    bool
}

// NewClient creates a new API client targeting the given base URL.
func NewClient(baseURL string, authEnabled bool) *Client {
	c := &Client{
		baseURL:     strings.TrimSuffix(baseURL, "/"),
		authEnabled: authEnabled,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}

	// Try to load existing token from storage
	if authEnabled {
		if stored, err := LoadToken(c.baseURL); err == nil && stored != nil {
			c.useStored(stored)
		}
	}

	return c
}

// ---------------------------------------------------------------------------
// Authentication
// ---------------------------------------------------------------------------

// Login authenticates using username and password and returns the JWT token.
func (c *Client) Login(username, password string) (*LoginResponse, error) {
	body, err := json.Marshal(LoginRequest{
		Username: username,
		Password: password,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal login request: %w", err)
	}

	resp, err := c.httpClient.Post(
		c.baseURL+"/api/v1/auth/login",
		"application/json",
		bytes.NewReader(body),
	)
	if err != nil {
		return nil, fmt.Errorf("send login request: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		var errResp ErrorResponse
		if json.Unmarshal(respBody, &errResp) == nil && errResp.Error != "" {
			return nil, fmt.Errorf("login failed: %s", errResp.Error)
		}
		return nil, fmt.Errorf("login failed (HTTP %d): %s", resp.StatusCode, string(respBody))
	}

	var loginResp LoginResponse
	if err := json.Unmarshal(respBody, &loginResp); err != nil {
		return nil, fmt.Errorf("unmarshal login response: %w", err)
	}
	if !loginResp.Success || loginResp.Data.Token == "" {
		return nil, fmt.Errorf("login unsuccessful")
	}

	c.setTokens(loginResp.Data)

	return &loginResp, nil
}

// Deprecated: RequestToken uses public key authentication which is not supported in Manager Mode.
// Use Login() with username/password instead.
func (c *Client) RequestToken() (*TokenResponse, error) {
	return nil, fmt.Errorf("public key authentication is not supported in Manager Mode, please use 'auth login' with username/password")
}

// Logout revokes the stored session on the server, if there is one, and always
// removes the local token. A revocation error is returned after the local token
// is gone.
func (c *Client) Logout() error {
	refreshToken := c.refreshToken
	c.token, c.refreshToken, c.tokenExpiresAt = "", "", time.Time{}
	if err := ClearToken(); err != nil {
		return err
	}
	if refreshToken == "" {
		return nil
	}
	status, body, err := c.postRefreshToken("/api/v1/auth/logout", refreshToken)
	if err != nil {
		return fmt.Errorf("local token cleared, but revoking the session failed: %w", err)
	}
	// 401 means that the session is already expired or revoked.
	if status != http.StatusOK && status != http.StatusUnauthorized {
		return fmt.Errorf("local token cleared, but revoking the session failed (HTTP %d): %s", status, body)
	}
	return nil
}

var errLoginRequired = errors.New("authentication required: please run 'gthulhu-cli auth login' to obtain a token")

const (
	// expiryLeeway refreshes a token that would expire in flight.
	expiryLeeway = 5 * time.Second
	// fallbackTokenTTL applies when the access token has no readable expiry.
	fallbackTokenTTL = time.Minute
)

func (c *Client) useStored(stored *TokenStorage) {
	c.token = stored.Token
	c.refreshToken = stored.RefreshToken
	c.tokenExpiresAt = stored.ExpiresAt
}

// setTokens adopts a token pair issued by the server and persists it.
func (c *Client) setTokens(data LoginData) {
	c.token = data.Token
	c.refreshToken = data.RefreshToken
	c.tokenExpiresAt = accessTokenExpiry(data.Token)

	err := SaveToken(&TokenStorage{
		Server:       c.baseURL,
		Token:        c.token,
		RefreshToken: c.refreshToken,
		ExpiresAt:    c.tokenExpiresAt,
	})
	if err != nil {
		// Log warning but don't fail the request
		fmt.Fprintf(os.Stderr, "Warning: failed to save token: %v\n", err)
	}
}

// accessTokenExpiry reads the exp claim of a JWT. The signature is not checked:
// the server decides whether the token is valid, this only tells when to refresh.
func accessTokenExpiry(token string) time.Time {
	fallback := time.Now().Add(fallbackTokenTTL)
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return fallback
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return fallback
	}
	var claims struct {
		Exp float64 `json:"exp"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.Exp <= 0 {
		return fallback
	}
	return time.Unix(int64(claims.Exp), 0)
}

func (c *Client) tokenFresh() bool {
	return c.token != "" && time.Now().Add(expiryLeeway).Before(c.tokenExpiresAt)
}

// ensureValidToken refreshes the access token if it is missing or expired.
func (c *Client) ensureValidToken() error {
	if c.tokenFresh() {
		return nil
	}
	return c.refresh()
}

// refresh exchanges the refresh token for a new token pair. The server accepts
// each refresh token only once, so the new pair is persisted right away.
func (c *Client) refresh() error {
	if c.refreshToken == "" {
		return errLoginRequired
	}
	status, body, err := c.postRefreshToken("/api/v1/auth/refresh", c.refreshToken)
	if err != nil {
		return fmt.Errorf("refresh token: %w", err)
	}
	if status == http.StatusUnauthorized {
		// Another gthulhu-cli process may have used this refresh token first.
		if c.adoptConcurrentRefresh() {
			return nil
		}
		return errLoginRequired
	}
	if status != http.StatusOK {
		return fmt.Errorf("refresh token failed (HTTP %d): %s", status, body)
	}
	var resp LoginResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("unmarshal refresh response: %w", err)
	}
	if !resp.Success || resp.Data.Token == "" {
		return fmt.Errorf("refresh token unsuccessful")
	}
	c.setTokens(resp.Data)
	return nil
}

// adoptConcurrentRefresh waits briefly for another process to store the token
// pair it obtained, and uses that pair.
func (c *Client) adoptConcurrentRefresh() bool {
	for range 5 {
		stored, err := LoadToken(c.baseURL)
		if err != nil || stored == nil {
			return false
		}
		if stored.RefreshToken != c.refreshToken {
			c.useStored(stored)
			return c.tokenFresh()
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

func (c *Client) postRefreshToken(path, refreshToken string) (int, []byte, error) {
	data, err := json.Marshal(RefreshTokenRequest{RefreshToken: refreshToken})
	if err != nil {
		return 0, nil, err
	}
	resp, err := c.httpClient.Post(c.baseURL+path, "application/json", bytes.NewReader(data))
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, body, err
}

// doRequest performs an authenticated HTTP request. If the server rejects the
// access token, for example because the clocks differ, it refreshes the token
// and retries once.
func (c *Client) doRequest(method, url string, body []byte) (*http.Response, error) {
	if !c.authEnabled {
		return c.send(method, url, body)
	}
	if err := c.ensureValidToken(); err != nil {
		return nil, err
	}
	resp, err := c.send(method, url, body)
	if err != nil || resp.StatusCode != http.StatusUnauthorized || c.refreshToken == "" {
		return resp, err
	}
	resp.Body.Close()
	if err := c.refresh(); err != nil {
		return nil, err
	}
	return c.send(method, url, body)
}

func (c *Client) send(method, url string, body []byte) (*http.Response, error) {
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.authEnabled {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	return c.httpClient.Do(req)
}

// ---------------------------------------------------------------------------
// Strategies
// ---------------------------------------------------------------------------

// GetStrategies fetches the current scheduling strategies created by the authenticated user.
func (c *Client) GetStrategies() (*ListSchedulerStrategiesResponse, error) {
	resp, err := c.doRequest("GET", c.baseURL+"/api/v1/strategies/self", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		var errResp ErrorResponse
		if json.Unmarshal(body, &errResp) == nil && errResp.Error != "" {
			return nil, fmt.Errorf("get strategies failed: %s", errResp.Error)
		}
		return nil, fmt.Errorf("get strategies failed (HTTP %d): %s", resp.StatusCode, string(body))
	}

	var result ListSchedulerStrategiesResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("unmarshal response: %w", err)
	}
	return &result, nil
}

// CreateStrategy creates a new scheduling strategy.
func (c *Client) CreateStrategy(req *CreateScheduleStrategyRequest) (*EmptyDataResponse, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	resp, err := c.doRequest("POST", c.baseURL+"/api/v1/strategies", data)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		var errResp ErrorResponse
		if json.Unmarshal(body, &errResp) == nil && errResp.Error != "" {
			return nil, fmt.Errorf("create strategy failed: %s", errResp.Error)
		}
		return nil, fmt.Errorf("create strategy failed (HTTP %d): %s", resp.StatusCode, string(body))
	}

	var result EmptyDataResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("unmarshal response: %w", err)
	}
	return &result, nil
}

// DeleteStrategy deletes a scheduling strategy.
func (c *Client) DeleteStrategy(strategyID string) (*EmptyDataResponse, error) {
	req := DeleteScheduleStrategyRequest{
		StrategyID: strategyID,
	}

	data, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	resp, err := c.doRequest("DELETE", c.baseURL+"/api/v1/strategies", data)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		var errResp ErrorResponse
		if json.Unmarshal(body, &errResp) == nil && errResp.Error != "" {
			return nil, fmt.Errorf("delete strategy failed: %s", errResp.Error)
		}
		return nil, fmt.Errorf("delete strategy failed (HTTP %d): %s", resp.StatusCode, string(body))
	}

	var result EmptyDataResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("unmarshal response: %w", err)
	}
	return &result, nil
}

// ---------------------------------------------------------------------------
// Metrics
// ---------------------------------------------------------------------------

// GetMetrics retrieves current scheduler metrics.
func (c *Client) GetMetrics() (*MetricsResponse, error) {
	resp, err := c.doRequest("GET", c.baseURL+"/api/v1/metrics", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	var result MetricsResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("unmarshal response: %w", err)
	}
	return &result, nil
}

// ---------------------------------------------------------------------------
// Nodes
// ---------------------------------------------------------------------------

// ListNodes retrieves all Kubernetes nodes.
func (c *Client) ListNodes() (*ListNodesResponse, error) {
	resp, err := c.doRequest("GET", c.baseURL+"/api/v1/nodes", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		var errResp ErrorResponse
		if json.Unmarshal(body, &errResp) == nil && errResp.Error != "" {
			return nil, fmt.Errorf("list nodes failed: %s", errResp.Error)
		}
		return nil, fmt.Errorf("list nodes failed (HTTP %d): %s", resp.StatusCode, string(body))
	}

	var result ListNodesResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("unmarshal response: %w", err)
	}
	return &result, nil
}

// GetNodePodPIDMapping retrieves pod-PID mappings for a specific node.
func (c *Client) GetNodePodPIDMapping(nodeID string) (*GetNodePodPIDMappingResponse, error) {
	url := fmt.Sprintf("%s/api/v1/nodes/%s/pods/pids", c.baseURL, nodeID)
	resp, err := c.doRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		var errResp ErrorResponse
		if json.Unmarshal(body, &errResp) == nil && errResp.Error != "" {
			return nil, fmt.Errorf("get node pod-PID mapping failed: %s", errResp.Error)
		}
		return nil, fmt.Errorf("get node pod-PID mapping failed (HTTP %d): %s", resp.StatusCode, string(body))
	}

	var result GetNodePodPIDMappingResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("unmarshal response: %w", err)
	}
	return &result, nil
}

// ---------------------------------------------------------------------------
// Pods
// ---------------------------------------------------------------------------

// GetPodPIDs retrieves the pod-to-PID mapping from the API.
// Note: This endpoint (/api/v1/pods/pids) is from the decisionmaker service.
// In Manager Mode, consider using GetNodePodPIDMapping() instead.
func (c *Client) GetPodPIDs() (*GetPodsPIDsResponse, error) {
	resp, err := c.doRequest("GET", c.baseURL+"/api/v1/pods/pids", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		var errResp ErrorResponse
		if json.Unmarshal(body, &errResp) == nil && errResp.Error != "" {
			return nil, fmt.Errorf("get pod PIDs failed: %s", errResp.Error)
		}
		return nil, fmt.Errorf("get pod PIDs failed (HTTP %d): %s", resp.StatusCode, string(body))
	}

	var result GetPodsPIDsResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("unmarshal response: %w", err)
	}
	return &result, nil
}
