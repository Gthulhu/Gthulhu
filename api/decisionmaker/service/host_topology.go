package service

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// hostCgroupRoot and hostSysfsRoot locate the host's cgroup and sysfs trees.
// The Decision Maker reads task cgroup paths from the host /proc, so these
// must be the host's views (override when they are mounted elsewhere).
func hostCgroupRoot() string {
	if root := os.Getenv("GTHULHU_HOST_CGROUP_ROOT"); root != "" {
		return root
	}
	return "/sys/fs/cgroup"
}

func hostSysfsRoot() string {
	if root := os.Getenv("GTHULHU_HOST_SYSFS_ROOT"); root != "" {
		return root
	}
	return "/sys"
}

// parseCPUList parses the kernel cpulist format ("0-3,8,10-11").
func parseCPUList(s string) ([]int, error) {
	s = strings.TrimSpace(s)
	cpus := []int{}
	if s == "" {
		return cpus, nil
	}
	for part := range strings.SplitSeq(s, ",") {
		lo, hi, isRange := strings.Cut(part, "-")
		start, err := strconv.Atoi(lo)
		if err != nil {
			return nil, fmt.Errorf("invalid cpulist %q", s)
		}
		end := start
		if isRange {
			if end, err = strconv.Atoi(hi); err != nil || end < start {
				return nil, fmt.Errorf("invalid cpulist %q", s)
			}
		}
		for c := start; c <= end; c++ {
			cpus = append(cpus, c)
		}
	}
	return cpus, nil
}

// readEffectiveCPUs returns the effective cpuset of a cgroup, given its path
// as shown in /proc/<tid>/cgroup. It tries cgroup v2, then the v1 cpuset
// hierarchy. A path outside the reader's cgroup namespace ("/..") cannot be
// resolved and is reported as an error, never guessed.
func readEffectiveCPUs(root, cgroupPath string) ([]int, error) {
	if cgroupPath == "" || !strings.HasPrefix(cgroupPath, "/") || strings.Contains(cgroupPath, "..") {
		return nil, fmt.Errorf("cgroup path %q cannot be resolved", cgroupPath)
	}
	candidates := []string{
		filepath.Join(root, cgroupPath, "cpuset.cpus.effective"),
		filepath.Join(root, "cpuset", cgroupPath, "cpuset.effective_cpus"),
	}
	for _, file := range candidates {
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		return parseCPUList(string(data))
	}
	return nil, fmt.Errorf("no effective cpuset for cgroup %q", cgroupPath)
}

// readCPUToNUMA maps every online CPU to its NUMA node.
func readCPUToNUMA(sysfsRoot string) (map[int]int, error) {
	dirs, err := filepath.Glob(filepath.Join(sysfsRoot, "devices/system/node/node[0-9]*"))
	if err != nil || len(dirs) == 0 {
		return nil, fmt.Errorf("no NUMA nodes under %s", sysfsRoot)
	}
	sort.Strings(dirs)
	topology := make(map[int]int)
	for _, dir := range dirs {
		node, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(dir), "node"))
		if err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, "cpulist"))
		if err != nil {
			return nil, err
		}
		cpus, err := parseCPUList(string(data))
		if err != nil {
			return nil, err
		}
		for _, cpu := range cpus {
			topology[cpu] = node
		}
	}
	return topology, nil
}
