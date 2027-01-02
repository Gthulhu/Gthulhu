package rest

import (
	"context"
	"net/http"

	"github.com/Gthulhu/api/manager/domain"
)

type eventStreamService interface {
	StreamEvents(ctx context.Context, claims *domain.Claims, w http.ResponseWriter) error
}

// StreamEvents godoc
// @Summary Stream live dashboard events (SSE)
// @Description Opens a Server-Sent Events stream. The first event is always `snapshot` with the current status of all nodes the user may read, followed by change events and `: ping` heartbeats every 15 seconds. The stream is filtered by the user's read permissions and closed when access is revoked or after 30 minutes. The `Last-Event-ID` header is ignored; reconnect to receive a fresh snapshot.
// @Tags Events
// @Produce text/event-stream
// @Security BearerAuth
// @Success 200 {string} string "SSE stream of event types: snapshot, scheduler.status, scheduler.restarted, scheduler.unavailable, scheduler.fallback, decision_maker.connection, node.readiness, runtime_config.applied, runtime_config.failed, resource.changed"
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Router /api/v1/events [get]
func (h *Handler) StreamEvents(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims, ok := h.GetClaimsFromContext(ctx)
	if !ok {
		h.ErrorResponse(ctx, w, http.StatusUnauthorized, "Unauthorized", nil)
		return
	}
	svc, ok := h.Svc.(eventStreamService)
	if !ok {
		h.ErrorResponse(ctx, w, http.StatusNotImplemented, "Event stream is not enabled", nil)
		return
	}
	if err := svc.StreamEvents(ctx, &claims, w); err != nil {
		h.HandleError(ctx, w, err)
	}
}

// CloseEventStreams asks the service to close every open SSE stream before the
// HTTP server starts shutting down.
func (h *Handler) CloseEventStreams() {
	if h == nil || h.Svc == nil {
		return
	}
	if closer, ok := h.Svc.(interface{ CloseEvents() }); ok {
		closer.CloseEvents()
	}
}
