package service

import (
	"context"
	"testing"

	"github.com/Gthulhu/api/decisionmaker/domain"
	"github.com/Gthulhu/api/pkg/executionpolicy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
)

// borrowingAdapter has the bug that #244's review described: it gives every
// engine thread the registered thread's evidence.
type borrowingAdapter struct{ registered int }

func (a *borrowingAdapter) Name() string { return "borrowing" }
func (a *borrowingAdapter) Match(_ context.Context, in domain.AdapterInput) (domain.AdapterResult, error) {
	var result domain.AdapterResult
	for _, task := range in.Tasks {
		if task.Comm == "VLLM::EngineCor" {
			result.Matches = append(result.Matches, explicitMatch(task.TaskIdentity, "decode",
				hintEvidence("worker", []string{"decode"}), registrationEvidence(a.registered)))
		}
	}
	return result, nil
}

// TestVLLMShapedWorkerStrategies follows a worker shaped like the one in #214
// from its Pod annotation and cgroup to the published strategies. The policy
// only has a decode role, so a combined worker must not become decode-only.
func TestVLLMShapedWorkerStrategies(t *testing.T) {
	const engine = "VLLM::EngineCor"
	hint := func(roles string) map[string]string {
		return map[string]string{domain.RoleHintAnnotationPrefix + "worker": roles}
	}
	registered := domain.ThreadRegistration{TGID: 20, TID: 21, StartTime: 300}
	reused := registered
	reused.StartTime = 100

	good := WorkloadAdapter(NewFixtureWorkloadAdapter("vllm-shaped", nil))
	tests := map[string]struct {
		adapter      WorkloadAdapter
		annotations  map[string]string
		registration domain.ThreadRegistration
		containerID  string
		wantTIDs     []int
		wantIssue    domain.RoleIssueKind
	}{
		"only the registered thread":   {good, hint("decode"), registered, "containerd://a", []int{21}, ""},
		"siblings with its evidence":   {&borrowingAdapter{21}, hint("decode"), registered, "containerd://a", []int{21}, ""},
		"combined worker":              {good, hint("prefill,decode"), registered, "containerd://a", nil, domain.RoleIssueAmbiguous},
		"no role hint":                 {good, nil, registered, "containerd://a", nil, domain.RoleIssueMissingHint},
		"reused TID":                   {good, hint("decode"), reused, "containerd://a", nil, domain.RoleIssueMissingHint},
		"cgroup without a container":   {good, hint("decode"), registered, "containerd://elsewhere", nil, domain.RoleIssueMissingHint},
		"prefill is not in the policy": {good, hint("prefill"), registered, "containerd://a", nil, ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			svc, req := previewSetup(t)
			task := func(tgid, tid int, start uint64, comm string) domain.TaskInfo {
				return domain.TaskInfo{TGID: tgid, TID: tid, StartTime: start, Comm: comm, PodUID: previewPod,
					CgroupPath: "/kubepods/pod/ctr-a", CpusetCgroupPath: "/kubepods/pod/ctr-a"}
			}
			svc.taskSource = &fakeTaskSource{tasks: []domain.TaskInfo{
				task(10, 10, 100, "vllm"),      // API server
				task(10, 11, 110, "tokenizer"), // tokenizer pool
				task(20, 20, 200, engine),      // engine process leader
				task(20, 21, 300, engine),      // model execution thread
				task(20, 22, 310, engine),      // helper thread with the same comm
			}}
			require.NoError(t, svc.WorkloadAdapters().Register(tt.adapter))
			svc.threadRegistrations = func(types.UID) []domain.ThreadRegistration {
				return []domain.ThreadRegistration{tt.registration}
			}
			requirePreview := false
			req.Policy.Spec.Safety.RequirePreview = &requirePreview
			w := req.Workloads[0]
			w.Annotations = tt.annotations
			w.Containers = []executionpolicy.WorkloadContainer{{Name: "worker", ID: tt.containerID}}
			require.NoError(t, svc.SetExecutionPolicies(context.Background(), executionpolicy.NodePolicySet{NodeName: "node-a",
				Policies: []executionpolicy.PolicyWorkloads{{Policy: req.Policy, Workloads: []executionpolicy.PreviewWorkload{w}}}}))

			intents, err := svc.executionPlanIntents(context.Background())
			require.NoError(t, err)
			var tids []int
			for _, in := range intents {
				tids = append(tids, in.PID)
			}
			assert.Equal(t, tt.wantTIDs, tids)

			require.Len(t, svc.ExecutionPlans(), 1)
			plan := svc.ExecutionPlans()[0]
			require.Equal(t, executionpolicy.PlanReady, plan.State)
			if tt.wantIssue == "" {
				assert.Empty(t, plan.RoleIssues)
			} else {
				require.NotEmpty(t, plan.RoleIssues)
				assert.Equal(t, tt.wantIssue, plan.RoleIssues[0].Kind)
			}
		})
	}
}
