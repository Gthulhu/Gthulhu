package executionpolicy

import (
	"fmt"
	"sort"
	"time"

	dmdomain "github.com/Gthulhu/api/decisionmaker/domain"
	"k8s.io/apimachinery/pkg/types"
)

// TaskAssignment binds one concrete task of the plan's Pod to a role of the
// plan. It is what a runtime apply path turns into a scheduler strategy.
type TaskAssignment struct {
	TGID       int    `json:"tgid"`
	TID        int    `json:"tid"`
	StartTime  uint64 `json:"startTime"`
	Comm       string `json:"comm"`
	CgroupPath string `json:"cgroupPath"`
	// CpusetCgroupPath keys the task's own container cpuset (TaskCPUs).
	CpusetCgroupPath string `json:"cpusetCgroupPath,omitempty"`

	Role           string         `json:"role"`
	RegisteredRole string         `json:"registeredRole"`
	ExecutionClass ExecutionClass `json:"executionClass"`
	Priority       int            `json:"priority"`
	TimeSliceNs    int64          `json:"timeSliceNs"`
	// PreferredCPUs is the role's preference narrowed to the task's own
	// container cpuset, so it is a subset of both.
	PreferredCPUs  []int      `json:"preferredCPUs,omitempty"`
	BoostExpiresAt *time.Time `json:"boostExpiresAt,omitempty"`

	// Adapter, Confidence, Evidence and Reason are the provenance of the
	// role match.
	Adapter    string                   `json:"adapter"`
	Confidence dmdomain.MatchConfidence `json:"confidence"`
	Evidence   []dmdomain.Evidence      `json:"evidence,omitempty"`
	Reason     string                   `json:"reason"`
}

// AssignmentConflict reports a task that more than one role (in this plan,
// or across plans) claimed, and how it was resolved.
type AssignmentConflict struct {
	TID        int      `json:"tid"`
	StartTime  uint64   `json:"startTime"`
	Candidates []string `json:"candidates"`
	Winner     string   `json:"winner"`
	Rule       string   `json:"rule"`
}

// ConflictRule documents how competing roles for one task are resolved:
// the least-boosting candidate wins, because granting the smaller boost is
// always safe while granting the larger one may starve other work. Ties go
// to the first role in the policy (or to the lexically smaller policy
// across plans).
const ConflictRule = "least_priority_then_declaration_order"

// AssignInput is everything AssignTasks needs besides the plan.
type AssignInput struct {
	// Tasks is the node's task snapshot; only tasks of the plan's Pod are
	// considered (by cgroup-derived Pod UID, never by name regex).
	Tasks []dmdomain.TaskInfo
	// Report holds the workload adapters' results for those tasks. It must
	// come from a WorkloadAdapterRegistry, which verifies explicit matches.
	Report dmdomain.MatchReport
	// TaskCPUs maps a task's cpuset cgroup path (TaskInfo.CpusetCgroupPath)
	// to that container's effective cpuset. A missing entry means unknown.
	TaskCPUs map[string][]int
}

// AssignTasks joins a Ready plan's roles with workload-adapter role matches
// and fills the plan's Assignment*, PreviewOnlyMatches and RoleIssues fields.
// All of them are replaced on every call, so calling it each cycle on a
// cached plan does not accumulate state.
// Only explicit matches become assignments; others are listed for preview.
// It never assigns a task outside the plan's Pod, never uses a match whose
// (TID, starttime) does not match the live task, and resolves competing
// roles deterministically (ConflictRule).
func AssignTasks(plan *ExecutionPlan, in AssignInput) {
	plan.Assignments = []TaskAssignment{}
	plan.AssignmentConflicts = []AssignmentConflict{}
	plan.AssignmentWarnings = nil
	plan.PreviewOnlyMatches = nil
	plan.RoleIssues = nil
	if plan.State != PlanReady {
		return
	}
	plan.RoleIssues = append(plan.RoleIssues, in.Report.Issues...)
	plan.AssignmentWarnings = append(plan.AssignmentWarnings, in.Report.Warnings...)

	type liveKey struct {
		tid   int
		start uint64
	}
	podTasks := make(map[liveKey]dmdomain.TaskInfo)
	for _, t := range in.Tasks {
		if types.UID(t.PodUID) == plan.PodUID {
			podTasks[liveKey{t.TID, t.StartTime}] = t
		}
	}

	roleIndex := make(map[string]int, len(plan.Roles))
	for i, r := range plan.Roles {
		roleIndex[r.RegisteredRole] = i
	}

	type candidate struct {
		role  int
		match dmdomain.RoleMatch
	}
	candidates := make(map[liveKey][]candidate)
	stale := 0
	for _, m := range in.Report.Matches {
		i, ok := roleIndex[m.Role]
		if !ok {
			continue // a role this policy does not use
		}
		key := liveKey{m.Identity.TID, m.Identity.Starttime}
		if _, ok := podTasks[key]; !ok {
			// Not this Pod's task, or the TID now belongs to another task.
			stale++
			continue
		}
		if m.Confidence != dmdomain.ConfidenceExplicit {
			plan.PreviewOnlyMatches = append(plan.PreviewOnlyMatches, m)
			continue
		}
		dup := false
		for _, c := range candidates[key] {
			dup = dup || c.role == i
		}
		if !dup {
			candidates[key] = append(candidates[key], candidate{role: i, match: m})
		}
	}
	if stale > 0 {
		plan.AssignmentWarnings = append(plan.AssignmentWarnings, fmt.Sprintf("%d role match(es) ignored: task not in this Pod or identity changed", stale))
	}

	keys := make([]liveKey, 0, len(candidates))
	for k := range candidates {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(a, b int) bool { return keys[a].tid < keys[b].tid })

	for _, key := range keys {
		cands := candidates[key]
		sort.SliceStable(cands, func(a, b int) bool {
			pa, pb := plan.Roles[cands[a].role].Priority, plan.Roles[cands[b].role].Priority
			if pa != pb {
				return PriorityWeaker(pa, pb)
			}
			return cands[a].role < cands[b].role
		})
		winner := cands[0]
		role := plan.Roles[winner.role]
		if len(cands) > 1 {
			names := make([]string, 0, len(cands))
			for _, c := range cands {
				names = append(names, plan.Roles[c.role].Name)
			}
			plan.AssignmentConflicts = append(plan.AssignmentConflicts, AssignmentConflict{
				TID: key.tid, StartTime: key.start, Candidates: names, Winner: role.Name, Rule: ConflictRule,
			})
		}

		task := podTasks[key]
		cpus, cpuWarning := taskPreferredCPUs(role.PreferredCPUs, in.TaskCPUs, task.CpusetCgroupPath)
		if cpuWarning != "" {
			plan.AssignmentWarnings = append(plan.AssignmentWarnings, fmt.Sprintf("tid %d: %s", key.tid, cpuWarning))
		}
		plan.Assignments = append(plan.Assignments, TaskAssignment{
			TGID: task.TGID, TID: task.TID, StartTime: task.StartTime, Comm: task.Comm,
			CgroupPath: task.CgroupPath, CpusetCgroupPath: task.CpusetCgroupPath,
			Role: role.Name, RegisteredRole: role.RegisteredRole, ExecutionClass: role.ExecutionClass,
			Priority: role.Priority, TimeSliceNs: role.TimeSliceNs, PreferredCPUs: cpus,
			BoostExpiresAt: role.BoostExpiresAt, Adapter: winner.match.Adapter, Confidence: winner.match.Confidence,
			Evidence: winner.match.Evidence, Reason: winner.match.Reason,
		})
	}
}

// taskPreferredCPUs narrows a role's preferred CPUs to the task's own
// container cpuset. If they do not overlap, the task's cpuset is used (the
// task can never run elsewhere); if the container cpuset is unknown, the
// role's preference is kept, as it is already inside the Pod's envelope.
// An empty role preference (unknown envelope) stays empty: the plan names
// no CPUs then, and a single readable container must not add some back.
func taskPreferredCPUs(roleCPUs []int, taskCPUs map[string][]int, cgroup string) ([]int, string) {
	if len(roleCPUs) == 0 {
		return nil, ""
	}
	own, known := taskCPUs[cgroup]
	if cgroup == "" || !known {
		return append([]int(nil), roleCPUs...), ""
	}
	set := make(map[int]bool, len(own))
	for _, c := range own {
		set[c] = true
	}
	var both []int
	for _, c := range roleCPUs {
		if set[c] {
			both = append(both, c)
		}
	}
	if len(both) == 0 {
		return append([]int(nil), own...), "role CPU preference does not overlap the task's container cpuset; using the container cpuset"
	}
	return both, ""
}

// ResolveCrossPlanConflicts handles tasks assigned by more than one plan
// (several policies selecting the same Pod). The same ConflictRule applies:
// the least-boosting assignment wins, ties go to the lexically smaller
// policy. Losing assignments are removed and a conflict is recorded on
// every involved plan.
func ResolveCrossPlanConflicts(plans []*ExecutionPlan) {
	type ref struct {
		plan *ExecutionPlan
		idx  int
	}
	// TIDs and start times are node-local: only assignments for the same
	// kernel task (same node) compete.
	type taskKey struct {
		node  string
		tid   int
		start uint64
	}
	byTask := make(map[taskKey][]ref)
	for _, p := range plans {
		for i, a := range p.Assignments {
			k := taskKey{p.NodeName, a.TID, a.StartTime}
			byTask[k] = append(byTask[k], ref{p, i})
		}
	}
	drop := make(map[*ExecutionPlan]map[int]bool)
	keys := make([]taskKey, 0, len(byTask))
	for k := range byTask {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(a, b int) bool {
		if keys[a].node != keys[b].node {
			return keys[a].node < keys[b].node
		}
		return keys[a].tid < keys[b].tid
	})
	for _, k := range keys {
		refs := byTask[k]
		if len(refs) < 2 {
			continue
		}
		label := func(r ref) string {
			return r.plan.PolicyNamespace + "/" + r.plan.PolicyName + ":" + r.plan.Assignments[r.idx].Role
		}
		sort.SliceStable(refs, func(a, b int) bool {
			pa, pb := refs[a].plan.Assignments[refs[a].idx].Priority, refs[b].plan.Assignments[refs[b].idx].Priority
			if pa != pb {
				return PriorityWeaker(pa, pb)
			}
			return label(refs[a]) < label(refs[b])
		})
		names := make([]string, 0, len(refs))
		for _, r := range refs {
			names = append(names, label(r))
		}
		conflict := AssignmentConflict{TID: k.tid, StartTime: k.start, Candidates: names, Winner: label(refs[0]), Rule: ConflictRule}
		seen := make(map[*ExecutionPlan]bool)
		for i, r := range refs {
			if !seen[r.plan] {
				r.plan.AssignmentConflicts = append(r.plan.AssignmentConflicts, conflict)
				seen[r.plan] = true
			}
			if i > 0 {
				if drop[r.plan] == nil {
					drop[r.plan] = make(map[int]bool)
				}
				drop[r.plan][r.idx] = true
			}
		}
	}
	for p, idx := range drop {
		kept := p.Assignments[:0]
		for i, a := range p.Assignments {
			if !idx[i] {
				kept = append(kept, a)
			}
		}
		p.Assignments = kept
	}
}
