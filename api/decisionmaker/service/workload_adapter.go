package service

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/Gthulhu/api/decisionmaker/domain"
	"github.com/Gthulhu/api/pkg/executionpolicy"
)

// WorkloadAdapter maps the threads of one Pod to explicit, explainable roles
// for one workload (e.g. vLLM or free5GC/UPF, see #146 and #179). Adapters
// must use deterministic signals, never ML inference.
//
// Adding a new adapter:
//  1. implement WorkloadAdapter with a stable, unique Name();
//  2. use only the given domain.AdapterInput. Don't call the Kubernetes API
//     or read /proc: Match runs on the scheduling path (invariant I10);
//  3. return a domain.ConfidenceExplicit match only if the workload's owner
//     declared both the role (AdapterPod.RoleHint, or a label) and the thread
//     (a domain.ThreadRegistration), and list both as Evidence. Anything
//     derived from a thread name or behaviour is domain.ConfidenceInferred,
//     which previews show but scheduling ignores;
//  4. report what you recognize but can't decide as a domain.RoleIssue: a
//     missing hint, or a task that could have several roles. Never pick one
//     role of a combined worker;
//  5. register the adapter with a WorkloadAdapterRegistry;
//  6. add fixtures and replay them with the adaptertest package: a match, a
//     missing hint, an ambiguous worker, and a non-leader thread whose comm
//     differs from its TGID leader's. See FixtureWorkloadAdapter and
//     testdata/workload_adapters for a worked example.
type WorkloadAdapter interface {
	// Name identifies the adapter, e.g. "free5gc-upf". Used as RoleMatch.Adapter.
	Name() string
	// Match inspects one Pod. Threads that have nothing to do with the
	// workload's roles are left out of the result.
	Match(ctx context.Context, in domain.AdapterInput) (domain.AdapterResult, error)
}

// WorkloadAdapterRegistry holds the set of workload adapters active on a
// node. Registration is explicit and adapters are never auto-discovered,
// matching the "no generic detect every workload engine" non-goal in #146.
type WorkloadAdapterRegistry struct {
	mu       sync.RWMutex
	adapters map[string]WorkloadAdapter
}

// NewWorkloadAdapterRegistry creates an empty registry.
func NewWorkloadAdapterRegistry() *WorkloadAdapterRegistry {
	return &WorkloadAdapterRegistry{adapters: make(map[string]WorkloadAdapter)}
}

// Register adds an adapter under its Name(). It errors if the name is empty
// or already registered, so two adapters can never silently shadow each
// other.
func (r *WorkloadAdapterRegistry) Register(adapter WorkloadAdapter) error {
	if adapter == nil {
		return fmt.Errorf("workload adapter: nil adapter")
	}
	name := adapter.Name()
	if name == "" {
		return fmt.Errorf("workload adapter: empty name")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.adapters[name]; exists {
		return fmt.Errorf("workload adapter: %q already registered", name)
	}
	r.adapters[name] = adapter
	return nil
}

// Names returns the registered adapter names in sorted order.
func (r *WorkloadAdapterRegistry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Sorted(maps.Keys(r.adapters))
}

// MatchAll runs every registered adapter over the same Pod and returns their
// combined results in a deterministic order. It never applies anything to the
// scheduler: callers decide how to act on the matches.
//
// Adapters are isolated from each other. If one fails, its results are
// dropped and a warning is added, and the others still count. MatchAll also
// enforces the contract: a match without the evidence for its confidence
// becomes inferred. A task that an adapter calls ambiguous, or gives several
// explicit roles, gets no role from that adapter. The only error is a
// cancelled context.
func (r *WorkloadAdapterRegistry) MatchAll(ctx context.Context, in domain.AdapterInput) (domain.MatchReport, error) {
	r.mu.RLock()
	adapters := maps.Clone(r.adapters)
	r.mu.RUnlock()

	var report domain.MatchReport
	for _, name := range slices.Sorted(maps.Keys(adapters)) {
		if err := ctx.Err(); err != nil {
			return domain.MatchReport{}, err
		}
		// Each adapter gets its own copy: one that changes its input in
		// place must not affect the next adapter or the caller.
		found, err := adapters[name].Match(ctx, in.Clone())
		if ctxErr := ctx.Err(); ctxErr != nil {
			return domain.MatchReport{}, ctxErr
		}
		if err != nil {
			report.Warnings = append(report.Warnings, fmt.Sprintf("workload adapter %q failed, its matches are ignored: %v", name, err))
			continue
		}
		addAdapterResult(&report, name, found)
	}
	return report, nil
}

// addAdapterResult checks one adapter's result and appends it to the report,
// ordered by TID. Provenance comes from the registry's own key, not from what
// the adapter reports.
func addAdapterResult(report *domain.MatchReport, name string, found domain.AdapterResult) {
	type taskKey struct {
		tid   int
		start uint64
	}
	ambiguous := make(map[taskKey]bool)
	issues := slices.Clone(found.Issues)
	for i := range issues {
		issues[i].Adapter = name
		if id := issues[i].Identity; id != nil && issues[i].Kind == domain.RoleIssueAmbiguous {
			ambiguous[taskKey{id.TID, id.Starttime}] = true
		}
	}

	// Conflicting hints are ambiguous even if the adapter doesn't say so.
	// This must happen here: a policy may use only one of the roles, and
	// would then see no conflict.
	explicit := make(map[taskKey]*domain.RoleIssue)
	for _, m := range found.Matches {
		key := taskKey{m.Identity.TID, m.Identity.Starttime}
		if ambiguous[key] || m.EffectiveConfidence() != domain.ConfidenceExplicit {
			continue
		}
		issue := explicit[key]
		if issue == nil {
			identity := m.Identity
			issue = &domain.RoleIssue{Kind: domain.RoleIssueAmbiguous, Adapter: name, Identity: &identity,
				Detail: "the adapter found several explicit roles for this thread"}
			explicit[key] = issue
		}
		if !slices.Contains(issue.Candidates, m.Role) {
			issue.Candidates = append(issue.Candidates, m.Role)
			for _, e := range m.Evidence {
				if !slices.Contains(issue.Evidence, e) {
					issue.Evidence = append(issue.Evidence, e)
				}
			}
		}
	}
	for key, issue := range explicit {
		if len(issue.Candidates) > 1 {
			ambiguous[key] = true
			issues = append(issues, *issue)
		}
	}

	matches := make([]domain.RoleMatch, 0, len(found.Matches))
	for _, m := range found.Matches {
		m.Adapter = name
		if ambiguous[taskKey{m.Identity.TID, m.Identity.Starttime}] {
			report.Warnings = append(report.Warnings, fmt.Sprintf("workload adapter %q: tid %d is ambiguous, role %q is ignored", name, m.Identity.TID, m.Role))
			continue
		}
		if c := m.EffectiveConfidence(); c != m.Confidence {
			report.Warnings = append(report.Warnings, fmt.Sprintf("workload adapter %q: tid %d, role %q: evidence does not support confidence %q, using %q", name, m.Identity.TID, m.Role, m.Confidence, c))
			m.Confidence = c
		}
		matches = append(matches, m)
	}

	slices.SortStableFunc(matches, func(a, b domain.RoleMatch) int { return cmp.Compare(a.Identity.TID, b.Identity.TID) })
	issueTID := func(i domain.RoleIssue) int {
		if i.Identity == nil {
			return 0 // container issues first
		}
		return i.Identity.TID
	}
	slices.SortStableFunc(issues, func(a, b domain.RoleIssue) int {
		return cmp.Or(cmp.Compare(issueTID(a), issueTID(b)), cmp.Compare(a.Container, b.Container))
	})
	report.Matches = append(report.Matches, matches...)
	report.Issues = append(report.Issues, issues...)
}

// adapterInput builds an adapter's view of one Pod from the metadata the
// Manager pushed and the node's own task snapshot.
//
// Registrations stay empty for now: how workloads submit them, and who may,
// is discussed in #214. Until then no live match can be explicit.
func adapterInput(w executionpolicy.PreviewWorkload, podTasks []domain.TaskInfo) domain.AdapterInput {
	in := domain.AdapterInput{
		Pod: domain.AdapterPod{
			UID: string(w.PodUID), Namespace: w.Namespace, Name: w.Name, Labels: w.Labels, Annotations: w.Annotations,
			Containers: make([]domain.AdapterContainer, 0, len(w.Containers)),
		},
		Tasks: make([]domain.WorkloadTask, 0, len(podTasks)),
	}
	nameByID := make(map[string]string, len(w.Containers))
	for _, c := range w.Containers {
		in.Pod.Containers = append(in.Pod.Containers, domain.AdapterContainer{Name: c.Name})
		// Kubernetes reports "<runtime>://<id>"; empty until it has started.
		if _, id, ok := strings.Cut(c.ID, "://"); ok && id != "" {
			nameByID[id] = c.Name
		}
	}
	for _, t := range podTasks {
		in.Tasks = append(in.Tasks, domain.WorkloadTask{
			TaskIdentity: domain.TaskIdentity{TGID: t.TGID, TID: t.TID, Starttime: t.StartTime, Comm: t.Comm},
			Container:    containerOfCgroup(t.CgroupPath, nameByID),
		})
	}
	return in
}

// containerOfCgroup finds the container a cgroup path belongs to. Runtimes
// name a container's cgroup "<id>" (cgroupfs) or "<runtime>-<id>.scope"
// (systemd); the container may have nested cgroups below it. It returns ""
// for other cgroups, such as the Pod's pause container.
func containerOfCgroup(path string, nameByID map[string]string) string {
	for segment := range strings.SplitSeq(path, "/") {
		if strings.HasPrefix(segment, "crio-conmon-") {
			continue // CRI-O's monitor process, not the container
		}
		id := strings.TrimSuffix(segment, ".scope")
		if name, ok := nameByID[id[strings.LastIndexByte(id, '-')+1:]]; ok {
			return name
		}
	}
	return ""
}
