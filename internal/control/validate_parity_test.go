package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// TestValidationParity is the drift guard for the client's field rules. The web
// form (internal/control/web/validate.js) mirrors the server's numeric bounds so
// a field can say what the server will say before Save. Two copies of a bound
// drift the moment one is edited, so this feeds one fixture of good and bad
// samples per rule through BOTH the real spec validator (Go) and validate.js
// (node), and fails on any disagreement. A rule with no good sample, or no bad
// one, fails too - a range never tested on both sides proves nothing.
func TestValidationParity(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed; the JS validator is only checked in the browser")
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "validation-cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Path  string          `json:"path"`
		Value json.RawMessage `json:"value"`
		Ok    bool            `json:"ok"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("the fixture is empty")
	}

	jsAccept := jsCheckNumbers(t, node, raw)
	if len(jsAccept) != len(cases) {
		t.Fatalf("node answered %d cases, the fixture has %d", len(jsAccept), len(cases))
	}

	good, bad := map[string]int{}, map[string]int{}
	for i, c := range cases {
		if c.Ok {
			good[c.Path]++
		} else {
			bad[c.Path]++
		}
		// The fixture's own "ok" is a claim; check it against Go first, so a
		// sample that mis-states the server is caught, then against JS.
		goOK := goAcceptsPath(t, c.Path, c.Value)
		if goOK != c.Ok {
			t.Errorf("%s = %s: the server says accept=%v but the fixture claims %v", c.Path, c.Value, goOK, c.Ok)
		}
		if jsAccept[i] != goOK {
			t.Errorf("%s = %s: server accepts=%v but validate.js accepts=%v (drift)", c.Path, c.Value, goOK, jsAccept[i])
		}
	}
	seen := map[string]bool{}
	for _, c := range cases {
		seen[c.Path] = true
	}
	for path := range seen {
		if good[path] == 0 {
			t.Errorf("rule %s has no good (accepted) sample", path)
		}
		if bad[path] == 0 {
			t.Errorf("rule %s has no bad (rejected) sample", path)
		}
	}
}

// goAcceptsPath builds a harness with just this field set to value and asks the
// real spec validator whether that path is refused. Any parse failure (a value
// that will not even load) counts as refused.
func goAcceptsPath(t *testing.T, path string, value json.RawMessage) bool {
	t.Helper()
	// A base minimal enough to be shaped right; the field under test is the
	// only thing that must be judged. Other complaints (a model block that
	// now needs a name, a sandbox left to its defaults) are FieldErrors at
	// OTHER paths and are ignored - only a refusal naming THIS path rejects.
	base := map[string]any{
		"apiVersion": "hcc/v1alpha1",
		"kind":       "Harness",
		"metadata":   map[string]any{"name": "parity"},
		"spec":       map[string]any{"runtime": "claude-code", "prompt": "hi"},
	}
	// A "[]" on any segment means "a one-element list here, judge its single
	// element" (a host, a secret env name, a tool to install). The server
	// addresses that element at "[0]", so the marker becomes "[0]" for matching.
	matchPath := strings.ReplaceAll(path, "[]", "[0]")
	setPath(base, strings.Split(path, "."), jsonValue(t, value))
	doc, err := yaml.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	h, perr := spec.Parse(doc)
	var verr error
	if perr == nil {
		verr = h.Validate()
	}
	if perr == nil && verr == nil {
		return true
	}
	if fieldErrorNamesPath(perr, matchPath) || fieldErrorNamesPath(verr, matchPath) {
		return false
	}
	// An error exists but does not name this path. If the harness was judged
	// at all (some FieldError present), the other complaints are the base's,
	// not this field's - accept. If nothing loaded as a harness (a fraction in
	// a whole-number field yields no FieldError), that is a refusal too.
	if !hasAnyFieldError(perr) && !hasAnyFieldError(verr) {
		return false
	}
	return true
}

// hasAnyFieldError reports whether the error tree holds at least one
// *spec.FieldError (a validation complaint) as opposed to a plain decode error.
func hasAnyFieldError(err error) bool {
	if err == nil {
		return false
	}
	if _, ok := errors.AsType[*spec.FieldError](err); ok {
		return true
	}
	// A joined error's branches are not reached by errors.AsType (it follows
	// only single wraps), so descend them by hand, then step down one single
	// wrap. Recursion covers a joined error reached through any number of wraps.
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		return slices.ContainsFunc(joined.Unwrap(), hasAnyFieldError)
	}
	if inner := errors.Unwrap(err); inner != nil {
		return hasAnyFieldError(inner)
	}
	return false
}

// fieldErrorNamesPath walks the (possibly joined) validation error and reports
// whether any FieldError is addressed at exactly this path.
func fieldErrorNamesPath(err error, path string) bool {
	if err == nil {
		return false
	}
	if fe, ok := errors.AsType[*spec.FieldError](err); ok && fe.Path == path {
		return true
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		return slices.ContainsFunc(joined.Unwrap(), func(e error) bool { return fieldErrorNamesPath(e, path) })
	}
	if inner := errors.Unwrap(err); inner != nil {
		return fieldErrorNamesPath(inner, path)
	}
	return false
}

// jsonValue turns a fixture literal into a Go value that keeps its JSON type:
// a quoted string stays a string (host names, env names, cron, durations), true
// /false stay a bool, and anything else is a number handled by jsonNumber so it
// marshals back as a YAML number rather than a string or "8192.0".
func jsonValue(t *testing.T, raw json.RawMessage) any {
	t.Helper()
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return nil
	}
	switch s[0] {
	case '"':
		var str string
		if err := json.Unmarshal(raw, &str); err != nil {
			t.Fatal(err)
		}
		return str
	case 't', 'f':
		var b bool
		if err := json.Unmarshal(raw, &b); err != nil {
			t.Fatal(err)
		}
		return b
	default:
		return jsonNumber(t, raw)
	}
}

// jsonNumber turns a JSON literal into an int64 or float64 so it marshals back
// as a YAML number, not a string.
func jsonNumber(t *testing.T, raw json.RawMessage) any {
	t.Helper()
	s := strings.TrimSpace(string(raw))
	if strings.ContainsAny(s, ".eE") {
		var f float64
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	var n int64
	if err := json.Unmarshal(raw, &n); err != nil {
		t.Fatal(err)
	}
	return n
}

// setPath writes a value into a nested map, creating the maps along the way. A
// key ending in "[]" is a one-element list at that level: "…egress[].host"
// builds egress: [ { host: value } ], and a trailing "…install[]" with a string
// value builds install: [ value ] (the value is the list element itself).
func setPath(m map[string]any, keys []string, value any) {
	for i, k := range keys {
		last := i == len(keys)-1
		if list := strings.HasSuffix(k, "[]"); list {
			name := strings.TrimSuffix(k, "[]")
			if last {
				m[name] = []any{value}
				return
			}
			elem := map[string]any{}
			m[name] = []any{elem}
			m = elem
			continue
		}
		if last {
			m[k] = value
			return
		}
		next, _ := m[k].(map[string]any)
		if next == nil {
			next = map[string]any{}
			m[k] = next
		}
		m = next
	}
}

// jsCheckNumbers runs validate.js over every case in node and returns the
// accept/reject answers, index-aligned with the fixture.
func jsCheckNumbers(t *testing.T, node string, casesJSON []byte) []bool {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("web", "validate.js"))
	if err != nil {
		t.Fatal(err)
	}
	url := "file:///" + strings.TrimPrefix(filepath.ToSlash(abs), "/")
	dir := t.TempDir()
	src := fmt.Sprintf(`
import { check } from %q;
const cases = %s;
console.log(JSON.stringify(cases.map((c) => check(c.path, c.value) === null)));
`, url, string(casesJSON))
	file := filepath.Join(dir, "check.mjs")
	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, file).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var answers []bool
	if err := json.Unmarshal(out, &answers); err != nil {
		t.Fatalf("node output %q: %v", string(out), err)
	}
	return answers
}
