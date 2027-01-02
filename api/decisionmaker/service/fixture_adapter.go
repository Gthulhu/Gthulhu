package service

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/Gthulhu/api/decisionmaker/domain"
)

// CommRule maps an exact comm name to a role. A thread name is not an explicit
// hint, so a match from a CommRule is always inferred.
type CommRule struct {
	Comm string
	Role string
}

// FixtureWorkloadAdapter is a minimal, deterministic WorkloadAdapter used as
// a reference implementation and as a test double for the adapter contract.
//
//   - A registered thread gets the role its container declares, as an explicit
//     match. Without exactly one declared role it is reported as an issue and
//     never falls back to a CommRule.
//   - A container that declares a role but has no registered thread is
//     reported as a missing hint.
//   - Any other thread can match a CommRule, as an inferred match.
type FixtureWorkloadAdapter struct {
	name  string
	rules []CommRule
}

// NewFixtureWorkloadAdapter creates a FixtureWorkloadAdapter. The first
// matching rule wins.
func NewFixtureWorkloadAdapter(name string, rules []CommRule) *FixtureWorkloadAdapter {
	return &FixtureWorkloadAdapter{name: name, rules: rules}
}

// Name returns the adapter's registered name.
func (a *FixtureWorkloadAdapter) Name() string { return a.name }

// Match implements WorkloadAdapter.
func (a *FixtureWorkloadAdapter) Match(ctx context.Context, in domain.AdapterInput) (domain.AdapterResult, error) {
	var result domain.AdapterResult
	registered := make([]bool, len(in.Registrations)) // has a live thread
	hinted := make(map[string]bool)                   // container has a registered thread

	for _, task := range in.Tasks {
		if err := ctx.Err(); err != nil {
			return domain.AdapterResult{}, err
		}
		found := false
		for i, r := range in.Registrations {
			if r.Identifies(task.TaskIdentity) {
				registered[i], found = true, true
			}
		}
		if found {
			hinted[task.Container] = true
			a.matchRegistered(&result, in.Pod, task)
			continue
		}
		for _, rule := range a.rules {
			if task.Comm == rule.Comm {
				result.Matches = append(result.Matches, domain.RoleMatch{
					Identity: task.TaskIdentity, Role: rule.Role, Confidence: domain.ConfidenceInferred,
					Evidence: []domain.Evidence{{Source: domain.EvidenceComm, Key: "comm", Value: task.Comm}},
					Reason:   "comm == " + rule.Comm,
				})
				break
			}
		}
	}

	for i, r := range in.Registrations {
		if !registered[i] {
			result.Issues = append(result.Issues, domain.RoleIssue{
				Kind:     domain.RoleIssueMissingHint,
				Identity: &domain.TaskIdentity{TGID: r.TGID, TID: r.TID, Starttime: r.StartTime},
				Evidence: []domain.Evidence{registrationEvidence(r.TID)},
				Detail:   "the registered thread is not running in this Pod",
			})
		}
	}
	for _, c := range in.Pod.Containers {
		if roles := in.Pod.RoleHint(c.Name); len(roles) > 0 && !hinted[c.Name] {
			result.Issues = append(result.Issues, domain.RoleIssue{
				Kind: domain.RoleIssueMissingHint, Container: c.Name, Candidates: roles,
				Evidence: []domain.Evidence{hintEvidence(c.Name, roles)},
				Detail:   "the container declares a role, but none of its threads is registered",
			})
		}
	}
	return result, nil
}

func (a *FixtureWorkloadAdapter) matchRegistered(result *domain.AdapterResult, pod domain.AdapterPod, task domain.WorkloadTask) {
	roles := pod.RoleHint(task.Container)
	if len(roles) == 1 {
		result.Matches = append(result.Matches, domain.RoleMatch{
			Identity: task.TaskIdentity, Role: roles[0], Confidence: domain.ConfidenceExplicit,
			Evidence: []domain.Evidence{hintEvidence(task.Container, roles), registrationEvidence(task.TID)},
			Reason:   fmt.Sprintf("registered thread in container %q, which declares role %q", task.Container, roles[0]),
		})
		return
	}
	issue := domain.RoleIssue{
		Kind: domain.RoleIssueMissingHint, Identity: &task.TaskIdentity, Container: task.Container,
		Evidence: []domain.Evidence{registrationEvidence(task.TID)},
		Detail:   "the thread is registered, but its container declares no role",
	}
	switch {
	case task.Container == "":
		issue.Detail = "the thread is registered, but its container is unknown"
	case len(roles) > 1:
		issue.Kind, issue.Candidates = domain.RoleIssueAmbiguous, roles
		issue.Evidence = append(issue.Evidence, hintEvidence(task.Container, roles))
		issue.Detail = "the thread's container declares several roles"
	}
	result.Issues = append(result.Issues, issue)
}

func hintEvidence(container string, roles []string) domain.Evidence {
	return domain.Evidence{Source: domain.EvidencePodAnnotation, Key: domain.RoleHintAnnotationPrefix + container, Value: strings.Join(roles, ",")}
}

func registrationEvidence(tid int) domain.Evidence {
	return domain.Evidence{Source: domain.EvidenceThreadRegistration, Key: "tid", Value: strconv.Itoa(tid)}
}
