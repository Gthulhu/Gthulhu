package scx

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
)

// TaskState captures the /proc/<tid>/stat fields needed for identity checks
// and sleeping-thread withdrawal handling.
type TaskState struct {
	State     byte
	StartTime uint64
}

// IsRunnable reports whether a /proc/<tid>/stat process state represents a
// currently running or runnable task.
func IsRunnable(state byte) bool {
	return state == 'R'
}

// ReadTaskState reads /proc/<tid>/stat under procRoot. A missing TID returns
// an error wrapping fs.ErrNotExist.
func ReadTaskState(procRoot string, tid int) (TaskState, error) {
	if procRoot == "" {
		procRoot = "/proc"
	}
	statBytes, err := os.ReadFile(procRoot + "/" + strconv.Itoa(tid) + "/stat")
	if err != nil {
		return TaskState{}, err
	}
	state, startTime, err := parseProcStat(statBytes)
	if err != nil {
		return TaskState{}, err
	}
	return TaskState{
		State:     state,
		StartTime: startTime,
	}, nil
}

// ReadTaskStartTime reads /proc/<tid>/stat field 22 under procRoot.
func ReadTaskStartTime(procRoot string, tid int) (uint64, error) {
	ts, err := ReadTaskState(procRoot, tid)
	if err != nil {
		return 0, err
	}
	return ts.StartTime, nil
}

// parseProcStat extracts field 3 (state) and field 22 (starttime) from a
// /proc/<tid>/stat line. comm (field 2) may contain spaces and parentheses, so
// fields 3 onward begin after the last ')'.
func parseProcStat(stat []byte) (byte, uint64, error) {
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 {
		return 0, 0, fmt.Errorf("invalid task stat")
	}
	fields := bytes.Fields(stat[end+1:])
	if len(fields) < 20 || len(fields[0]) == 0 {
		return 0, 0, fmt.Errorf("invalid task stat")
	}
	startTime, err := strconv.ParseUint(string(fields[19]), 10, 64)
	if err != nil {
		return 0, 0, err
	}
	return fields[0][0], startTime, nil
}
