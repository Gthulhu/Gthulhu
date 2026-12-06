package rest

import (
	"net/http"

	"github.com/Gthulhu/api/pkg/executionpolicy"
)

// PreviewDRAExecutionPolicy godoc
// @Summary Preview a DRAExecutionPolicy
// @Description Selects the Pods the policy applies to and returns the execution plans each node's Decision Maker would compile. Nothing is stored or applied.
// @Tags ExecutionPolicies
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body executionpolicy.DRAExecutionPolicy true "DRAExecutionPolicy (scheduling.gthulhu.io/v1alpha1)"
// @Success 200 {object} SuccessResponse[executionpolicy.ClusterPreview]
// @Failure 400 {object} ErrorResponse
// @Router /api/v1/dra-execution-policies/preview [post]
func (h *Handler) PreviewDRAExecutionPolicy(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var policy executionpolicy.DRAExecutionPolicy
	if err := h.JSONBind(r, &policy); err != nil {
		h.ErrorResponse(ctx, w, http.StatusBadRequest, "Invalid request body", err)
		return
	}
	preview, err := h.Svc.PreviewDRAExecutionPolicy(ctx, &policy)
	if err != nil {
		h.HandleError(ctx, w, err)
		return
	}
	h.JSONResponse(ctx, w, http.StatusOK, NewSuccessResponse(preview))
}
