package domain

import (
	"maps"
	"slices"
	"strings"
)

// TaskIdentity is the portable identity of one kernel scheduling entity - a
// thread, not a process - that a workload adapter reasons about. TGID ties a
// thread to its group, TID is the thread the Linux scheduler actually runs,
// and Starttime (jiffies since boot, /proc/<tgid>/task/<tid>/stat field 22)
// disambiguates a task from any future task that reuses the same TID after
// exit, so a stale role match can never be mistaken for a live one.
type TaskIdentity struct {
	TGID      int    `json:"tgid"`
	TID       int    `json:"tid"`
	Starttime uint64 `json:"startTime"`
	Comm      string `json:"comm"`
}

const (
	// HintAnnotationDomain is the annotation domain of workload hints. The
	// Manager forwards only Pod annotations in this domain or one of its
	// subdomains to the Decision Maker.
	HintAnnotationDomain = "scheduling.gthulhu.io"

	// RoleHintAnnotationPrefix, followed by a container name, is the Pod
	// annotation that declares the role of that container, for example
	// "role.scheduling.gthulhu.io/worker: decode". A container that does the
	// work of several roles lists them all, separated by commas.
	RoleHintAnnotationPrefix = "role." + HintAnnotationDomain + "/"
)

// IsHintAnnotation reports whether an annotation key is in
// HintAnnotationDomain or one of its subdomains.
func IsHintAnnotation(key string) bool {
	prefix, _, ok := strings.Cut(key, "/")
	return ok && (prefix == HintAnnotationDomain || strings.HasSuffix(prefix, "."+HintAnnotationDomain))
}

// AdapterContainer is one container of the Pod.
type AdapterContainer struct {
	Name string `json:"name"`
}

// AdapterPod is the Pod metadata an adapter reads explicit hints from. It
// comes from the node-local copy the Manager pushed, never from a Kubernetes
// request (Claim2Core invariant I10).
type AdapterPod struct {
	UID       string            `json:"uid,omitempty"`
	Namespace string            `json:"namespace"`
	Name      string            `json:"name"`
	Labels    map[string]string `json:"labels,omitempty"`
	// Annotations holds only hint annotations (see IsHintAnnotation).
	Annotations map[string]string  `json:"annotations,omitempty"`
	Containers  []AdapterContainer `json:"containers"`
}

// RoleHint returns the distinct roles that the Pod declares for a container,
// in declaration order. No role means the hint is missing; more than one
// means the container is combined, so its role is ambiguous.
func (p AdapterPod) RoleHint(container string) []string {
	if container == "" {
		return nil
	}
	var roles []string
	for role := range strings.SplitSeq(p.Annotations[RoleHintAnnotationPrefix+container], ",") {
		if role = strings.TrimSpace(role); role != "" && !slices.Contains(roles, role) {
			roles = append(roles, role)
		}
	}
	return roles
}

// WorkloadTask is one thread of the Pod.
type WorkloadTask struct {
	TaskIdentity
	// Container is the name of the thread's container, or empty when it is
	// unknown. Adapters must not guess it: a container-scoped hint doesn't
	// apply to a thread whose container is unknown.
	Container string `json:"container"`
}

// ThreadRegistration explicitly names one thread of the workload, as
// numbered in the host PID namespace. It says which thread is meant, not what
// it does: the role comes from the hint of the thread's container. All three
// fields must equal the live task's, so a registration never applies to a
// later thread that reuses the TID.
//
// A process in a container usually sees other TGIDs and TIDs, so whatever
// submits registrations must translate them first.
type ThreadRegistration struct {
	TGID      int    `json:"tgid"`
	TID       int    `json:"tid"`
	StartTime uint64 `json:"startTime"`
}

// Identifies reports whether the registration names this live task.
func (r ThreadRegistration) Identifies(task TaskIdentity) bool {
	return r.TGID == task.TGID && r.TID == task.TID && r.StartTime == task.Starttime
}

// AdapterInput is everything an adapter may use to match one Pod. All of it is
// node-local.
type AdapterInput struct {
	Pod           AdapterPod           `json:"pod"`
	Tasks         []WorkloadTask       `json:"tasks"`
	Registrations []ThreadRegistration `json:"registrations,omitempty"`
}

// Clone returns a deep copy.
func (in AdapterInput) Clone() AdapterInput {
	in.Pod.Labels = maps.Clone(in.Pod.Labels)
	in.Pod.Annotations = maps.Clone(in.Pod.Annotations)
	in.Pod.Containers = slices.Clone(in.Pod.Containers)
	in.Tasks = slices.Clone(in.Tasks)
	in.Registrations = slices.Clone(in.Registrations)
	return in
}

// MatchConfidence says how an adapter knows a task's role.
type MatchConfidence string

const (
	// ConfidenceExplicit means the workload's owner declared both the role
	// (a Pod annotation or label) and the thread (a registration). Only
	// explicit matches may affect scheduling.
	ConfidenceExplicit MatchConfidence = "explicit"
	// ConfidenceInferred means that any part of the match was derived from
	// something else, such as a thread name. It is shown in previews only.
	ConfidenceInferred MatchConfidence = "inferred"
)

// EvidenceSource is the kind of signal a match is based on.
type EvidenceSource string

const (
	EvidencePodAnnotation      EvidenceSource = "pod_annotation"      // Key: annotation key
	EvidencePodLabel           EvidenceSource = "pod_label"           // Key: label key
	EvidenceThreadRegistration EvidenceSource = "thread_registration" // Key: "tid"
	EvidenceContainer          EvidenceSource = "container"           // Key: "name"
	EvidenceComm               EvidenceSource = "comm"                // Key: "comm"
)

// Evidence is one observed signal behind a match or an issue. It is shown in
// previews, so it must never hold command lines, environment variables,
// credentials or addresses.
type Evidence struct {
	Source EvidenceSource `json:"source"`
	Key    string         `json:"key"`
	Value  string         `json:"value"`
}

// RoleMatch is one task-role assignment produced by a WorkloadAdapter. It
// carries enough identity and provenance to be shown on a preview/explain
// path before anything is applied to the runtime scheduler, matching the
// Claim2Core principle (#141) that matches must be provable, not silently
// applied.
type RoleMatch struct {
	Identity   TaskIdentity    `json:"identity"`
	Role       string          `json:"role"`
	Adapter    string          `json:"adapter"`
	Confidence MatchConfidence `json:"confidence"`
	// Evidence is the structured basis of the match; Reason explains it to
	// a person.
	Evidence []Evidence `json:"evidence"`
	Reason   string     `json:"reason"`
}

// explicitlyBacked reports whether the evidence declares both a role and a
// thread, as ConfidenceExplicit requires.
func (m RoleMatch) explicitlyBacked() bool {
	var role, thread bool
	for _, e := range m.Evidence {
		switch e.Source {
		case EvidencePodAnnotation, EvidencePodLabel:
			role = true
		case EvidenceThreadRegistration:
			thread = true
		}
	}
	return role && thread
}

// EffectiveConfidence is the confidence the match's evidence supports. A
// match that claims to be explicit without the required evidence, or has an
// unknown confidence, counts as inferred.
func (m RoleMatch) EffectiveConfidence() MatchConfidence {
	if m.Confidence == ConfidenceExplicit && m.explicitlyBacked() {
		return ConfidenceExplicit
	}
	return ConfidenceInferred
}

// RoleIssueKind says why an adapter could not give a role.
type RoleIssueKind string

const (
	// RoleIssueMissingHint means part of the explicit signal is absent: the
	// container has no role hint, or the hint has no live registered thread.
	RoleIssueMissingHint RoleIssueKind = "missing_hint"
	// RoleIssueAmbiguous means the signals allow more than one role, for
	// example a worker that runs both prefill and decode.
	RoleIssueAmbiguous RoleIssueKind = "ambiguous"
)

// RoleIssue reports a task or container that an adapter recognized but could
// not give a role, so that it doesn't disappear silently.
type RoleIssue struct {
	Kind    RoleIssueKind `json:"kind"`
	Adapter string        `json:"adapter"`
	// Identity is nil when the issue concerns a whole container.
	Identity  *TaskIdentity `json:"identity,omitempty"`
	Container string        `json:"container,omitempty"`
	// Candidates are the possible roles of an ambiguous task.
	Candidates []string   `json:"candidates,omitempty"`
	Evidence   []Evidence `json:"evidence,omitempty"`
	Detail     string     `json:"detail"`
}

// AdapterResult is what one adapter found in one Pod.
type AdapterResult struct {
	Matches []RoleMatch
	Issues  []RoleIssue
}

// MatchReport combines the results of all adapters for one Pod.
type MatchReport struct {
	Matches []RoleMatch
	Issues  []RoleIssue
	// Warnings report adapters that failed or broke the contract.
	Warnings []string
}
