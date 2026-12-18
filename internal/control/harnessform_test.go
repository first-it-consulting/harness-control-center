package control

import (
	"encoding/json"
	"net/http"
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
