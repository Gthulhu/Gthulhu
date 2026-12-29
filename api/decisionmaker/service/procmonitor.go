package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/Gthulhu/api/decisionmaker/domain"
)

// TaskSource enumerates the node's kernel scheduling entities. The Linux
// scheduler runs threads, not processes, so a node policy must see every
// thread (TID), not just the thread-group leader that /proc lists at top level.
type TaskSource interface {
	Snapshot(ctx context.Context) ([]domain.TaskInfo, error)
}

// procTaskSource implements TaskSource by walking /proc/<tgid>/task/<tid>.
type procTaskSource struct {
	rootDir string
}

// NewProcTaskSource creates a TaskSource backed by /proc scanning. An empty
// rootDir defaults to "/proc".
func NewProcTaskSource(rootDir string) TaskSource {
	if rootDir == "" {
		rootDir = "/proc"
	}
	return &procTaskSource{rootDir: rootDir}
}

// Snapshot walks every thread of every process. The top level of /proc lists
// only thread-group leaders (TGIDs); the threads live under
// /proc/<tgid>/task/<tid>, so a single-level scan misses every non-leader
// thread. A task that vanishes mid-scan (ENOENT/ESRCH) is skipped, but a real
// error such as EACCES or EIO is surfaced: an incomplete snapshot must not be
// mistaken for the full desired state.
func (p *procTaskSource) Snapshot(ctx context.Context) ([]domain.TaskInfo, error) {
	tgidEntries, err := os.ReadDir(p.rootDir)
	if err != nil {
		return nil, err
	}

	var tasks []domain.TaskInfo
	for _, tgidEntry := range tgidEntries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !tgidEntry.IsDir() {
			continue
		}
		tgid, err := strconv.Atoi(tgidEntry.Name())
		if err != nil {
			continue // non-numeric entries such as "acpi" or "bus"
		}

		tasks, err = appendThreadGroup(ctx, tasks, p.rootDir, tgid)
		if err != nil {
			return nil, err
		}
	}

	slices.SortFunc(tasks, func(a, b domain.TaskInfo) int {
		return cmp.Compare(a.TID, b.TID)
	})
	return tasks, nil
}

func appendThreadGroup(ctx context.Context, tasks []domain.TaskInfo, rootDir string, tgid int) ([]domain.TaskInfo, error) {
	taskDir := rootDir + "/" + strconv.Itoa(tgid) + "/task"
	tidEntries, err := os.ReadDir(taskDir)
	if err != nil {
		if isTransientProcError(err) {
			return tasks, nil // the process exited between the two reads
		}
		return nil, fmt.Errorf("read task dir for tgid %d: %w", tgid, err)
	}

	for _, tidEntry := range tidEntries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !tidEntry.IsDir() {
			continue
		}
		tid, err := strconv.Atoi(tidEntry.Name())
		if err != nil {
			continue
		}
		task, err := readTask(taskDir+"/"+tidEntry.Name(), tgid, tid)
		if err != nil {
			if isTransientProcError(err) {
				continue // the thread exited between readdir and read
			}
			return nil, fmt.Errorf("read metadata for tid %d: %w", tid, err)
		}
		tasks = append(tasks, task)
	}
	return tasks, nil
}

func readTask(dir string, tgid, tid int) (task domain.TaskInfo, err error) {
	comm, err := os.ReadFile(dir + "/comm")
	if err != nil {
		return task, err
	}
	stat, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return task, err
	}
	parsed, err := parseTaskStat(stat)
	if err != nil {
		return task, err
	}
	flags, startTime := parsed.flags, parsed.startTime
	cgroups, err := os.ReadFile(dir + "/cgroup")
	if err != nil {
		return task, err
	}
	task = domain.TaskInfo{
		TGID: tgid, TID: tid, Comm: strings.TrimSuffix(string(comm), "\n"),
		StartTime: startTime, KernelThread: flags&0x00200000 != 0, // PF_KTHREAD
	}
	// Prefer a hierarchy with a pod UID; otherwise use the unified (v2)
	// hierarchy or the first path on legacy (v1) machines. Independently,
	// remember the path in the hierarchy that carries the cpuset
	// controller: on v1 the hierarchies' paths can differ.
	podFound := false
	for line := range strings.SplitSeq(string(cgroups), "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		unified := parts[0] == "0" && parts[1] == ""
		if slices.Contains(strings.Split(parts[1], ","), "cpuset") || (unified && task.CpusetCgroupPath == "") {
			task.CpusetCgroupPath = parts[2]
		}
		if podFound {
			continue
		}
		if match := podRegex.FindStringSubmatch(parts[2]); match != nil {
			task.CgroupPath = parts[2]
			task.PodUID = strings.ReplaceAll(match[1], "_", "-")
			podFound = true
			continue
		}
		if task.CgroupPath == "" || unified {
			task.CgroupPath = parts[2]
		}
	}
	return task, nil
}

// isTransientProcError reports whether err is a task that vanished mid-scan
// (ENOENT/ESRCH); a permission or I/O error is not transient and must surface.
func isTransientProcError(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH)
}

type taskStat struct {
	ppid      int
	flags     uint64
	startTime uint64
}

// parseTaskStat parses /proc/<pid>/task/<tid>/stat. comm (field 2) can
// contain spaces and parentheses, so fields 3 onward start after the last
// ')' delimiting it.
func parseTaskStat(stat []byte) (taskStat, error) {
	end := strings.LastIndexByte(string(stat), ')')
	if end < 0 {
		return taskStat{}, fmt.Errorf("invalid task stat")
	}
	fields := strings.Fields(string(stat[end+1:]))
	if len(fields) < 20 {
		return taskStat{}, fmt.Errorf("invalid task stat")
	}
	ppid, err := strconv.Atoi(fields[1]) // field 4
	if err != nil {
		return taskStat{}, err
	}
	flags, err := strconv.ParseUint(fields[6], 10, 64) // field 9
	if err != nil {
		return taskStat{}, err
	}
	startTime, err := strconv.ParseUint(fields[19], 10, 64) // field 22
	if err != nil {
		return taskStat{}, err
	}
	return taskStat{ppid: ppid, flags: flags, startTime: startTime}, nil
}
