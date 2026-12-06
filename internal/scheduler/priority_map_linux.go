package scheduler

/*
#include "wrapper.h"
#include <errno.h>
#include <bpf/libbpf.h>

// Use the same loaded skeleton and maps as qumun's update/delete helpers.
// In particular, never discover maps by their (possibly truncated) names.
static int read_priority_slice(u32 key, u64 *slice) {
	if (!global_obj || !global_obj->maps.priority_tasks)
		return -EBADF;
	return bpf_map__lookup_elem(global_obj->maps.priority_tasks,
		&key, sizeof(key), slice, sizeof(*slice), 0);
}

// which: 0 = priority_tasks (slice), 1 = priority_tasks_prio (level).
// prev == NULL starts the iteration. Returns 0, -ENOENT at the end, or
// another negative errno.
static int next_priority_key(int which, const u32 *prev, u32 *next) {
	if (!global_obj)
		return -EBADF;
	struct bpf_map *map = which == 0 ? global_obj->maps.priority_tasks
					 : global_obj->maps.priority_tasks_prio;
	if (!map)
		return -EBADF;
	return bpf_map__get_next_key(map, prev, next, sizeof(*next));
}

static int read_priority_level(u32 key, u32 *level) {
	if (!global_obj || !global_obj->maps.priority_tasks_prio)
		return -EBADF;
	return bpf_map__lookup_elem(global_obj->maps.priority_tasks_prio,
		&key, sizeof(key), level, sizeof(*level), 0);
}
*/
import "C"

import (
	"errors"
	"fmt"
	"syscall"
)

func readPriorityTask(key uint32) (priorityTaskReadback, error) {
	var slice C.u64
	var level C.u32
	slicePresent, sliceErr := priorityLookupResult("priority_tasks", C.read_priority_slice(C.u32(key), &slice))
	levelPresent, levelErr := priorityLookupResult("priority_tasks_prio", C.read_priority_level(C.u32(key), &level))
	return priorityTaskReadback{
		slicePresent: slicePresent,
		levelPresent: levelPresent,
		slice:        uint64(slice),
		level:        uint32(level),
	}, errors.Join(sliceErr, levelErr)
}

// maxPriorityMapScan bounds one iteration. Keys deleted while iterating can
// restart get_next_key from the beginning, so an unbounded loop could spin.
const maxPriorityMapScan = 1 << 20

// listPriorityKeys returns the union of keys in both loaded priority maps.
func listPriorityKeys() (map[uint32]struct{}, error) {
	keys := make(map[uint32]struct{})
	for which, name := range []string{"priority_tasks", "priority_tasks_prio"} {
		var next C.u32
		ret := C.next_priority_key(C.int(which), nil, &next)
		for n := 0; ret == 0; n++ {
			if n >= maxPriorityMapScan {
				return nil, fmt.Errorf("iterate %s: more than %d keys", name, maxPriorityMapScan)
			}
			keys[uint32(next)] = struct{}{}
			prev := next
			ret = C.next_priority_key(C.int(which), &prev, &next)
		}
		if ret != -C.ENOENT {
			return nil, fmt.Errorf("iterate %s: %w", name, syscall.Errno(-ret))
		}
	}
	return keys, nil
}

func priorityLookupResult(name string, ret C.int) (bool, error) {
	switch ret {
	case 0:
		return true, nil
	case -C.ENOENT:
		return false, nil
	default:
		return false, fmt.Errorf("read %s: %w", name, syscall.Errno(-ret))
	}
}
