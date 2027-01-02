package service

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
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
//     declared both the role (AdapterPod.RoleHint, never a label, as a label
//     can't say which container it means) and the thread
//     (a domain.ThreadRegistration), and list both as Evidence. The registry
//     checks them against the input, see verifier. Anything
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
// Adapters are isolated from each other. If one fails or panics, its results
// are dropped and a warning is added, and the others still count. MatchAll
// also enforces the contract. It checks the evidence of an explicit match
// against the input, and the match becomes inferred if that fails. A task gets
// no role at all if any adapter calls it ambiguous, or if its verified matches
// and its container's hint name more than one role. The only error is a
// cancelled context.
func (r *WorkloadAdapterRegistry) MatchAll(ctx context.Context, in domain.AdapterInput) (domain.MatchReport, error) {
	r.mu.RLock()
	adapters := maps.Clone(r.adapters)
	r.mu.RUnlock()

	var report domain.MatchReport
	var results []namedResult
	for _, name := range slices.Sorted(maps.Keys(adapters)) {
		if err := ctx.Err(); err != nil {
			return domain.MatchReport{}, err
		}
		// Each adapter gets its own copy: one that changes its input in
		// place must not affect the next adapter, the caller or the checks
		// below.
		found, err := runAdapter(ctx, adapters[name], in.Clone())
		if ctxErr := ctx.Err(); ctxErr != nil {
			return domain.MatchReport{}, ctxErr
		}
		if err != nil {
			report.Warnings = append(report.Warnings, fmt.Sprintf("workload adapter %q failed, its matches are ignored: %v", name, err))
			continue
		}
		results = append(results, namedResult{name, found})
	}
	combineResults(&report, results, newVerifier(in))
	return report, nil
}

// runAdapter turns a panic into an error. Otherwise one adapter's bug would
// fail every strategies request, and so stop updates for the whole node.
func runAdapter(ctx context.Context, adapter WorkloadAdapter, in domain.AdapterInput) (result domain.AdapterResult, err error) {
	defer func() {
		if p := recover(); p != nil {
			result, err = domain.AdapterResult{}, fmt.Errorf("panic: %v", p)
		}
	}()
	return adapter.Match(ctx, in)
}

type namedResult struct {
	name string
	domain.AdapterResult
}

// verifier checks explicit matches against the input that all adapters got. An
// adapter's own word is never enough: one with a bug could reuse a registered
// thread's evidence for its siblings.
type verifier struct {
	pod domain.AdapterPod
	// The key of both maps is a thread's full identity.
	live       map[domain.ThreadRegistration]domain.WorkloadTask
	registered map[domain.ThreadRegistration]bool
}

func threadKey(id domain.TaskIdentity) domain.ThreadRegistration {
	return domain.ThreadRegistration{TGID: id.TGID, TID: id.TID, StartTime: id.Starttime}
}

func newVerifier(in domain.AdapterInput) verifier {
	v := verifier{
		pod: in.Pod, live: make(map[domain.ThreadRegistration]domain.WorkloadTask, len(in.Tasks)),
		registered: make(map[domain.ThreadRegistration]bool, len(in.Registrations)),
	}
	for _, t := range in.Tasks {
		v.live[threadKey(t.TaskIdentity)] = t
	}
	for _, r := range in.Registrations {
		v.registered[r] = true
	}
	return v
}

// verify returns "" if the input supports m as an explicit match, and
// otherwise the reason. Every role and registration that m cites must be real,
// so that a preview never shows false evidence for an explicit match.
func (v verifier) verify(m domain.RoleMatch) string {
	if m.Confidence != domain.ConfidenceExplicit {
		return "unknown confidence"
	}
	key := threadKey(m.Identity)
	task, ok := v.live[key]
	if !ok {
		return "the thread is not running in this Pod"
	}
	var role, thread bool
	for _, e := range m.Evidence {
		switch e.Source {
		case domain.EvidenceThreadRegistration:
			if !v.registered[key] || e.Key != "tid" || e.Value != strconv.Itoa(m.Identity.TID) {
				return "the cited registration is not for this thread"
			}
			thread = true
		case domain.EvidencePodAnnotation:
			hint := v.pod.RoleHint(task.Container)
			if e.Key != domain.RoleHintAnnotationPrefix+task.Container || !slices.Contains(hint, m.Role) ||
				!slices.Equal(hint, domain.ParseRoleHint(e.Value)) {
				return "the cited annotation does not give this thread's container the role"
			}
			role = true
		case domain.EvidencePodLabel:
			// Extra information only. A label belongs to the whole Pod, so it
			// could give one container's role to another container's thread.
			if value, ok := v.pod.Labels[e.Key]; !ok || value != e.Value {
				return "the cited label is not on this Pod"
			}
		}
	}
	if !role || !thread {
		return "it needs both a role hint annotation and a thread registration as evidence"
	}
	return ""
}

// combineResults checks the adapters' results and adds them to the report,
// ordered by adapter and then TID. Provenance comes from the registry's own
// key, not from what the adapter reports.
func combineResults(report *domain.MatchReport, results []namedResult, v verifier) {
	ambiguous := make(map[domain.ThreadRegistration]bool)
	for _, r := range results {
		for _, issue := range r.Issues {
			issue.Adapter = r.name
			if issue.Identity != nil && issue.Kind == domain.RoleIssueAmbiguous {
				ambiguous[threadKey(*issue.Identity)] = true
			}
			report.Issues = append(report.Issues, issue)
		}
	}

	// Check evidence first: only verified roles count below.
	var matches []domain.RoleMatch
	for _, r := range results {
		// One warning for each reason, as a Pod can have many threads and
		// this runs on every poll.
		unproven := make(map[string][]int)
		for _, m := range r.Matches {
			m.Adapter = r.name
			if m.Confidence != domain.ConfidenceInferred {
				if reason := v.verify(m); reason != "" {
					m.Confidence = domain.ConfidenceInferred
					unproven[reason] = append(unproven[reason], m.Identity.TID)
				}
			}
			matches = append(matches, m)
		}
		for _, reason := range slices.Sorted(maps.Keys(unproven)) {
			tids := unproven[reason]
			report.Warnings = append(report.Warnings, fmt.Sprintf("workload adapter %q: %d match(es) are only inferred, such as tid %d: %s", r.name, len(tids), tids[0], reason))
		}
	}

	// Conflicting roles are ambiguous even if no adapter says so. This must
	// happen here: a policy may use only one of the roles, and would then see
	// no conflict.
	explicit := make(map[domain.ThreadRegistration]*domain.RoleIssue)
	adapters := make(map[domain.ThreadRegistration][]string)
	var order []domain.ThreadRegistration
	for _, m := range matches {
		key := threadKey(m.Identity)
		if ambiguous[key] || m.Confidence != domain.ConfidenceExplicit {
			continue
		}
		issue := explicit[key]
		if issue == nil {
			task := v.live[key]
			issue = &domain.RoleIssue{Kind: domain.RoleIssueAmbiguous, Identity: &task.TaskIdentity, Container: task.Container,
				Detail: "the hints give this thread several roles"}
			explicit[key] = issue
			order = append(order, key)
		}
		adapters[key] = appendNew(adapters[key], m.Adapter)
		issue.Candidates = appendNew(issue.Candidates, m.Role)
		// The container's own hint counts even if the adapter left it out.
		issue.Candidates = appendNew(issue.Candidates, v.pod.RoleHint(issue.Container)...)
		issue.Evidence = appendNew(issue.Evidence, m.Evidence...)
	}
	for _, key := range order {
		if issue := explicit[key]; len(issue.Candidates) > 1 {
			ambiguous[key] = true
			issue.Adapter = strings.Join(adapters[key], ", ")
			report.Issues = append(report.Issues, *issue)
		}
	}

	for _, m := range matches {
		if ambiguous[threadKey(m.Identity)] {
			report.Warnings = append(report.Warnings, fmt.Sprintf("workload adapter %q: tid %d is ambiguous, role %q is ignored", m.Adapter, m.Identity.TID, m.Role))
			continue
		}
		report.Matches = append(report.Matches, m)
	}

	slices.SortStableFunc(report.Matches, func(a, b domain.RoleMatch) int {
		return cmp.Or(cmp.Compare(a.Adapter, b.Adapter), cmp.Compare(a.Identity.TID, b.Identity.TID))
	})
	issueTID := func(i domain.RoleIssue) int {
		if i.Identity == nil {
			return 0 // container issues first
		}
		return i.Identity.TID
	}
	slices.SortStableFunc(report.Issues, func(a, b domain.RoleIssue) int {
		return cmp.Or(cmp.Compare(a.Adapter, b.Adapter), cmp.Compare(issueTID(a), issueTID(b)), cmp.Compare(a.Container, b.Container))
	})
}

// appendNew appends the items that the slice doesn't contain yet.
func appendNew[T comparable](s []T, items ...T) []T {
	for _, item := range items {
		if !slices.Contains(s, item) {
			s = append(s, item)
		}
	}
	return s
}

// matchRoles runs the adapters on one Pod. The preview and the apply path both
// use it, so that they can't see different inputs for the same state.
//
// Nothing sets threadRegistrations in production yet: how workloads submit
// registrations, and who may, is discussed in #214. Until then no live match
// can be explicit.
func (svc *Service) matchRoles(ctx context.Context, w executionpolicy.PreviewWorkload, podTasks []domain.TaskInfo) (domain.MatchReport, error) {
	in := adapterInput(w, podTasks)
	if svc.threadRegistrations != nil {
		in.Registrations = svc.threadRegistrations(w.PodUID)
	}
	return svc.WorkloadAdapters().MatchAll(ctx, in)
}

// adapterInput builds an adapter's view of one Pod from the metadata the
// Manager pushed and the node's own task snapshot.
//
// It leaves out registrations, see Service.matchRoles.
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
