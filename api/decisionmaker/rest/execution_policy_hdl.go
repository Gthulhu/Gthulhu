package rest

import (
	"net/http"

	"github.com/Gthulhu/api/decisionmaker/service"
	"github.com/Gthulhu/api/pkg/executionpolicy"
	"github.com/Gthulhu/api/pkg/executionpolicy/controller"
)

// SetExecutionPolicies godoc
// @Summary Replace this node's DRAExecutionPolicies
// @Description Stores the complete set of policies (with the Pods they select on this node) pushed by the Manager.
// @Tags ExecutionPolicies
// @Accept json
// @Produce json
// @Param request body executionpolicy.NodePolicySet true "Policies"
// @Success 200 {object} SuccessResponse[EmptyResponse]
// @Router /api/v1/execution-policies [put]
func (h *Handler) SetExecutionPolicies(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var set executionpolicy.NodePolicySet
	if err := h.JSONBind(r, &set); err != nil {
		h.ErrorResponse(ctx, w, http.StatusBadRequest, "Invalid request payload", err)
		return
	}
	if err := h.Service.SetExecutionPolicies(ctx, set); err != nil {
		h.ErrorResponse(ctx, w, http.StatusBadRequest, "Rejected execution policies", err)
		return
	}
	h.JSONResponse(ctx, w, http.StatusOK, NewSuccessResponse[EmptyResponse](nil))
}

// ListExecutionPlans godoc
// @Summary List this node's compiled execution plans
// @Tags ExecutionPolicies
// @Produce json
// @Success 200 {object} SuccessResponse[[]executionpolicy.ExecutionPlan]
// @Router /api/v1/execution-plans [get]
func (h *Handler) ListExecutionPlans(w http.ResponseWriter, r *http.Request) {
	plans := h.Service.ExecutionPlans()
	h.JSONResponse(r.Context(), w, http.StatusOK, NewSuccessResponse(&plans))
}

// ListControllerDecisions godoc
// @Summary List recent Phase 6 runtime controller decisions on this node
// @Tags ExecutionPolicies
// @Produce json
// @Success 200 {object} SuccessResponse[[]controller.Decision]
// @Router /api/v1/execution-plans/decisions [get]
func (h *Handler) ListControllerDecisions(w http.ResponseWriter, r *http.Request) {
	decisions := h.Service.ControllerDecisions()
	h.JSONResponse(r.Context(), w, http.StatusOK, NewSuccessResponse(&decisions))
}

// SetRuntimeController godoc
// @Summary Configure this node's bounded runtime controller
// @Description Replaces the execution class table, rules and measurement thresholds pushed by the Manager.
// @Description Unrelated to /runtime-config, which holds the scheduler daemon's settings.
// @Tags ExecutionPolicies
// @Accept json
// @Produce json
// @Param request body controller.Config true "Runtime controller config"
// @Success 200 {object} SuccessResponse[EmptyResponse]
// @Failure 400 {object} ErrorResponse
// @Router /api/v1/runtime-controller [put]
func (h *Handler) SetRuntimeController(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var cfg controller.Config
	if err := h.JSONBind(r, &cfg); err != nil {
		h.ErrorResponse(ctx, w, http.StatusBadRequest, "Invalid request payload", err)
		return
	}
	if err := h.Service.ApplyRuntimeController(service.RuntimeControllerConfig{
		Classes: cfg.ClassTable(),
		Rules:   cfg.Rules,
		Measure: cfg.Measure,
	}); err != nil {
		h.ErrorResponse(ctx, w, http.StatusBadRequest, "Rejected runtime controller config: "+err.Error(), err)
		return
	}
	h.JSONResponse(ctx, w, http.StatusOK, NewSuccessResponse[EmptyResponse](nil))
}

// GetRuntimeController godoc
// @Summary Get this node's bounded runtime controller config
// @Description Returns the config this node runs with: the last applied one, or the defaults if none was received since startup.
// @Tags ExecutionPolicies
// @Produce json
// @Success 200 {object} SuccessResponse[controller.Config]
// @Router /api/v1/runtime-controller [get]
func (h *Handler) GetRuntimeController(w http.ResponseWriter, r *http.Request) {
	cfg := h.Service.RuntimeController()
	h.JSONResponse(r.Context(), w, http.StatusOK, NewSuccessResponse(&controller.Config{
		Classes: controller.FromClassTable(cfg.Classes),
		Rules:   cfg.Rules,
		Measure: cfg.Measure,
	}))
}
