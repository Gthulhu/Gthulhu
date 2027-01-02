package adaptertest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Gthulhu/api/decisionmaker/domain"
	"github.com/Gthulhu/api/decisionmaker/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const fixtureJSON = `{
  "formatVersion": 1,
  "description": "one thread",
  "capture": {"workload": "vLLM 0.32.0+cu129", "environment": "one host outside Kubernetes, two RTX 3090, shared cgroup",
    "syntheticFields": ["input.pod", "input.tasks.container"],
    "notes": ["0.32.0 instead of 0.35.0 because of the host driver", "greedy outputs matched 4/6, or 6/6 with VLLM_BATCH_INVARIANT=1"]},
  "input": {
    "pod": {"namespace": "llm", "name": "decode-0", "containers": [{"name": "worker"}],
      "annotations": {"role.scheduling.gthulhu.io/worker": "decode"}},
    "tasks": [{"tgid": 10, "tid": 11, "startTime": 12345678901234, "comm": "VLLM::EngineCor", "container": "worker"}],
    "registrations": [{"tgid": 10, "tid": 11, "startTime": 12345678901234}]
  },
  "expected": {"matches": [], "issues": []}
}`

func TestParse(t *testing.T) {
	f, err := Parse([]byte(fixtureJSON))
	require.NoError(t, err)
	assert.Equal(t, "vLLM 0.32.0+cu129", f.Capture.Workload)
	assert.Equal(t, []string{"input.pod", "input.tasks.container"}, f.Capture.SyntheticFields)
	assert.Len(t, f.Capture.Notes, 2)
	assert.Equal(t, "worker", f.Input.Tasks[0].Container)
	assert.Equal(t, "VLLM::EngineCor", f.Input.Tasks[0].Comm)
	assert.Equal(t, uint64(12345678901234), f.Input.Registrations[0].StartTime)
}

func TestParseRejects(t *testing.T) {
	for name, edit := range map[string][2]string{
		"environ":               {`"comm":`, `"environ": "A=1", "comm":`},
		"command line field":    {`"comm":`, `"cmdline": "x", "comm":`},
		"unknown version":       {`"formatVersion": 1`, `"formatVersion": 2`},
		"no provenance":         {`"workload": "vLLM 0.32.0+cu129", `, ``},
		"unknown container":     {`"container": "worker"`, `"container": "other"`},
		"bad TID":               {`"tid": 11, "startTime": 12345678901234, "comm"`, `"tid": 0, "startTime": 1, "comm"`},
		"other annotation":      {`"role.scheduling.gthulhu.io/worker"`, `"example.com/worker"`},
		"match without a task":  {`"matches": []`, `"matches": [{"tid": 99, "role": "decode", "confidence": "explicit", "evidence": []}]`},
		"data after the object": {"\"issues\": []}\n}", "\"issues\": []}\n} {}"},
	} {
		t.Run(name, func(t *testing.T) {
			data := strings.Replace(fixtureJSON, edit[0], edit[1], 1)
			require.NotEqual(t, fixtureJSON, data)
			_, err := Parse([]byte(data))
			require.Error(t, err)
		})
	}
}

func TestParseRejectsUnredactedValues(t *testing.T) {
	for _, value := range []string{
		"host 10.1.2.3", "fe80::1", "[2001:db8::5]:8000", "http://example", "/models/llama", "model=/data/x", "~/models",
		"vllm serve --model x", "Bearer abc", "hf_abcdefghijkl", "eyJhbGciOiJSUzI1NiJ9", "gpu-3.internal",
		"imsi-208930000000001", "208930000000001",
	} {
		data := strings.Replace(fixtureJSON, "one thread", value, 1)
		_, err := Parse([]byte(data))
		if assert.ErrorContains(t, err, "description looks like it contains", value) {
			assert.NotContains(t, err.Error(), value, "the value must not reach test logs")
		}
	}
}

// Errors give the position of a problem, never the name or value: the file may
// not be redacted yet.
func TestParseErrorsNeverQuoteTheFile(t *testing.T) {
	const secret = "acme-secret-model"
	for name, tt := range map[string]struct{ old, new, want string }{
		"container":        {`"container": "worker"`, `"container": "` + secret + `"`, "input.tasks[0].container is not in input.pod.containers"},
		"annotation key":   {`"role.scheduling.gthulhu.io/worker"`, `"` + secret + `/x"`, "input.pod.annotations: only scheduling.gthulhu.io hints reach an adapter"},
		"field name":       {`"comm":`, `"` + secret + `": 1, "comm":`, "invalid JSON, or a field that is not part of the fixture format"},
		"wrong type":       {`"tid": 11, "startTime": 12345678901234, "comm"`, `"tid": 208930000000001208930000000001, "startTime": 1, "comm"`, "value of the wrong type near line 10"},
		"syntax":           {`"comm": "VLLM::EngineCor"`, `"comm": ` + secret, "invalid JSON near line 10"},
		"expected TID":     {`"matches": []`, `"matches": [{"tid": 20893, "role": "` + secret + `", "confidence": "explicit", "evidence": []}]`, "expected.matches[0].tid is not in input.tasks"},
		"value of a label": {`"name": "decode-0"`, `"name": "decode-0", "Labels": {"a": "x", "` + secret + `": "10.1.2.3"}`, "input.pod.Labels[1] looks like it contains an IP address; redact it"},
		"label key":        {`"name": "decode-0"`, `"name": "decode-0", "labels": {"` + secret + `.internal": "x"}`, "input.pod.labels[0] key looks like it contains a hostname; redact it"},
	} {
		t.Run(name, func(t *testing.T) {
			data := strings.Replace(fixtureJSON, tt.old, tt.new, 1)
			require.NotEqual(t, fixtureJSON, data)
			_, err := Parse([]byte(data))
			require.EqualError(t, err, tt.want)
		})
	}
}

// fakeT records failures, to check that Replay notices a wrong result.
type fakeT struct {
	testing.TB
	failures []string
}

func (f *fakeT) Helper() {}
func (f *fakeT) Errorf(format string, args ...any) {
	f.failures = append(f.failures, fmt.Sprintf(format, args...))
}
func (f *fakeT) FailNow() { panic("FailNow") }

func TestReplayComparesTheWholeResult(t *testing.T) {
	adapter := service.NewFixtureWorkloadAdapter("fixture", nil)
	right := ExpectedMatch{TID: 11, Role: "decode", Confidence: domain.ConfidenceExplicit, Evidence: []domain.Evidence{
		{Source: domain.EvidencePodAnnotation, Key: "role.scheduling.gthulhu.io/worker", Value: "decode"},
		{Source: domain.EvidenceThreadRegistration, Key: "tid", Value: "11"},
	}}
	replay := func(expected Expected) []string {
		f, err := Parse([]byte(fixtureJSON))
		require.NoError(t, err)
		f.Expected = expected
		ft := &fakeT{TB: t}
		Replay(ft, adapter, f)
		return ft.failures
	}
	assert.Empty(t, replay(Expected{Matches: []ExpectedMatch{right}}))
	assert.NotEmpty(t, replay(Expected{}), "an extra match fails")

	wrong := right
	wrong.Confidence = domain.ConfidenceInferred
	assert.NotEmpty(t, replay(Expected{Matches: []ExpectedMatch{wrong}}))
	wrong = right
	wrong.Evidence = nil
	assert.NotEmpty(t, replay(Expected{Matches: []ExpectedMatch{wrong}}))
	assert.NotEmpty(t, replay(Expected{Matches: []ExpectedMatch{right}, Issues: []ExpectedIssue{{Kind: domain.RoleIssueAmbiguous, TID: 11}}}), "a missing issue fails")
}
