// Package adaptertest loads workload adapter fixtures and replays them in
// tests. All adapters share this format, so that a capture from one workload
// can be reviewed and replayed like any other.
//
// A fixture is a JSON file with the captured Pod metadata, its threads, the
// thread registrations, and the expected matches and issues. See
// ../testdata/workload_adapters for examples.
//
// Fixtures are public. They never contain the environment of a process, and
// command lines, tokens, IP addresses, hostnames, model paths and subscriber
// identifiers must be redacted. Load rejects unknown fields and values that
// look like one of these, but it can't recognize everything, so check a
// capture by hand before you commit it.
package adaptertest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/Gthulhu/api/decisionmaker/domain"
)

// FormatVersion is the only supported value of Fixture.FormatVersion.
const FormatVersion = 1

// Fixture is one captured or synthetic Pod and what an adapter should find.
type Fixture struct {
	FormatVersion int    `json:"formatVersion"`
	Description   string `json:"description"`
	// Capture says where the data comes from.
	Capture Capture `json:"capture"`
	// Input is what the adapter receives.
	Input domain.AdapterInput `json:"input"`
	// Expected is the complete result: anything missing or extra fails.
	Expected Expected `json:"expected"`
}

// Capture is the provenance of a fixture.
type Capture struct {
	// Workload is the workload and its version, such as "vLLM 0.32.0", or
	// "synthetic" for a fixture that was written by hand.
	Workload string `json:"workload"`
	// Environment describes the setup, such as the kernel and hardware.
	Environment string `json:"environment,omitempty"`
	// SyntheticFields lists the parts of a real capture that were added by
	// hand, such as "input.pod" for a capture made outside Kubernetes.
	SyntheticFields []string `json:"syntheticFields,omitempty"`
	Notes           []string `json:"notes,omitempty"`
}

// Expected lists the expected matches and issues, in any order.
type Expected struct {
	Matches []ExpectedMatch `json:"matches"`
	Issues  []ExpectedIssue `json:"issues"`
}

// ExpectedMatch is a domain.RoleMatch without its free-text reason. The TID
// refers to a task of the input.
type ExpectedMatch struct {
	TID        int                    `json:"tid"`
	Role       string                 `json:"role"`
	Confidence domain.MatchConfidence `json:"confidence"`
	Evidence   []domain.Evidence      `json:"evidence"`
}

// ExpectedIssue is a domain.RoleIssue without its free-text detail. TID is 0
// for an issue that concerns a whole container.
type ExpectedIssue struct {
	Kind       domain.RoleIssueKind `json:"kind"`
	TID        int                  `json:"tid,omitempty"`
	Container  string               `json:"container,omitempty"`
	Candidates []string             `json:"candidates,omitempty"`
	Evidence   []domain.Evidence    `json:"evidence,omitempty"`
}

// Load reads and checks a fixture file.
func Load(path string) (*Fixture, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	f, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return f, nil
}

// Parse decodes and checks a fixture. Errors say where the problem is, by field
// and index, but never contain a name or value from the file: the file may not
// be redacted yet, and test logs are public.
func Parse(data []byte) (*Fixture, error) {
	var f Fixture
	// Unknown fields are errors, so raw process data such as "environ" or
	// "cmdline" can't be added by accident.
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return nil, decodeError(data, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected data after the fixture")
	}
	if err := f.validate(); err != nil {
		return nil, err
	}
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, decodeError(data, err)
	}
	if err := checkRedacted(raw, ""); err != nil {
		return nil, err
	}
	return &f, nil
}

// decodeError replaces an error of encoding/json, which can quote the file.
func decodeError(data []byte, err error) error {
	line := func(offset int64) int {
		return 1 + bytes.Count(data[:min(max(offset, 0), int64(len(data)))], []byte("\n"))
	}
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syntaxErr):
		return fmt.Errorf("invalid JSON near line %d", line(syntaxErr.Offset))
	case errors.As(err, &typeErr):
		return fmt.Errorf("value of the wrong type near line %d", line(typeErr.Offset))
	}
	return errors.New("invalid JSON, or a field that is not part of the fixture format")
}

func (f *Fixture) validate() error {
	if f.FormatVersion != FormatVersion {
		return fmt.Errorf("formatVersion is %d, want %d", f.FormatVersion, FormatVersion)
	}
	if f.Description == "" || f.Capture.Workload == "" {
		return errors.New("description and capture.workload are required")
	}
	if len(f.Input.Tasks) == 0 {
		return errors.New("input.tasks is empty")
	}
	containers := make(map[string]bool)
	for _, c := range f.Input.Pod.Containers {
		containers[c.Name] = true
	}
	for key := range f.Input.Pod.Annotations {
		if !domain.IsHintAnnotation(key) {
			return fmt.Errorf("input.pod.annotations: only %s hints reach an adapter", domain.HintAnnotationDomain)
		}
	}
	tids := make(map[int]bool)
	for i, t := range f.Input.Tasks {
		if t.TGID <= 0 || t.TID <= 0 || tids[t.TID] {
			return fmt.Errorf("input.tasks[%d]: TGID and TID must be positive, and each TID unique", i)
		}
		if t.Container != "" && !containers[t.Container] {
			return fmt.Errorf("input.tasks[%d].container is not in input.pod.containers", i)
		}
		tids[t.TID] = true
	}
	for i, m := range f.Expected.Matches {
		if !tids[m.TID] {
			return fmt.Errorf("expected.matches[%d].tid is not in input.tasks", i)
		}
	}
	return nil
}

// unredacted lists patterns that a redacted fixture doesn't contain.
var unredacted = []struct {
	what string
	re   *regexp.Regexp
}{
	{"a URL", regexp.MustCompile(`://`)},
	{"an absolute path", regexp.MustCompile(`(^|[\s"'=:,(])~?/[\w.]`)},
	{"a command line", regexp.MustCompile(`(^|\s)--[a-zA-Z]`)},
	{"a token", regexp.MustCompile(`(?i)\bbearer\s+\S|\beyJ[\w-]{10,}|\b(hf|sk|ghp|gho|ghs|glpat|github_pat)[-_]\w{8,}`)},
	{"an IP address", regexp.MustCompile(`\b\d{1,3}(\.\d{1,3}){3}\b`)},
	{"a hostname", regexp.MustCompile(`(?i)\b[\w-]+\.(local|internal|lan|corp|svc)\b`)},
	{"a subscriber identifier", regexp.MustCompile(`(?i)\b(imsi|imei|supi|suci|gpsi|msisdn)[-:= ]?\d|\b\d{14,16}\b`)},
}

func checkRedacted(v any, path string) error {
	switch v := v.(type) {
	case map[string]any:
		// The keys of these two come from the capture, so they are reported
		// by their sorted position. All others are fields of the format.
		// (encoding/json ignores the case of field names.)
		parent := strings.ToLower(path)
		captured := strings.HasSuffix(parent, ".labels") || strings.HasSuffix(parent, ".annotations")
		for i, key := range slices.Sorted(maps.Keys(v)) {
			name := path + "." + key
			if captured {
				name = fmt.Sprintf("%s[%d]", path, i)
				if err := checkRedacted(key, name+" key"); err != nil {
					return err
				}
			}
			if err := checkRedacted(v[key], name); err != nil {
				return err
			}
		}
	case []any:
		for i, value := range v {
			if err := checkRedacted(value, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	case string:
		what := ""
		for _, p := range unredacted {
			if p.re.MatchString(v) {
				what = p.what
			}
		}
		if hasIPv6(v) {
			what = "an IP address"
		}
		if what != "" {
			return fmt.Errorf("%s looks like it contains %s; redact it", strings.TrimPrefix(path, "."), what)
		}
	}
	return nil
}

// hasIPv6 parses whole words, so that a thread name such as "VLLM::Engine" is
// not mistaken for an address.
func hasIPv6(s string) bool {
	words := strings.FieldsFunc(s, func(r rune) bool {
		return !(r == ':' || r == '.' || r == '%' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
	})
	for _, w := range words {
		if addr, err := netip.ParseAddr(strings.TrimRight(w, ".")); err == nil && addr.Is6() && w != "::" {
			return true
		}
	}
	return false
}
