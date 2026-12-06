package rest

import (
	"net/http"

	"github.com/Gthulhu/api/pkg/executionpolicy"
)

// PreviewExecutionPlans godoc
// @Summary Preview DRAExecutionPolicy plans on this node
// @Description Compiles the policy for the given Pods using this node's claim bindings, effective cpusets and NUMA topology. Writes nothing.
// @Tags ExecutionPolicies
// @Accept json
// @Produce json
// @Param request body executionpolicy.PreviewRequest true "Policy and workloads"
// @Success 200 {object} SuccessResponse[executionpolicy.NodePreview]
// @Router /api/v1/execution-plans/preview [post]
func (h *Handler) PreviewExecutionPlans(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req executionpolicy.PreviewRequest
	if err := h.JSONBind(r, &req); err != nil {
		h.ErrorResponse(ctx, w, http.StatusBadRequest, "Invalid request payload", err)
		return
	}
	result, err := h.Service.PreviewExecutionPlans(ctx, req)
	if err != nil {
		h.ErrorResponse(ctx, w, http.StatusBadRequest, "Failed to preview execution plans", err)
		return
	}
	h.JSONResponse(ctx, w, http.StatusOK, NewSuccessResponse(&result))
}
