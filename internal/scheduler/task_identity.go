package scheduler

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
)

// procRoot is where task start times are read from. The scheduler runs in
// the host PID namespace, so TIDs from the Decision Maker resolve here.
var procRoot = "/proc"

// readTaskStartTime returns /proc/<tid>/stat field 22 (start time in clock
// ticks since boot). A missing TID yields an error wrapping fs.ErrNotExist.
func readTaskStartTime(tid int) (uint64, error) {
	data, err := os.ReadFile(procRoot + "/" + strconv.Itoa(tid) + "/stat")
	if err != nil {
		return 0, err
	}
	return parseStatStartTime(data)
}

// parseStatStartTime extracts field 22 from a stat line. comm (field 2) may
// contain spaces and parentheses, so fields 3 onward start after the last
// ')'.
func parseStatStartTime(stat []byte) (uint64, error) {
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 {
		return 0, fmt.Errorf("invalid task stat")
	}
	fields := bytes.Fields(stat[end+1:])
	if len(fields) < 20 {
		return 0, fmt.Errorf("invalid task stat")
	}
	return strconv.ParseUint(string(fields[19]), 10, 64)
}
