package control

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// Every example survives YAML → form data → YAML with the same meaning.
func TestFormRoundTripsTheExamples(t *testing.T) {
	ts := newTestServer(t)
	files, err := filepath.Glob("../../examples/*.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("examples: %v %v", files, err)
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		// The catalogue sample is not a harness: it never reaches the form,
		// so it never round-trips. Everything else does.
		var head struct {
			Kind string `yaml:"kind"`
		}
		if err := yaml.Unmarshal(data, &head); err != nil || head.Kind != "Harness" {
			continue
		}
		want, err := spec.Parse(data)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		var dec formDoc
		if code := ts.do(http.MethodPost, "/api/harness/decode", map[string]string{"yaml": string(data)}, &dec); code != http.StatusOK {
			t.Fatalf("%s: decode %d", f, code)
		}
		var enc encodeResult
		if code := ts.do(http.MethodPost, "/api/harness/encode", map[string]any{"doc": dec.Doc}, &enc); code != http.StatusOK {
			t.Fatalf("%s: encode %d", f, code)
		}
		got, err := spec.Parse([]byte(enc.YAML))
		if err != nil {
			t.Fatalf("%s: the form's YAML does not parse: %v\n%s", f, err, enc.YAML)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: changed meaning:\n%s", f, enc.YAML)
		}
		if !enc.Check.Valid {
			t.Errorf("%s: check %+v", f, enc.Check)
		}
	}
}

func TestEncodeForm(t *testing.T) {
	doc := `{"spec": {"prompt": "line one\nline two", "runtime": "claude-code", "budget": {"maxCostUSD": 2.5, "maxTokens": 0},
		"permissions": {"network": {"allowPrivateNetworks": false, "egress": [{"host": "api.example", "ports": [443, 8443]}]},
		"credentials": [], "tools": {"install": ["", "git"]}}, "model": null, "target": "  "},
		"metadata": {"name": "x", "description": ""}, "kind": "Harness", "apiVersion": "hcc/v1alpha1"}`
	out, err := encodeForm(json.RawMessage(doc))
	if err != nil {
		t.Fatal(err)
	}
	// Reading order, empty values left out, the prompt as a block.
	order := []string{"apiVersion:", "kind:", "metadata:", "spec:", "runtime:", "prompt: |", "budget:", "maxCostUSD: 2.5", "permissions:", "egress:", "ports: [443, 8443]", "install: [git]"}
	last := -1
	for _, k := range order {
		i := strings.Index(out, k)
		if i < 0 || i < last {
			t.Fatalf("%q missing or out of order in:\n%s", k, out)
		}
		last = i
	}
	for _, gone := range []string{"description", "maxTokens", "allowPrivateNetworks", "credentials", "model", "target"} {
		if strings.Contains(out, gone) {
			t.Errorf("empty %s kept:\n%s", gone, out)
		}
	}
	var back map[string]any
	if err := yaml.Unmarshal([]byte(out), &back); err != nil {
		t.Fatal(err)
	}

	for name, bad := range map[string]string{
		"not an object": `["a"]`,
		"too deep":      strings.Repeat(`{"a":`, 20) + `1` + strings.Repeat(`}`, 20),
		"broken":        `{"a":`,
	} {
		if _, err := encodeForm(json.RawMessage(bad)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestHarnessFormAPI(t *testing.T) {
	ts := newTestServer(t)
	var out map[string]any
	if code := ts.do(http.MethodPost, "/api/harness/decode", map[string]string{"yaml": "a: [b"}, &out); code != http.StatusBadRequest {
		t.Errorf("broken YAML: %d", code)
	}
	var enc encodeResult
	ts.do(http.MethodPost, "/api/harness/encode", map[string]any{"doc": map[string]any{"spec": map[string]any{"prompt": "hi"}}}, &enc)
	if enc.Check.Valid || len(enc.Check.Errors) == 0 {
		t.Errorf("an incomplete harness is valid: %+v", enc.Check)
	}
	var l formLimits
	if code := ts.do(http.MethodGet, "/api/harness/limits", nil, &l); code != http.StatusOK || l.MaxCPUs != spec.MaxCPUs || l.Defaults.Timeout != "30m0s" || len(l.ApprovalAction) == 0 {
		t.Errorf("limits: %d %+v", code, l)
	}
}

func FuzzEncodeForm(f *testing.F) {
	f.Add([]byte(`{"spec": {"prompt": "a\nb", "budget": {"maxCostUSD": 1.5}}}`))
	f.Add([]byte(`{"a": [1, "", null, {"b": false}]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		out, err := encodeForm(json.RawMessage(data))
		if err != nil {
			return
		}
		var v any
		if err := yaml.Unmarshal([]byte(out), &v); err != nil {
			t.Fatalf("not YAML: %v\n%s", err, out)
		}
	})
}

// The form's Supervising fields ride the encoder like every other value:
// the empty supervisor name disappears, and what is filled in arrives in
// the YAML the server checks.
func TestEncodeFormSupervision(t *testing.T) {
	doc := `{"apiVersion":"hcc/v1alpha1","kind":"Harness","metadata":{"name":"boss"},
		"spec":{"runtime":"claude-code","prompt":"watch","supervisor":"",
		"supervise":{"maxStarts":4,"approve":{"enabled":true,"maxPerDay":5}}}}`
	out, err := encodeForm(json.RawMessage(doc))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"supervise:", "maxStarts: 4", "enabled: true", "maxPerDay: 5"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q missing from:\n%s", want, out)
		}
	}
	if strings.Contains(out, "supervisor") {
		t.Errorf("the empty supervisor name was kept:\n%s", out)
	}
}

// TestMCPFormCheck is the round trip the form lives by: a name-only MCP
// reference checks valid (the check resolves the catalogue entry), the
// YAML the form saves stays name-only, and reloading it shows the
// name-only reference again. And no raw spec path reaches the panel: an
// entry that is refused is named, not pathed.
func TestMCPFormCheck(t *testing.T) {
	ts := newTestServer(t)
	const github = "type: http\nurl: https://api.github.com/mcp\n"
	if code := ts.do(http.MethodPut, "/api/mcp-servers/github", map[string]string{"yaml": github}, nil); code != http.StatusOK {
		t.Fatalf("put github: %d", code)
	}
	encode := func(servers []any) encodeResult {
		t.Helper()
		var out encodeResult
		doc := map[string]any{
			"apiVersion": "hcc/v1alpha1", "kind": "Harness",
			"metadata": map[string]any{"name": "a"},
			"spec": map[string]any{
				"runtime": "claude-code", "prompt": "hi",
				"mcp": map[string]any{"servers": servers},
				// A resolved remote server reaches its host, so the
				// allowlist has to hold it, as a run would demand.
				"permissions": map[string]any{
					"network": map[string]any{
						"egress": []any{map[string]any{"host": "api.github.com"}},
					},
				},
			},
		}
		if code := ts.do(http.MethodPost, "/api/harness/encode", map[string]any{"doc": doc}, &out); code != http.StatusOK {
			t.Fatalf("encode: %d", code)
		}
		return out
	}
	r := encode([]any{map[string]any{"name": "github"}})
	if !r.Check.Valid {
		t.Fatalf("the name-only reference is not valid: %v", r.Check.Errors)
	}
	if !strings.Contains(r.YAML, "name: github") || strings.Contains(r.YAML, "url:") {
		t.Errorf("the saved YAML is not name-only:\n%s", r.YAML)
	}
	// Reloading the saved YAML shows the name-only reference again.
	var form formDoc
	if code := ts.do(http.MethodPost, "/api/harness/decode", map[string]any{"yaml": r.YAML}, &form); code != http.StatusOK {
		t.Fatalf("decode: %d", code)
	}
	harness, ok := form.Doc.(map[string]any)
	if !ok {
		t.Fatalf("the decoded doc is not a mapping: %+v", form.Doc)
	}
	spec := harness["spec"].(map[string]any)
	servers := spec["mcp"].(map[string]any)["servers"].([]any)
	entry, ok := servers[0].(map[string]any)
	if !ok || entry["name"] != "github" {
		t.Fatalf("the reloaded entry = %+v", servers[0])
	}
	if _, has := entry["url"]; has {
		t.Errorf("the reloaded entry carries the resolved url: %+v", entry)
	}
	// An entry that is both a reference and a definition is refused in the
	// server's name, never in a raw spec path.
	bad := encode([]any{map[string]any{"name": "github", "url": "https://api.github.com/mcp", "command": "uvx"}})
	if bad.Check.Valid {
		t.Fatal("the both-ways entry is valid")
	}
	if len(bad.Check.Errors) == 0 || !strings.HasPrefix(bad.Check.Errors[0], "MCP server github:") {
		t.Errorf("errors = %v", bad.Check.Errors)
	}
	for _, e := range bad.Check.Errors {
		if strings.Contains(e, "spec.mcp.servers[") {
			t.Errorf("a raw spec path reached the panel: %s", e)
		}
	}
	// A name the catalogue does not hold is refused in its name.
	missing := encode([]any{map[string]any{"name": "missing"}})
	if missing.Check.Valid || !strings.Contains(strings.Join(missing.Check.Errors, " "), "MCP server missing") {
		t.Errorf("the unknown name: %+v", missing.Check)
	}
}

// The catalogue sample in examples/ loads as a catalogue, and every entry
// in it passes the check the catalogue's own saves pass.
func TestMCPCatalogueSample(t *testing.T) {
	data, err := os.ReadFile("../../examples/mcp-catalogue.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var f mcpServersFile
	if err := yaml.Unmarshal(data, &f); err != nil {
		t.Fatalf("the sample does not load as a catalogue: %v", err)
	}
	if len(f.Servers) != 2 {
		t.Fatalf("the sample holds %d servers", len(f.Servers))
	}
	for name, srv := range f.Servers {
		// The file stores entries without their name key: the map key is
		// the name, as the catalogue's own saves write them.
		srv.Name = name
		if err := spec.ValidateMCPServer(srv); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// --- the defaults view ---

// mark renders a def flag the way the tests below compare it.
func mark(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// effectiveText is the document the long way round: parsed, defaulted and
// marshalled - what the endpoint's lines must spell out verbatim.
func effectiveText(t *testing.T, doc string) string {
	t.Helper()
	h, err := spec.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(h); err != nil {
		t.Fatal(err)
	}
	if err := enc.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func joinLines(res defaultsResult) string {
	var b strings.Builder
	for i, l := range res.Lines {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(l.Text)
	}
	return b.String()
}

func postDefaults(t *testing.T, ts *testServer, doc string) defaultsResult {
	t.Helper()
	var res defaultsResult
	if code := ts.do(http.MethodPost, "/api/harness/defaults", map[string]string{"yaml": doc}, &res); code != http.StatusOK {
		t.Fatalf("defaults: %d", code)
	}
	return res
}

// TestHarnessDefaults is the view the YAML page shows: the parser's own
// effective document, line for line, with the lines a default filled in
// marked and the lines a person wrote not.
func TestHarnessDefaults(t *testing.T) {
	ts := newTestServer(t)

	const minimal = `apiVersion: hcc/v1alpha1
kind: Harness
metadata:
  name: minimal
spec:
  runtime: claude-code
  prompt: hi
`
	res := postDefaults(t, ts, minimal)
	if got, want := joinLines(res), effectiveText(t, minimal); got != want {
		t.Errorf("the view is not the effective YAML verbatim:\n%s\n---\n%s", got, want)
	}
	// What a person wrote is theirs; what a default filled in is marked.
	// The last entry is the document's final newline.
	want := []string{
		"apiVersion: hcc/v1alpha1|0", "kind: Harness|0", "metadata:|0", "  name: minimal|0",
		"spec:|0", "  runtime: claude-code|0", "  prompt: hi|0",
		"  target: local|1", "  sandbox:|1", "    image: claude-code|1", "    cpus: 1|1",
		"    memoryMiB: 1024|1", "    diskMiB: 4096|1", "    timeout: 30m0s|1",
		"  budget:|1", "    maxCostUSD: 1|1", "    maxTokens: 1000000|1", "|0",
	}
	var got []string
	for _, l := range res.Lines {
		got = append(got, l.Text+"|"+mark(l.Def))
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the marks are wrong:\n%s", strings.Join(got, "\n"))
	}

	// Sequences and normalization: the host a person wrote keeps its line
	// even though the effective value was normalized; the item that wrote
	// no ports gets the default one, marked, and the item that wrote its
	// own does not.
	const egressDoc = `apiVersion: hcc/v1alpha1
kind: Harness
metadata:
  name: egress-probe
spec:
  runtime: claude-code
  prompt: hi
  permissions:
    network:
      egress:
        - host: Example.COM.
        - host: other.example
          ports: [443, 8443]
`
	res = postDefaults(t, ts, egressDoc)
	if got, want := joinLines(res), effectiveText(t, egressDoc); got != want {
		t.Errorf("the view is not the effective YAML verbatim:\n%s\n---\n%s", got, want)
	}
	var seq []string
	for _, l := range res.Lines {
		s := strings.TrimSpace(l.Text)
		if s == "ports:" || s == "- 443" || s == "- 8443" || strings.HasPrefix(s, "- host:") {
			seq = append(seq, s+"|"+mark(l.Def))
		}
	}
	wantSeq := []string{
		"- host: example.com|0",
		"ports:|1", "- 443|1",
		"- host: other.example|0",
		"ports:|0", "- 443|0", "- 8443|0",
	}
	if !reflect.DeepEqual(seq, wantSeq) {
		t.Errorf("the sequence marks are wrong:\n%s", strings.Join(seq, "\n"))
	}

	// A block scalar's own lines wear the key's mark, and a wrapped
	// scalar's continuations do too: the prompt was written either way.
	const blockDoc = `apiVersion: hcc/v1alpha1
kind: Harness
metadata:
  name: block-probe
spec:
  runtime: claude-code
  prompt: |-
    line one
    line two
`
	res = postDefaults(t, ts, blockDoc)
	for _, l := range res.Lines {
		s := strings.TrimSpace(l.Text)
		if (s == "line one" || s == "line two") && l.Def {
			t.Errorf("%q is marked a default; the person wrote the prompt", s)
		}
	}
	wrapDoc := "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata:\n  name: wrap-probe\nspec:\n  runtime: claude-code\n  prompt: " + strings.Repeat("word ", 60) + "\n"
	res = postDefaults(t, ts, wrapDoc)
	for i, l := range res.Lines {
		if !strings.HasPrefix(strings.TrimSpace(l.Text), "prompt:") {
			continue
		}
		if l.Def {
			t.Error("the written prompt is marked a default")
		}
		if i+1 < len(res.Lines) {
			next := res.Lines[i+1]
			if !strings.HasPrefix(strings.TrimSpace(next.Text), "target:") && next.Def {
				t.Errorf("the wrapped prompt's continuation is marked: %q", next.Text)
			}
		}
		break
	}

	// Broken or refused YAML has no effective view: the call says why.
	for name, bad := range map[string]string{
		"unknown field": "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata:\n  name: x\nspec:\n  runtime: claude-code\n  prompt: hi\n  bogus: 1\n",
		"broken yaml":   "apiVersion: [",
		"no prompt":     "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata:\n  name: x\nspec:\n  runtime: claude-code\n",
	} {
		var out map[string]any
		if code := ts.do(http.MethodPost, "/api/harness/defaults", map[string]string{"yaml": bad}, &out); code != http.StatusBadRequest {
			t.Errorf("%s: %d", name, code)
		}
	}
}

// TestHarnessDefaultsResolvesCatalogue: a name-only MCP reference is YAML
// a run accepts, so the view resolves it the way the check does and shows
// the entry that would run.
func TestHarnessDefaultsResolvesCatalogue(t *testing.T) {
	ts := newTestServer(t)
	const github = "type: http\nurl: https://api.github.com/mcp\n"
	if code := ts.do(http.MethodPut, "/api/mcp-servers/github", map[string]string{"yaml": github}, nil); code != http.StatusOK {
		t.Fatalf("put github: %d", code)
	}
	const doc = `apiVersion: hcc/v1alpha1
kind: Harness
metadata:
  name: mcp-probe
spec:
  runtime: claude-code
  prompt: hi
  mcp:
    servers:
      - name: github
`
	joined := joinLines(postDefaults(t, ts, doc))
	if !strings.Contains(joined, "url: https://api.github.com/mcp") {
		t.Errorf("the catalogue reference did not resolve:\n%s", joined)
	}
}

// TestHarnessDefaultsCarryNoSecretValues: the spec holds a secret's name,
// never its value. A credential stored under that name stays out of the
// stored YAML - the download's source - and out of the defaults view.
func TestHarnessDefaultsCarryNoSecretValues(t *testing.T) {
	requireCredentialStore(t)
	ts := newTestServer(t)
	const value = "fake-value-the-test-looks-for"
	body := map[string]any{"kind": "secret", "secret": value, "hosts": []string{}}
	if code := ts.do(http.MethodPut, "/api/credentials/gh-token", body, nil); code != http.StatusOK {
		t.Fatalf("store credential: %d", code)
	}
	const doc = `apiVersion: hcc/v1alpha1
kind: Harness
metadata:
  name: secret-agent
spec:
  runtime: claude-code
  prompt: hi
  permissions:
    secrets:
      - name: gh-token
        env: GH_TOKEN
`
	if code := ts.do(http.MethodPut, "/api/harnesses", map[string]string{"yaml": doc, "replaces": ""}, nil); code != http.StatusOK {
		t.Fatalf("save harness: %d", code)
	}
	var one struct {
		YAML string `json:"yaml"`
	}
	if code := ts.do(http.MethodGet, "/api/harnesses/secret-agent", nil, &one); code != http.StatusOK {
		t.Fatalf("get harness: %d", code)
	}
	if !strings.Contains(one.YAML, "gh-token") {
		t.Errorf("the stored YAML does not name the secret:\n%s", one.YAML)
	}
	if strings.Contains(one.YAML, value) {
		t.Error("the stored YAML carries the secret's value")
	}
	for _, l := range postDefaults(t, ts, doc).Lines {
		if strings.Contains(l.Text, value) {
			t.Errorf("the defaults view carries the secret's value: %q", l.Text)
		}
	}
}

// The defaults endpoint is the form's, behind the same door: a call
// without a session is refused like every other.
func TestHarnessDefaultsNeedsASession(t *testing.T) {
	ts := newTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/harness/defaults",
		strings.NewReader(`{"yaml":"apiVersion: hcc/v1alpha1"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	ts.s.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("no session: %d", rec.Code)
	}
}

// FuzzEffectiveLines feeds the defaults view's walker whatever the editor
// could hold. The answer is either a refusal or lines that spell the
// effective document out verbatim - the invariant the page shows.
func FuzzEffectiveLines(f *testing.F) {
	f.Add([]byte("apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata:\n  name: x\nspec:\n  runtime: claude-code\n  prompt: hi\n"))
	f.Add([]byte("apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata:\n  name: x\nspec:\n  runtime: claude-code\n  prompt: |\n    a\n    b\n  permissions:\n    network:\n      egress:\n        - host: a.example\n"))
	f.Add([]byte("apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata:\n  name: x\nspec:\n  runtime: claude-code\n  prompt: hi\n  env: {A: b, C: d}\n  mcp: {servers: [{name: s, url: http://x/y}]}\n"))
	f.Add([]byte("not yaml: ["))
	f.Fuzz(func(t *testing.T, data []byte) {
		lines, err := effectiveLines(data)
		if err != nil {
			return
		}
		h, err := spec.Parse(data)
		if err != nil {
			t.Fatalf("effectiveLines accepted what Parse refuses: %v", err)
		}
		var buf bytes.Buffer
		enc := yaml.NewEncoder(&buf)
		enc.SetIndent(2)
		if err := enc.Encode(h); err != nil {
			t.Fatal(err)
		}
		if err := enc.Close(); err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for i, l := range lines {
			if i > 0 {
				b.WriteString("\n")
			}
			b.WriteString(l.Text)
		}
		if b.String() != buf.String() {
			t.Fatalf("the lines are not the effective document:\n%s\n---\n%s", b.String(), buf.String())
		}
	})
}
