package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/Gthulhu/api/decisionmaker/domain"
	"github.com/Gthulhu/api/pkg/executionpolicy"
	"k8s.io/apimachinery/pkg/types"
)

// PreviewExecutionPlans compiles a DRAExecutionPolicy for the given
// workloads on this node and returns the plans. It reads the node-local
// claim binding cache, the workloads' effective cpusets and the CPU-to-NUMA
// topology, and has no side effects: nothing is written to the scheduler or
// BPF maps and no state is persisted.
func (svc *Service) PreviewExecutionPlans(ctx context.Context, req executionpolicy.PreviewRequest) (executionpolicy.NodePreview, error) {
	node := localNodeName()
	result := executionpolicy.NodePreview{Node: node, Plans: []executionpolicy.ExecutionPlan{}, Skipped: []executionpolicy.SkippedWorkload{}}
	classes := svc.executionClasses()
	if err := executionpolicy.Validate(&req.Policy, classes); err != nil {
		return result, fmt.Errorf("invalid policy: %w", err)
	}
	if svc.taskSource == nil {
		return result, errors.New("task source is not configured")
	}

	state := svc.ClaimBindings()
	result.BindingsUsable = state.Usable
	if !state.Usable {
		result.Warnings = append(result.Warnings, "claim bindings are not usable (not synced or stale); plans fall back")
	}

	tasks, err := svc.taskSource.Snapshot(ctx)
	if err != nil {
		return result, fmt.Errorf("snapshot tasks: %w", err)
	}
	cgroupsByPod := make(map[types.UID]map[string]struct{})
	for _, task := range tasks {
		if task.PodUID == "" {
			continue
		}
		uid := types.UID(task.PodUID)
		if cgroupsByPod[uid] == nil {
			cgroupsByPod[uid] = make(map[string]struct{})
		}
		// An empty cpuset path is kept: it makes the Pod's cpuset unknown
		// rather than silently narrower.
		cgroupsByPod[uid][task.CpusetCgroupPath] = struct{}{}
	}

	topology, err := readCPUToNUMA(hostSysfsRoot())
	if err != nil {
		topology = nil
		result.Warnings = append(result.Warnings, fmt.Sprintf("CPU-to-NUMA topology unknown: %v", err))
	}

	adapters := svc.WorkloadAdapters()
	if len(adapters.Names()) == 0 {
		result.Warnings = append(result.Warnings, "no workload adapters registered; plans have no task assignments")
	}

	now := time.Now()
	var plans []*executionpolicy.ExecutionPlan
	for _, w := range req.Workloads {
		cgroups := cgroupsByPod[w.PodUID]
		if len(cgroups) == 0 {
			result.Skipped = append(result.Skipped, executionpolicy.SkippedWorkload{
				PodUID: w.PodUID, Name: w.Name, Reason: "no tasks of this Pod are running on the node"})
			continue
		}
		cpus, perCgroup, cpuErr := podEffectiveCPUs(cgroups)
		plan, err := executionpolicy.Compile(executionpolicy.CompileInput{
			Policy: &req.Policy,
			Workload: executionpolicy.Workload{
				PodUID: w.PodUID, Namespace: w.Namespace, NodeName: node, Labels: w.Labels,
				AllocatedCPUs: cpus, CPUToNUMA: topology,
			},
			Bindings:       state.Snapshot.Bindings,
			BindingsSynced: state.Usable,
			Classes:        classes,
			Now:            now,
		})
		if err != nil {
			result.Skipped = append(result.Skipped, executionpolicy.SkippedWorkload{PodUID: w.PodUID, Name: w.Name, Reason: err.Error()})
			continue
		}
		if cpuErr != nil {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf("allocated cpuset unknown: %v", cpuErr))
		}
		if plan.State == executionpolicy.PlanReady {
			// Exposing a plan through preview is what requirePreview
			// waits for before the same plan may be applied.
			svc.executionPlans.markPreviewed(plan.Fingerprint())
			podTasks := tasksOfPod(tasks, w.PodUID)
			matches, err := adapters.MatchAll(ctx, taskIdentities(podTasks))
			if err != nil {
				plan.Warnings = append(plan.Warnings, fmt.Sprintf("workload adapters failed: %v", err))
				matches = nil
			}
			executionpolicy.AssignTasks(plan, executionpolicy.AssignInput{Tasks: podTasks, Matches: matches, TaskCPUs: perCgroup})
		}
		plans = append(plans, plan)
	}
	for _, plan := range plans {
		result.Plans = append(result.Plans, *plan)
	}
	return result, nil
}

func tasksOfPod(tasks []domain.TaskInfo, pod types.UID) []domain.TaskInfo {
	var result []domain.TaskInfo
	for _, t := range tasks {
		if types.UID(t.PodUID) == pod {
			result = append(result, t)
		}
	}
	return result
}

func taskIdentities(tasks []domain.TaskInfo) []domain.TaskIdentity {
	ids := make([]domain.TaskIdentity, 0, len(tasks))
	for _, t := range tasks {
		ids = append(ids, domain.TaskIdentity{TGID: t.TGID, TID: t.TID, Starttime: t.StartTime, Comm: t.Comm})
	}
	return ids
}

// podEffectiveCPUs is the union of the effective cpusets of the Pod's
// containers, plus each container's own cpuset. If any container's cpuset
// cannot be read the union is nil (unknown), never a guess.
func podEffectiveCPUs(cgroups map[string]struct{}) ([]int, map[string][]int, error) {
	paths := make([]string, 0, len(cgroups))
	for p := range cgroups {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	root := hostCgroupRoot()
	union := make(map[int]struct{})
	perCgroup := make(map[string][]int, len(paths))
	for _, p := range paths {
		cpus, err := readEffectiveCPUs(root, p)
		if err != nil {
			return nil, perCgroup, err
		}
		perCgroup[p] = cpus
		for _, c := range cpus {
			union[c] = struct{}{}
		}
	}
	result := make([]int, 0, len(union))
	for c := range union {
		result = append(result, c)
	}
	sort.Ints(result)
	return result, perCgroup, nil
}
