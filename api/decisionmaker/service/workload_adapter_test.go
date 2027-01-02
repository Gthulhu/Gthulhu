package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Gthulhu/api/decisionmaker/domain"
	"github.com/Gthulhu/api/pkg/executionpolicy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
)

// TestFixtureWorkloadAdapterMatchesLeaderAndNonLeaderThreadsIndependently
// exercises exactly the case a single-level /proc scan would miss (see
// #135): a UPF-style process whose thread-group leader has one comm while a
// worker thread in the same TGID has a different comm. Both must be
// matched, independently, to their own role.
func TestFixtureWorkloadAdapterMatchesLeaderAndNonLeaderThreadsIndependently(t *testing.T) {
	adapter := NewFixtureWorkloadAdapter("free5gc-upf-fixture", []CommRule{
		{Comm: "upf", Role: "upf-control"},
		{Comm: "gtp5g-worker", Role: "gtp5g-packet-worker"},
	})

	tasks := []domain.TaskIdentity{
		{TGID: 4200, TID: 4200, Starttime: 100, Comm: "upf"},          // leader
		{TGID: 4200, TID: 4201, Starttime: 100, Comm: "gtp5g-worker"}, // non-leader worker
		{TGID: 4200, TID: 4202, Starttime: 100, Comm: "idle-helper"},  // no rule matches
		{TGID: 9000, TID: 9000, Starttime: 5, Comm: "sshd"},           // unrelated process
	}

	result, err := adapter.Match(context.Background(), inputOf(tasks...))
	require.NoError(t, err)
	matches := result.Matches
	require.Len(t, matches, 2)

	byTID := make(map[int]domain.RoleMatch, len(matches))
	for _, m := range matches {
		byTID[m.Identity.TID] = m
	}

	leader, ok := byTID[4200]
	require.True(t, ok, "leader thread must be matched")
	assert.Equal(t, "upf-control", leader.Role)
	assert.Equal(t, 4200, leader.Identity.TGID)
	assert.Equal(t, uint64(100), leader.Identity.Starttime)
	assert.Equal(t, domain.ConfidenceInferred, leader.Confidence, "a thread name is not an explicit hint")
	assert.Equal(t, []domain.Evidence{{Source: domain.EvidenceComm, Key: "comm", Value: "upf"}}, leader.Evidence)

	worker, ok := byTID[4201]
	require.True(t, ok, "non-leader worker thread must be matched independently of its leader")
	assert.Equal(t, "gtp5g-packet-worker", worker.Role)
	assert.Equal(t, 4200, worker.Identity.TGID, "worker keeps its TGID even though its comm differs from the leader's")
}

func TestFixtureWorkloadAdapterNoMatches(t *testing.T) {
	adapter := NewFixtureWorkloadAdapter("empty-fixture", nil)
	result, err := adapter.Match(context.Background(), inputOf(domain.TaskIdentity{TGID: 1, TID: 1, Comm: "init"}))
	require.NoError(t, err)
	assert.Empty(t, result.Matches)
	assert.Empty(t, result.Issues)
}

func TestFixtureWorkloadAdapterContextCancelled(t *testing.T) {
	adapter := NewFixtureWorkloadAdapter("fixture", []CommRule{{Comm: "upf", Role: "upf-control"}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := adapter.Match(ctx, inputOf(domain.TaskIdentity{TGID: 1, TID: 1, Comm: "upf"}))
	require.ErrorIs(t, err, context.Canceled)
}

func TestWorkloadAdapterRegistryRegisterRejectsNilAndEmptyName(t *testing.T) {
	reg := NewWorkloadAdapterRegistry()
	require.Error(t, reg.Register(nil))
	require.Error(t, reg.Register(NewFixtureWorkloadAdapter("", nil)))
	assert.Empty(t, reg.Names())
}

func TestWorkloadAdapterRegistryRegisterRejectsDuplicateName(t *testing.T) {
	reg := NewWorkloadAdapterRegistry()
	require.NoError(t, reg.Register(NewFixtureWorkloadAdapter("dup", nil)))
	err := reg.Register(NewFixtureWorkloadAdapter("dup", nil))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already registered")
	assert.Equal(t, []string{"dup"}, reg.Names())
}

func TestWorkloadAdapterRegistryMatchAllAggregatesAndOrdersDeterministically(t *testing.T) {
	reg := NewWorkloadAdapterRegistry()
	require.NoError(t, reg.Register(NewFixtureWorkloadAdapter("z-adapter", []CommRule{{Comm: "upf", Role: "upf-control"}})))
	require.NoError(t, reg.Register(NewFixtureWorkloadAdapter("a-adapter", []CommRule{{Comm: "gtp5g-worker", Role: "gtp5g-packet-worker"}})))

	tasks := []domain.TaskIdentity{
		{TGID: 1, TID: 2, Comm: "gtp5g-worker"},
		{TGID: 1, TID: 1, Comm: "upf"},
	}

	report, err := reg.MatchAll(context.Background(), inputOf(tasks...))
	require.NoError(t, err)
	require.Len(t, report.Matches, 2)
	// "a-adapter" sorts before "z-adapter" regardless of registration order.
	assert.Equal(t, "a-adapter", report.Matches[0].Adapter)
	assert.Equal(t, "z-adapter", report.Matches[1].Adapter)
}

func TestWorkloadAdapterRegistryMatchAllIsolatesAdapterErrors(t *testing.T) {
	reg := NewWorkloadAdapterRegistry()
	require.NoError(t, reg.Register(&stubAdapter{name: "broken", err: errors.New("boom"),
		// A partial result of a failed adapter is not used either.
		result: domain.AdapterResult{Matches: []domain.RoleMatch{{Role: "partial"}}}}))
	require.NoError(t, reg.Register(NewFixtureWorkloadAdapter("a-first", []CommRule{{Comm: "x", Role: "first"}})))
	require.NoError(t, reg.Register(NewFixtureWorkloadAdapter("z-last", []CommRule{{Comm: "x", Role: "last"}})))

	report, err := reg.MatchAll(context.Background(), inputOf(domain.TaskIdentity{TGID: 1, TID: 1, Comm: "x"}))
	require.NoError(t, err)
	require.Len(t, report.Matches, 2)
	assert.Equal(t, "first", report.Matches[0].Role)
	assert.Equal(t, "last", report.Matches[1].Role)
	assert.Equal(t, []string{`workload adapter "broken" failed, its matches are ignored: boom`}, report.Warnings)
}

// verifiedInput is a Pod whose worker container declares the role decode and
// has the registered thread 21 and its unregistered sibling 22.
func verifiedInput() (in domain.AdapterInput, registered, sibling domain.TaskIdentity) {
	registered = domain.TaskIdentity{TGID: 20, TID: 21, Starttime: 300, Comm: "VLLM::EngineCor"}
	sibling = domain.TaskIdentity{TGID: 20, TID: 22, Starttime: 310, Comm: "VLLM::EngineCor"}
	in = inputOf(registered, sibling)
	for i := range in.Tasks {
		in.Tasks[i].Container = "worker"
	}
	in.Pod.Annotations = map[string]string{
		domain.RoleHintAnnotationPrefix + "worker": "decode",
		domain.RoleHintAnnotationPrefix + "other":  "prefill",
	}
	in.Pod.Labels = map[string]string{"role": "decode", "phase": "prefill"}
	in.Registrations = []domain.ThreadRegistration{{TGID: 20, TID: 21, StartTime: 300}}
	return in, registered, sibling
}

func matchAll(t *testing.T, in domain.AdapterInput, adapters ...WorkloadAdapter) domain.MatchReport {
	t.Helper()
	reg := NewWorkloadAdapterRegistry()
	for _, a := range adapters {
		require.NoError(t, reg.Register(a))
	}
	report, err := reg.MatchAll(context.Background(), in)
	require.NoError(t, err)
	return report
}

func stub(name string, matches ...domain.RoleMatch) *stubAdapter {
	return &stubAdapter{name: name, result: domain.AdapterResult{Matches: matches}}
}

func explicitMatch(id domain.TaskIdentity, role string, evidence ...domain.Evidence) domain.RoleMatch {
	return domain.RoleMatch{Identity: id, Role: role, Confidence: domain.ConfidenceExplicit, Evidence: evidence}
}

// An adapter can't make a thread affect scheduling by calling its match
// explicit: the registry checks the evidence against its own input.
func TestWorkloadAdapterRegistryMatchAllVerifiesEvidence(t *testing.T) {
	in, registered, sibling := verifiedInput()
	hint := hintEvidence("worker", []string{"decode"})
	label := domain.Evidence{Source: domain.EvidencePodLabel, Key: "role", Value: "decode"}
	thread := registrationEvidence(21)
	comm := domain.Evidence{Source: domain.EvidenceComm, Key: "comm", Value: "x"}
	with := func(change func(*domain.TaskIdentity)) domain.TaskIdentity {
		id := registered
		change(&id)
		return id
	}
	unset := explicitMatch(registered, "decode", hint, thread)
	unset.Confidence = ""

	tests := map[string]struct {
		match domain.RoleMatch
		want  domain.MatchConfidence
	}{
		"annotation and registration":     {explicitMatch(registered, "decode", hint, thread), domain.ConfidenceExplicit},
		"label and registration":          {explicitMatch(registered, "decode", label, thread), domain.ConfidenceInferred},
		"label besides the annotation":    {explicitMatch(registered, "decode", hint, label, thread, comm), domain.ConfidenceExplicit},
		"sibling with the same evidence":  {explicitMatch(sibling, "decode", hint, thread), domain.ConfidenceInferred},
		"sibling with its own TID":        {explicitMatch(sibling, "decode", hint, registrationEvidence(22)), domain.ConfidenceInferred},
		"registration of another TID":     {explicitMatch(registered, "decode", hint, registrationEvidence(22)), domain.ConfidenceInferred},
		"reused TID":                      {explicitMatch(with(func(i *domain.TaskIdentity) { i.Starttime++ }), "decode", hint, thread), domain.ConfidenceInferred},
		"other TGID":                      {explicitMatch(with(func(i *domain.TaskIdentity) { i.TGID++ }), "decode", hint, thread), domain.ConfidenceInferred},
		"hint of another container":       {explicitMatch(registered, "prefill", hintEvidence("other", []string{"prefill"}), thread), domain.ConfidenceInferred},
		"hint with another value":         {explicitMatch(registered, "decode", hintEvidence("worker", []string{"decode", "x"}), thread), domain.ConfidenceInferred},
		"role that the hint doesn't give": {explicitMatch(registered, "prefill", hint, thread), domain.ConfidenceInferred},
		"label that the Pod doesn't have": {explicitMatch(registered, "decode", hint, domain.Evidence{Source: domain.EvidencePodLabel, Key: "no", Value: "decode"}, thread), domain.ConfidenceInferred},
		"one of two hints is false":       {explicitMatch(registered, "decode", hint, hintEvidence("other", []string{"decode"}), thread), domain.ConfidenceInferred},
		"role without thread":             {explicitMatch(registered, "decode", hint, comm), domain.ConfidenceInferred},
		"thread without role":             {explicitMatch(registered, "decode", thread), domain.ConfidenceInferred},
		"no evidence":                     {explicitMatch(registered, "decode"), domain.ConfidenceInferred},
		"unset confidence":                {unset, domain.ConfidenceInferred},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			report := matchAll(t, in, stub("stub", tt.match))
			require.Len(t, report.Matches, 1)
			assert.Equal(t, tt.want, report.Matches[0].Confidence)
			assert.Equal(t, tt.want == domain.ConfidenceInferred, len(report.Warnings) == 1, "warnings: %v", report.Warnings)
		})
	}

	t.Run("unknown container", func(t *testing.T) {
		in := in.Clone()
		in.Tasks[0].Container = ""
		report := matchAll(t, in, stub("stub", explicitMatch(registered, "decode", hint, thread)))
		require.Len(t, report.Matches, 1)
		assert.Equal(t, domain.ConfidenceInferred, report.Matches[0].Confidence)
	})
	t.Run("inferred needs no evidence", func(t *testing.T) {
		report := matchAll(t, in, stub("stub", domain.RoleMatch{Identity: sibling, Role: "decode", Confidence: domain.ConfidenceInferred}))
		require.Len(t, report.Matches, 1)
		assert.Empty(t, report.Warnings)
	})
	t.Run("one warning for many threads", func(t *testing.T) {
		report := matchAll(t, in, stub("stub", explicitMatch(sibling, "decode", hint, thread), explicitMatch(sibling, "decode", hint, thread)))
		assert.Equal(t, []string{`workload adapter "stub": 2 match(es) are only inferred, such as tid 22: the cited registration is not for this thread`}, report.Warnings)
	})
}

// A false claim of another role must not make the real one ambiguous.
func TestWorkloadAdapterRegistryMatchAllCountsOnlyVerifiedRoles(t *testing.T) {
	in, registered, _ := verifiedInput()
	thread := registrationEvidence(21)
	report := matchAll(t, in, stub("stub",
		explicitMatch(registered, "decode", hintEvidence("worker", []string{"decode"}), thread),
		explicitMatch(registered, "prefill", hintEvidence("other", []string{"prefill"}), thread)))
	assert.Empty(t, report.Issues)
	require.Len(t, report.Matches, 2)
	assert.Equal(t, domain.ConfidenceExplicit, report.Matches[0].Confidence)
	assert.Equal(t, domain.ConfidenceInferred, report.Matches[1].Confidence)
}

func TestWorkloadAdapterRegistryMatchAllIsolatesPanics(t *testing.T) {
	in, registered, _ := verifiedInput()
	report := matchAll(t, in, &panickingAdapter{},
		stub("stub", explicitMatch(registered, "decode", hintEvidence("worker", []string{"decode"}), registrationEvidence(21))))
	require.Len(t, report.Matches, 1)
	assert.Equal(t, domain.ConfidenceExplicit, report.Matches[0].Confidence)
	assert.Equal(t, []string{`workload adapter "panicking" failed, its matches are ignored: panic: boom`}, report.Warnings)
}

func TestWorkloadAdapterRegistryMatchAllAmbiguousTaskGetsNoRole(t *testing.T) {
	reg := NewWorkloadAdapterRegistry()
	id := domain.TaskIdentity{TGID: 1, TID: 1, Comm: "x"}
	other := domain.TaskIdentity{TGID: 1, TID: 2, Comm: "y"}
	require.NoError(t, reg.Register(&stubAdapter{name: "stub", result: domain.AdapterResult{
		Matches: []domain.RoleMatch{
			{Identity: other, Role: "decode", Confidence: domain.ConfidenceInferred},
			{Identity: id, Role: "decode", Confidence: domain.ConfidenceInferred},
		},
		Issues: []domain.RoleIssue{{Kind: domain.RoleIssueAmbiguous, Adapter: "wrong-name", Identity: &id, Candidates: []string{"prefill", "decode"}}},
	}}))
	report, err := reg.MatchAll(context.Background(), inputOf(id, other))
	require.NoError(t, err)
	require.Len(t, report.Matches, 1)
	assert.Equal(t, 2, report.Matches[0].Identity.TID)
	require.Len(t, report.Issues, 1)
	assert.Equal(t, "stub", report.Issues[0].Adapter)
	assert.Len(t, report.Warnings, 1)
}

func TestWorkloadAdapterRegistryMatchAllContextCancelled(t *testing.T) {
	reg := NewWorkloadAdapterRegistry()
	require.NoError(t, reg.Register(NewFixtureWorkloadAdapter("fixture", nil)))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := reg.MatchAll(ctx, inputOf(domain.TaskIdentity{TGID: 1, TID: 1, Comm: "x"}))
	require.ErrorIs(t, err, context.Canceled)
}

// TestWorkloadAdapterRegistryMatchAllIsolatesEachAdapterInput guards against
// one adapter's in-place mutation of its input corrupting what the next
// adapter (or the caller) sees, since every adapter is handed the same
// underlying task snapshot.
func TestWorkloadAdapterRegistryMatchAllIsolatesEachAdapterInput(t *testing.T) {
	reg := NewWorkloadAdapterRegistry()
	require.NoError(t, reg.Register(&mutatingAdapter{name: "a-mutator"}))
	require.NoError(t, reg.Register(NewFixtureWorkloadAdapter("z-fixture", []CommRule{{Comm: "upf", Role: "upf-control"}})))

	tasks := []domain.TaskIdentity{{TGID: 1, TID: 1, Comm: "upf"}}
	in := inputOf(tasks...)
	in.Pod.Annotations = map[string]string{"k": "v"}
	in.Pod.Labels = map[string]string{"k": "v"}
	in.Pod.Containers = []domain.AdapterContainer{{Name: "worker"}}
	in.Registrations = []domain.ThreadRegistration{{TGID: 1, TID: 1, StartTime: 1}}
	want := in.Clone()
	report, err := reg.MatchAll(context.Background(), in)
	require.NoError(t, err)

	// The fixture adapter, which runs after the mutator, must still see the
	// original comm "upf" - not whatever the mutator overwrote its copy with.
	require.Len(t, report.Matches, 1)
	assert.Equal(t, "z-fixture", report.Matches[0].Adapter)
	assert.Equal(t, "upf-control", report.Matches[0].Role)
	// The caller's own slice must be untouched too.
	assert.Equal(t, want, in)
}

// TestWorkloadAdapterRegistryMatchAllStampsRegisteredAdapterName verifies
// that provenance (RoleMatch.Adapter) comes from the registry's own key, not
// whatever value a buggy or careless adapter self-reports.
func TestWorkloadAdapterRegistryMatchAllStampsRegisteredAdapterName(t *testing.T) {
	reg := NewWorkloadAdapterRegistry()
	require.NoError(t, reg.Register(&misreportingAdapter{name: "real-name"}))

	report, err := reg.MatchAll(context.Background(), inputOf(domain.TaskIdentity{TGID: 1, TID: 1, Comm: "x"}))
	require.NoError(t, err)
	require.Len(t, report.Matches, 1)
	assert.Equal(t, "real-name", report.Matches[0].Adapter)
}

// A combined hint must never leave a thread with one of the roles, whether one
// adapter reports both, each of two adapters reports one, or an adapter
// overlooks the other role.
func TestWorkloadAdapterRegistryMatchAllConflictingExplicitRolesAreAmbiguous(t *testing.T) {
	in, id, _ := verifiedInput()
	combined := in.Clone()
	combined.Pod.Annotations[domain.RoleHintAnnotationPrefix+"worker"] = "decode,prefill"
	thread := registrationEvidence(21)
	annotation := hintEvidence("worker", []string{"decode"})
	both := hintEvidence("worker", []string{"decode", "prefill"})
	decode, prefill := explicitMatch(id, "decode", both, thread), explicitMatch(id, "prefill", both, thread)

	for name, tt := range map[string]struct {
		adapters []WorkloadAdapter
		by       string
	}{
		"one adapter":             {[]WorkloadAdapter{stub("a", decode, prefill)}, "a"},
		"two adapters":            {[]WorkloadAdapter{stub("a", decode), stub("b", prefill)}, "a, b"},
		"part of a combined hint": {[]WorkloadAdapter{stub("a", decode)}, "a"},
	} {
		t.Run(name, func(t *testing.T) {
			report := matchAll(t, combined, tt.adapters...)
			assert.Empty(t, report.Matches)
			require.Len(t, report.Issues, 1)
			assert.Equal(t, domain.RoleIssueAmbiguous, report.Issues[0].Kind)
			assert.Equal(t, tt.by, report.Issues[0].Adapter)
			assert.ElementsMatch(t, []string{"decode", "prefill"}, report.Issues[0].Candidates)
			assert.Equal(t, []domain.Evidence{both, thread}, report.Issues[0].Evidence)
		})
	}

	t.Run("another adapter calls it ambiguous", func(t *testing.T) {
		doubtful := &stubAdapter{name: "b", result: domain.AdapterResult{Issues: []domain.RoleIssue{{Kind: domain.RoleIssueAmbiguous, Identity: &id}}}}
		report := matchAll(t, in, stub("a", explicitMatch(id, "decode", annotation, thread)), doubtful)
		assert.Empty(t, report.Matches)
		assert.Len(t, report.Issues, 1)
	})
}

// A Pod label covers every container, so it must neither give a thread a role
// nor make its container's role ambiguous.
func TestWorkloadAdapterRegistryMatchAllLabelGivesNoRole(t *testing.T) {
	in, id, _ := verifiedInput() // container role "decode", Pod label phase=prefill
	thread := registrationEvidence(21)
	label := domain.Evidence{Source: domain.EvidencePodLabel, Key: "phase", Value: "prefill"}
	prefill := explicitMatch(id, "prefill", label, thread)

	report := matchAll(t, in, stub("a", explicitMatch(id, "decode", hintEvidence("worker", []string{"decode"}), thread)), stub("b", prefill))
	assert.Empty(t, report.Issues)
	require.Len(t, report.Matches, 2)
	assert.Equal(t, domain.ConfidenceExplicit, report.Matches[0].Confidence)
	assert.Equal(t, domain.ConfidenceInferred, report.Matches[1].Confidence, "role from the label")

	delete(in.Pod.Annotations, domain.RoleHintAnnotationPrefix+"worker")
	report = matchAll(t, in, stub("b", prefill))
	require.Len(t, report.Matches, 1)
	assert.Equal(t, domain.ConfidenceInferred, report.Matches[0].Confidence, "no annotation at all")
}

func inputOf(tasks ...domain.TaskIdentity) domain.AdapterInput {
	var in domain.AdapterInput
	for _, t := range tasks {
		in.Tasks = append(in.Tasks, domain.WorkloadTask{TaskIdentity: t})
	}
	return in
}

// stubAdapter is a WorkloadAdapter test double that returns fixed results.
type stubAdapter struct {
	name   string
	result domain.AdapterResult
	err    error
}

func (a *stubAdapter) Name() string { return a.name }
func (a *stubAdapter) Match(context.Context, domain.AdapterInput) (domain.AdapterResult, error) {
	return a.result, a.err
}

// explicitAdapter is a WorkloadAdapter test double that matches by comm but
// returns explicit matches. See registerExplicit.
type explicitAdapter struct{ rules []CommRule }

func (a *explicitAdapter) Name() string { return "fixture" }
func (a *explicitAdapter) Match(_ context.Context, in domain.AdapterInput) (domain.AdapterResult, error) {
	var result domain.AdapterResult
	for _, task := range in.Tasks {
		for _, rule := range a.rules {
			if task.Comm == rule.Comm {
				result.Matches = append(result.Matches, domain.RoleMatch{
					Identity: task.TaskIdentity, Role: rule.Role, Confidence: domain.ConfidenceExplicit,
					Evidence: []domain.Evidence{hintEvidence(task.Container, []string{rule.Role}), registrationEvidence(task.TID)},
					Reason:   "test",
				})
			}
		}
	}
	return result, nil
}

// registerExplicit registers an explicitAdapter and makes every live thread a
// registered one, so that its matches are verified. previewSetup declares the
// container roles. It tests what happens after matching.
func registerExplicit(t *testing.T, svc *Service, rules ...CommRule) {
	t.Helper()
	require.NoError(t, svc.WorkloadAdapters().Register(&explicitAdapter{rules: rules}))
	svc.threadRegistrations = func(pod types.UID) []domain.ThreadRegistration {
		tasks, _ := svc.taskSource.Snapshot(context.Background())
		var all []domain.ThreadRegistration
		for _, task := range tasksOfPod(tasks, pod) {
			all = append(all, domain.ThreadRegistration{TGID: task.TGID, TID: task.TID, StartTime: task.StartTime})
		}
		return all
	}
}

type panickingAdapter struct{}

func (*panickingAdapter) Name() string { return "panicking" }
func (*panickingAdapter) Match(context.Context, domain.AdapterInput) (domain.AdapterResult, error) {
	panic("boom")
}

// mutatingAdapter is a WorkloadAdapter test double that mutates its input
// in place, used to verify MatchAll isolates each adapter's view of
// the task snapshot.
type mutatingAdapter struct{ name string }

func (a *mutatingAdapter) Name() string { return a.name }
func (a *mutatingAdapter) Match(_ context.Context, in domain.AdapterInput) (domain.AdapterResult, error) {
	for i := range in.Tasks {
		in.Tasks[i].Comm = "mutated"
	}
	in.Pod.Annotations["k"], in.Pod.Labels["k"] = "mutated", "mutated"
	in.Pod.Containers[0].Name = "mutated"
	in.Registrations[0].TID = 99
	return domain.AdapterResult{}, nil
}

// misreportingAdapter is a WorkloadAdapter test double that returns a
// RoleMatch.Adapter value different from its own registered Name(), used to
// verify MatchAll does not trust that self-reported value for provenance.
type misreportingAdapter struct{ name string }

func (a *misreportingAdapter) Name() string { return a.name }
func (a *misreportingAdapter) Match(_ context.Context, in domain.AdapterInput) (domain.AdapterResult, error) {
	var result domain.AdapterResult
	for _, task := range in.Tasks {
		result.Matches = append(result.Matches, domain.RoleMatch{Identity: task.TaskIdentity, Role: "some-role", Adapter: "wrong-name"})
	}
	return result, nil
}

func TestContainerOfCgroup(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	names := map[string]string{id: "worker"}
	for path, want := range map[string]string{
		"/kubepods.slice/kubepods-podx.slice/cri-containerd-" + id + ".scope": "worker",
		"/kubepods.slice/kubepods-podx.slice/crio-" + id + ".scope":           "worker",
		"/kubepods/burstable/podx/" + id:                                      "worker",
		"/kubepods/burstable/podx/" + id + "/nested/child":                    "worker",
		"/kubepods.slice/kubepods-podx.slice/crio-conmon-" + id + ".scope":    "",
		"/kubepods/burstable/podx/" + strings.Repeat("f", 64):                 "", // pause container
		"/kubepods/burstable/podx/" + id[:12]:                                 "", // never by prefix
		"":                                                                    "",
	} {
		assert.Equal(t, want, containerOfCgroup(path, names), path)
	}
}

func TestAdapterInput(t *testing.T) {
	in := adapterInput(executionpolicy.PreviewWorkload{
		PodUID: "uid", Namespace: "llm", Name: "decode-0",
		Labels: map[string]string{"l": "1"}, Annotations: map[string]string{domain.RoleHintAnnotationPrefix + "worker": "decode"},
		Containers: []executionpolicy.WorkloadContainer{{Name: "worker", ID: "containerd://abc"}, {Name: "starting"}},
	}, []domain.TaskInfo{
		{TGID: 10, TID: 11, StartTime: 5, Comm: "engine", CgroupPath: "/pod/cri-containerd-abc.scope"},
		{TGID: 1, TID: 1, StartTime: 1, Comm: "pause", CgroupPath: "/pod/other"},
	})
	assert.Equal(t, domain.AdapterInput{
		Pod: domain.AdapterPod{UID: "uid", Namespace: "llm", Name: "decode-0",
			Labels: map[string]string{"l": "1"}, Annotations: map[string]string{domain.RoleHintAnnotationPrefix + "worker": "decode"},
			Containers: []domain.AdapterContainer{{Name: "worker"}, {Name: "starting"}}},
		Tasks: []domain.WorkloadTask{
			{TaskIdentity: domain.TaskIdentity{TGID: 10, TID: 11, Starttime: 5, Comm: "engine"}, Container: "worker"},
			{TaskIdentity: domain.TaskIdentity{TGID: 1, TID: 1, Starttime: 1, Comm: "pause"}},
		},
	}, in)
}
