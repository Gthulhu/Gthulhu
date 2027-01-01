package rest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/Gthulhu/api/config"
	"github.com/Gthulhu/api/decisionmaker/service"
	"github.com/Gthulhu/api/manager/errs"
	"github.com/Gthulhu/api/pkg/dmauth"
	"github.com/Gthulhu/api/pkg/logger"
	"github.com/Gthulhu/api/pkg/middleware"
	"github.com/Gthulhu/api/pkg/version"
	"github.com/labstack/echo/v4"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.uber.org/fx"
)

// ErrorResponse represents error response structure
type ErrorResponse struct {
	Success bool   `json:"success"`
	Error   string `json:"error"`
}

// EmptyResponse is used for endpoints that return no data payload.
type EmptyResponse struct{}

// VersionResponse describes the version endpoint payload.
type VersionResponse struct {
	Message   string `json:"message"`
	Version   string `json:"version"`
	Endpoints string `json:"endpoints"`
}

// HealthResponse describes the health check payload.
type HealthResponse struct {
	Status    string `json:"status"`
	Timestamp string `json:"timestamp"`
	Service   string `json:"service"`
}

func NewSuccessResponse[T any](data *T) SuccessResponse[T] {
	return SuccessResponse[T]{
		Success:   true,
		Data:      data,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// SuccessResponse represents the success response structure
type SuccessResponse[T any] struct {
	Success   bool   `json:"success"`
	Data      *T     `json:"data,omitempty"`
	Timestamp string `json:"timestamp"`
}

type Params struct {
	fx.In
	Service     *service.Service
	TokenConfig config.TokenConfig
}

func NewHandler(params Params) (*Handler, error) {
	return &Handler{
		Service:     params.Service,
		TokenConfig: params.TokenConfig,
	}, nil
}

type Handler struct {
	Service     *service.Service
	TokenConfig config.TokenConfig
}

func (h *Handler) JSONResponse(ctx context.Context, w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	err := json.NewEncoder(w).Encode(data)
	if err != nil {
		logger.Logger(ctx).Error().Err(err).Msg("Failed to encode JSON response")
		http.Error(w, "Failed to encode JSON response", http.StatusInternalServerError)
	}
}

func (h *Handler) JSONBind(r *http.Request, dst any) error {
	decoder := json.NewDecoder(r.Body)
	err := decoder.Decode(dst)
	if err != nil {
		return err
	}
	return nil
}

func (h *Handler) HandleError(ctx context.Context, w http.ResponseWriter, err error) {
	httpErr, ok := errs.IsHTTPStatusError(err)
	if ok {
		h.ErrorResponse(ctx, w, httpErr.StatusCode, httpErr.Message, httpErr.OriginalErr)
		return
	}
	h.ErrorResponse(ctx, w, http.StatusInternalServerError, "Internal Server Error", err)
}

func (h *Handler) ErrorResponse(ctx context.Context, w http.ResponseWriter, status int, errMsg string, err error) {
	if err != nil {
		if status >= 500 {
			logger.Logger(ctx).Error().Err(err).Msg(errMsg)
		} else {
			logger.Logger(ctx).Warn().Err(err).Msg(errMsg)
		}
	}
	resp := ErrorResponse{
		Success: false,
		Error:   errMsg,
	}
	h.JSONResponse(ctx, w, status, resp)
}

// Version godoc
// @Summary Get service version
// @Description Returns service version and exposed endpoints.
// @Tags System
// @Produce json
// @Success 200 {object} VersionResponse
// @Router /version [get]
func (h *Handler) Version(w http.ResponseWriter, r *http.Request) {
	response := VersionResponse{
		Message:   "BSS Metrics API Server",
		Version:   version.Version,
		Endpoints: "/health, /version, POST_/api/v1/intents, GET_/api/v1/scheduling/strategies",
	}
	h.JSONResponse(r.Context(), w, http.StatusOK, response)
}

// HealthCheck godoc
// @Summary Health check
// @Description Basic health check for readiness probes.
// @Tags System
// @Produce json
// @Success 200 {object} HealthResponse
// @Router /health [get]
func (h *Handler) HealthCheck(w http.ResponseWriter, r *http.Request) {
	response := HealthResponse{
		Status:    "healthy",
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Service:   "BSS Metrics API Server",
	}
	h.JSONResponse(r.Context(), w, http.StatusOK, response)
}

func (h *Handler) SetupRoutes(engine *echo.Echo) error {
	auth, err := newAuthMiddleware(h.TokenConfig)
	if err != nil {
		return fmt.Errorf("set up Decision Maker authentication: %w", err)
	}
	manager := echo.WrapMiddleware(auth(dmauth.Manager))
	managerOrScheduler := echo.WrapMiddleware(auth(dmauth.Manager, dmauth.Scheduler))

	engine.GET("/health", h.echoHandler(h.HealthCheck))
	engine.GET("/version", h.echoHandler(h.Version))

	api := engine.Group("/api", echo.WrapMiddleware(middleware.LoggerMiddleware))
	// v1 routes
	{
		apiV1 := api.Group("/v1")
		// The scheduler only reads strategies and reports metrics.
		apiV1.POST("/intents", h.echoHandler(h.HandleIntents), manager)
		apiV1.GET("/intents/merkle", h.echoHandler(h.GetIntentMerkleRoot), manager)
		apiV1.DELETE("/intents", h.echoHandler(h.DeleteIntent), manager)
		apiV1.GET("/scheduling/strategies", h.echoHandler(h.ListIntents), managerOrScheduler)
		// node-level scheduling policy routes
		apiV1.POST("/node-intents", h.echoHandler(h.HandleNodePolicies), manager)
		apiV1.GET("/node-intents/merkle", h.echoHandler(h.GetNodePolicyMerkleRoot), manager)
		apiV1.DELETE("/node-intents", h.echoHandler(h.DeleteNodePolicy), manager)
		apiV1.POST("/node-scheduling-policies/preview", h.echoHandler(h.PreviewNodePolicy), manager)
		// DRA ResourceClaim bindings for this node (pushed by the Manager)
		apiV1.PUT("/claim-bindings", h.echoHandler(h.ReplaceClaimBindings), manager)
		apiV1.GET("/claim-bindings", h.echoHandler(h.GetClaimBindings), manager)
		// DRAExecutionPolicy plan preview (no side effects)
		apiV1.POST("/execution-plans/preview", h.echoHandler(h.PreviewExecutionPlans), manager)
		apiV1.PUT("/execution-policies", h.echoHandler(h.SetExecutionPolicies), manager)
		apiV1.GET("/execution-plans", h.echoHandler(h.ListExecutionPlans), manager)
		apiV1.GET("/execution-plans/decisions", h.echoHandler(h.ListControllerDecisions), manager)
		// bounded runtime controller config (pushed by the Manager)
		apiV1.PUT("/runtime-controller", h.echoHandler(h.SetRuntimeController), manager)
		apiV1.GET("/runtime-controller", h.echoHandler(h.GetRuntimeController), manager)
		apiV1.POST("/metrics", h.echoHandler(h.UpdateMetrics), managerOrScheduler)
		apiV1.POST("/runtime-config", h.echoHandler(h.ApplyRuntimeConfig), manager)
		apiV1.GET("/runtime-config", h.echoHandler(h.GetRuntimeConfig), manager)
		// pod routes
		apiV1.GET("/pods/pids", h.echoHandler(h.GetPodsPIDs), manager)
	}

	// set up prometheus metrics endpoint
	{
		engine.GET("/metrics", echo.WrapHandler(promhttp.Handler()))
	}
	return nil
}

func (h *Handler) echoHandler(handlerFunc func(w http.ResponseWriter, r *http.Request)) echo.HandlerFunc {
	return echo.WrapHandler(http.HandlerFunc(handlerFunc))
}
