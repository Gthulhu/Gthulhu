package rest

import (
	"net/http"

	"github.com/Gthulhu/api/pkg/executionpolicy"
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
