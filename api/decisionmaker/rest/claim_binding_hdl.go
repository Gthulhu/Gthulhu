package rest

import (
	"net/http"

	"github.com/Gthulhu/api/decisionmaker/domain"
)

// ReplaceClaimBindings godoc
// @Summary Replace this node's ResourceClaim bindings
// @Description Stores a complete node-scoped snapshot of DRA allocations, replacing the previous one.
// @Tags ClaimBindings
// @Accept json
// @Produce json
// @Param request body domain.ClaimBindingSnapshot true "Snapshot"
// @Success 200 {object} SuccessResponse[EmptyResponse]
// @Router /api/v1/claim-bindings [put]
func (h *Handler) ReplaceClaimBindings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var snapshot domain.ClaimBindingSnapshot
	if err := h.JSONBind(r, &snapshot); err != nil {
		h.ErrorResponse(ctx, w, http.StatusBadRequest, "Invalid request payload", err)
		return
	}
	if err := h.Service.ReplaceClaimBindings(ctx, snapshot); err != nil {
		h.ErrorResponse(ctx, w, http.StatusBadRequest, "Rejected claim bindings", err)
		return
	}
	h.JSONResponse(ctx, w, http.StatusOK, NewSuccessResponse[EmptyResponse](nil))
}

// GetClaimBindings godoc
// @Summary Get this node's ResourceClaim bindings
// @Description Returns the cached snapshot and whether it is usable (synced and not stale).
// @Tags ClaimBindings
// @Produce json
// @Success 200 {object} SuccessResponse[domain.ClaimBindingState]
// @Router /api/v1/claim-bindings [get]
func (h *Handler) GetClaimBindings(w http.ResponseWriter, r *http.Request) {
	state := h.Service.ClaimBindings()
	h.JSONResponse(r.Context(), w, http.StatusOK, NewSuccessResponse(&state))
}
