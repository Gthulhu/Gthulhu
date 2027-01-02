package adaptertest

import (
	"cmp"
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Gthulhu/api/decisionmaker/domain"
	"github.com/Gthulhu/api/decisionmaker/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ReplayDir replays every *.json fixture in a directory, each as a subtest.
func ReplayDir(t *testing.T, adapter service.WorkloadAdapter, dir string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	require.NoError(t, err)
	require.NotEmpty(t, files, "no fixtures in %s", dir)
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			f, err := Load(file)
			require.NoError(t, err)
			Replay(t, adapter, f)
		})
	}
}

// Replay runs the adapter on the fixture through a WorkloadAdapterRegistry, as
// the Decision Maker does, and requires exactly the expected matches and
// issues and no warnings. Every match must belong to a live task, and every
// issue must name its task or container.
//
// The result doesn't include free text (RoleMatch.Reason, RoleIssue.Detail),
// but both must be set.
func Replay(t testing.TB, adapter service.WorkloadAdapter, f *Fixture) {
	t.Helper()
	registry := service.NewWorkloadAdapterRegistry()
	require.NoError(t, registry.Register(adapter))
	report, err := registry.MatchAll(context.Background(), f.Input)
	require.NoError(t, err)
	assert.Empty(t, report.Warnings, "warnings mean that the adapter failed or broke the contract")

	tasks := make(map[int]domain.TaskIdentity)
	for _, task := range f.Input.Tasks {
		tasks[task.TID] = task.TaskIdentity
	}
	got := Expected{}
	for _, m := range report.Matches {
		assert.Equal(t, tasks[m.Identity.TID], m.Identity, "the match must use the identity of a live task")
		assert.NotEmpty(t, m.Reason, "tid %d: reason", m.Identity.TID)
		got.Matches = append(got.Matches, ExpectedMatch{TID: m.Identity.TID, Role: m.Role, Confidence: m.Confidence, Evidence: m.Evidence})
	}
	for _, i := range report.Issues {
		assert.True(t, i.Identity != nil || i.Container != "", "an issue must name a task or a container")
		assert.NotEmpty(t, i.Detail, "issue detail")
		issue := ExpectedIssue{Kind: i.Kind, Container: i.Container, Candidates: i.Candidates, Evidence: i.Evidence}
		if i.Identity != nil {
			issue.TID = i.Identity.TID
		}
		got.Issues = append(got.Issues, issue)
	}
	want := f.Expected
	assert.Equal(t, sorted(want.Matches, compareMatches), sorted(got.Matches, compareMatches), "matches")
	assert.Equal(t, sorted(want.Issues, compareIssues), sorted(got.Issues, compareIssues), "issues")
}

// sorted returns a sorted copy that is never nil, so that an empty list in a
// fixture equals no results.
func sorted[T any](items []T, compare func(a, b T) int) []T {
	items = append([]T{}, items...)
	slices.SortStableFunc(items, compare)
	return items
}

func compareMatches(a, b ExpectedMatch) int {
	return cmp.Or(cmp.Compare(a.TID, b.TID), cmp.Compare(a.Role, b.Role))
}

func compareIssues(a, b ExpectedIssue) int {
	return cmp.Or(cmp.Compare(a.TID, b.TID), cmp.Compare(a.Container, b.Container), cmp.Compare(a.Kind, b.Kind))
}
