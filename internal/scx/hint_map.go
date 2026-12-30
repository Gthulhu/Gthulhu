package scx

import "errors"

// TaskHintValue matches struct task_hint in scx_layered/src/bpf/main.bpf.c:
//
//	struct task_hint {
//	    u64 hint;
//	    u64 __reserved[3];
//	};
type TaskHintValue struct {
	Hint     uint64
	Reserved [3]uint64
}

const taskHintValueSize = 32

// ErrTaskIdentityMismatch is returned when a TID's /proc/<tid>/stat start time
// does not match the strategy's expected start time while holding its pidfd.
var ErrTaskIdentityMismatch = errors.New("task start time mismatch")

// HintStore abstracts operations on scx_layered_task_hint_map
// (BPF_MAP_TYPE_TASK_STORAGE keyed by thread pidfd).
type HintStore interface {
	SetHint(tid int, startTime uint64, hint uint64) error
	GetHint(tid int, startTime uint64) (uint64, bool, error)
	DeleteHint(tid int, startTime uint64) error
	Close() error
}

// LayerObserver optionally reports a thread's current scx_layered layer_id.
// Returning (0, false, nil) indicates layer observation is unavailable on this
// kernel and the reconciler should fall back to schedstat/state checks.
type LayerObserver interface {
	CurrentLayer(tid int, startTime uint64) (layerID uint32, ok bool, err error)
}
