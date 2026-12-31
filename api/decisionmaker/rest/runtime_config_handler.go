package rest

import (
	"net/http"

	"github.com/Gthulhu/api/decisionmaker/domain"
)

type ApplyRuntimeConfigRequest struct {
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

type RuntimeConfigStatusResponse struct {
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
}

func boolPtr(v bool) *bool {
	return &v
}

func (h *Handler) ApplyRuntimeConfig(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req ApplyRuntimeConfigRequest
	if err := h.JSONBind(r, &req); err != nil {
		h.ErrorResponse(ctx, w, http.StatusBadRequest, "Invalid request payload", err)
		return
	}

	err := h.Service.ApplyRuntimeConfig(ctx, domain.RuntimeSchedulerConfig{
		ConfigVersion:     req.ConfigVersion,
		Mode:              req.Mode,
		SchedulerName:     req.SchedulerName,
		SliceNsDefault:    req.SliceNsDefault,
		SliceNsMin:        req.SliceNsMin,
		KernelMode:        req.KernelMode,
		MaxTimeWatchdog:   req.MaxTimeWatchdog,
		EarlyProcessing:   req.EarlyProcessing,
		BuiltinIdle:       req.BuiltinIdle,
		SchedulerEnabled:  req.SchedulerEnabled,
		MonitoringEnabled: req.MonitoringEnabled,
	})
	if err != nil {
		h.ErrorResponse(ctx, w, http.StatusBadRequest, "Failed to apply runtime config", err)
		return
	}

	h.JSONResponse(ctx, w, http.StatusOK, NewSuccessResponse[EmptyResponse](nil))
}

func (h *Handler) GetRuntimeConfig(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	status := h.Service.GetRuntimeConfigStatus(ctx)
	resp := &RuntimeConfigStatusResponse{
		ConfigVersion:   status.ConfigVersion,
		Applied:         status.Applied,
		AppliedAt:       status.AppliedAt,
		RestartCount:    status.RestartCount,
		LastError:       status.LastError,
		ConfigAvailable: status.Config != nil,

		ForcedEEVDFFallback: status.ForcedEEVDFFallback,
	}
	if status.Config != nil {
		resp.Mode = status.Config.Mode
		resp.SchedulerName = status.Config.SchedulerName
		resp.SliceNsDefault = status.Config.SliceNsDefault
		resp.SliceNsMin = status.Config.SliceNsMin
		resp.KernelMode = boolPtr(status.Config.KernelMode)
		resp.MaxTimeWatchdog = boolPtr(status.Config.MaxTimeWatchdog)
		resp.EarlyProcessing = boolPtr(status.Config.EarlyProcessing)
		resp.BuiltinIdle = boolPtr(status.Config.BuiltinIdle)
		resp.SchedulerEnabled = boolPtr(status.Config.SchedulerEnabled)
		resp.MonitoringEnabled = boolPtr(status.Config.MonitoringEnabled)
	}
	h.JSONResponse(ctx, w, http.StatusOK, NewSuccessResponse(resp))
}
