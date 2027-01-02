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

// A match is only as confident as its evidence: an adapter can't make a guess
// affect scheduling by calling it explicit.
func TestWorkloadAdapterRegistryMatchAllChecksConfidence(t *testing.T) {
	role := domain.Evidence{Source: domain.EvidencePodAnnotation, Key: "k", Value: "decode"}
	label := domain.Evidence{Source: domain.EvidencePodLabel, Key: "k", Value: "decode"}
	thread := domain.Evidence{Source: domain.EvidenceThreadRegistration, Key: "tid", Value: "1"}
	comm := domain.Evidence{Source: domain.EvidenceComm, Key: "comm", Value: "x"}
	tests := map[string]struct {
		claimed  domain.MatchConfidence
		evidence []domain.Evidence
		want     domain.MatchConfidence
		warns    bool
	}{
		"annotation and registration": {domain.ConfidenceExplicit, []domain.Evidence{role, thread}, domain.ConfidenceExplicit, false},
		"label and registration":      {domain.ConfidenceExplicit, []domain.Evidence{label, thread, comm}, domain.ConfidenceExplicit, false},
		"role without thread":         {domain.ConfidenceExplicit, []domain.Evidence{role, comm}, domain.ConfidenceInferred, true},
		"thread without role":         {domain.ConfidenceExplicit, []domain.Evidence{thread}, domain.ConfidenceInferred, true},
		"no evidence":                 {domain.ConfidenceExplicit, nil, domain.ConfidenceInferred, true},
		"unset confidence":            {"", []domain.Evidence{role, thread}, domain.ConfidenceInferred, true},
		"inferred stays inferred":     {domain.ConfidenceInferred, []domain.Evidence{role, thread}, domain.ConfidenceInferred, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			reg := NewWorkloadAdapterRegistry()
			id := domain.TaskIdentity{TGID: 1, TID: 1, Comm: "x"}
			require.NoError(t, reg.Register(&stubAdapter{name: "stub", result: domain.AdapterResult{
				Matches: []domain.RoleMatch{{Identity: id, Role: "decode", Confidence: tt.claimed, Evidence: tt.evidence}}}}))
			report, err := reg.MatchAll(context.Background(), inputOf(id))
			require.NoError(t, err)
			require.Len(t, report.Matches, 1)
			assert.Equal(t, tt.want, report.Matches[0].Confidence)
			assert.Equal(t, tt.warns, len(report.Warnings) == 1, "warnings: %v", report.Warnings)
		})
	}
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

// An adapter that reads two conflicting hints must not end up with one role.
func TestWorkloadAdapterRegistryMatchAllConflictingExplicitRolesAreAmbiguous(t *testing.T) {
	id := domain.TaskIdentity{TGID: 1, TID: 1, Comm: "VLLM::EngineCor"}
	thread := registrationEvidence(1)
	annotation := hintEvidence("worker", []string{"decode"})
	label := domain.Evidence{Source: domain.EvidencePodLabel, Key: "role", Value: "prefill"}
	reg := NewWorkloadAdapterRegistry()
	require.NoError(t, reg.Register(&stubAdapter{name: "stub", result: domain.AdapterResult{Matches: []domain.RoleMatch{
		{Identity: id, Role: "decode", Confidence: domain.ConfidenceExplicit, Evidence: []domain.Evidence{annotation, thread}},
		{Identity: id, Role: "prefill", Confidence: domain.ConfidenceExplicit, Evidence: []domain.Evidence{label, thread}},
	}}}))
	report, err := reg.MatchAll(context.Background(), inputOf(id))
	require.NoError(t, err)
	assert.Empty(t, report.Matches)
	require.Len(t, report.Issues, 1)
	assert.Equal(t, domain.RoleIssueAmbiguous, report.Issues[0].Kind)
	assert.Equal(t, []string{"decode", "prefill"}, report.Issues[0].Candidates)
	assert.Equal(t, []domain.Evidence{annotation, thread, label}, report.Issues[0].Evidence)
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
// returns explicit matches, as if every thread were registered and every
// container had a role hint. It tests what happens after matching.
type explicitAdapter struct{ rules []CommRule }

func (a *explicitAdapter) Name() string { return "fixture" }
func (a *explicitAdapter) Match(_ context.Context, in domain.AdapterInput) (domain.AdapterResult, error) {
	var result domain.AdapterResult
	for _, task := range in.Tasks {
		for _, rule := range a.rules {
			if task.Comm == rule.Comm {
				result.Matches = append(result.Matches, domain.RoleMatch{
					Identity: task.TaskIdentity, Role: rule.Role, Confidence: domain.ConfidenceExplicit,
					Evidence: []domain.Evidence{hintEvidence("worker", []string{rule.Role}), registrationEvidence(task.TID)},
					Reason:   "test",
				})
			}
		}
	}
	return result, nil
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
