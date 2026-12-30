package control

import (
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/first-it-consulting/harness-control-center/internal/policy"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// The harness catalogue (harnesses.yaml, next to models.yaml) holds a
// per-harness thinking-budget default. The Control Center resolves it into
// a harness's spec.model.thinkingTokens before it checks, explains and
// submits, so the runner and hcc explain see the effective budget. An
// agent's own thinkingTokens always wins; a default that would break the
// spec bounds, or reach maxOutputTokens, is not applied (the agent then
// runs without a cap). The library file on disk is never rewritten.

func iptr(n int) *int { return &n }

// resolveHarness is a claude-code harness with a model and no budget.
func resolveHarness(t *testing.T) *spec.Harness {
	t.Helper()
	h, err := spec.Parse([]byte(atEndpoint("worker", "http://lab.lan:11434")))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// catalogWith is a catalogue holding one claude-code entry.
func catalogWith(tokens *int) HarnessCatalog {
	return HarnessCatalog{Harnesses: []HarnessDefaults{{Name: spec.RuntimeClaudeCode, ThinkingTokens: tokens}}}
}

func TestHarnessCatalogMissingFileUsesDefault(t *testing.T) {
	ts := newTestServer(t)
	cat, err := ts.s.loadHarnessCatalog()
	if err != nil {
		t.Fatalf("a missing catalogue must load: %v", err)
	}
	d, ok := cat.Defaults("claude-code")
	if !ok {
		t.Fatalf("the built-in catalogue has no claude-code: %+v", cat.Harnesses)
	}
	if d.ThinkingTokens == nil || *d.ThinkingTokens != 8000 {
		t.Errorf("the built-in claude-code budget = %v, want 8000", d.ThinkingTokens)
	}
}

func TestHarnessCatalogRejects(t *testing.T) {
	cases := []struct{ name, doc string }{
		{"unknown field", "harnesses:\n  - name: claude-code\n    thinkingTokens: 8000\n    bogus: 1\n"},
		{"budget below the minimum", "harnesses:\n  - name: claude-code\n    thinkingTokens: 500\n"},
		{"budget above the maximum", "harnesses:\n  - name: claude-code\n    thinkingTokens: 300000\n"},
		{"duplicate harness", "harnesses:\n  - name: claude-code\n    thinkingTokens: 8000\n  - name: claude-code\n    thinkingTokens: 4000\n"},
		{"unknown harness name", "harnesses:\n  - name: codex\n    thinkingTokens: 8000\n"},
		{"output below the minimum", "harnesses:\n  - name: claude-code\n    maxOutputTokens: 500\n"},
		{"output above the maximum", "harnesses:\n  - name: claude-code\n    maxOutputTokens: 300000\n"},
		{"turns below the minimum", "harnesses:\n  - name: claude-code\n    maxTurns: -1\n"},
		{"turns above the maximum", "harnesses:\n  - name: claude-code\n    maxTurns: 1001\n"},
		{"effort outside the set", "harnesses:\n  - name: claude-code\n    effort: ultra\n"},
		{"effort in the wrong case", "harnesses:\n  - name: claude-code\n    effort: High\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := newTestServer(t)
			if err := os.WriteFile(ts.s.harnessesPath(), []byte(tc.doc), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := ts.s.loadHarnessCatalog(); err == nil {
				t.Errorf("%s: the catalogue loaded without an error", tc.name)
			}
		})
	}
}

func TestResolveAppliesDefault(t *testing.T) {
	h := resolveHarness(t)
	if applied := resolveHarnessDefaults(h, catalogWith(iptr(8000))); !applied {
		t.Error("the default was not applied to an agent with no budget")
	}
	if h.Spec.Model.ThinkingTokens != 8000 {
		t.Errorf("thinkingTokens = %d, want 8000", h.Spec.Model.ThinkingTokens)
	}
}

func TestResolveKeepsAgentValue(t *testing.T) {
	h := resolveHarness(t)
	h.Spec.Model.ThinkingTokens = 2048
	if applied := resolveHarnessDefaults(h, catalogWith(iptr(8000))); applied {
		t.Error("the catalogue overrode the agent's own budget")
	}
	if h.Spec.Model.ThinkingTokens != 2048 {
		t.Errorf("thinkingTokens = %d, want the agent's 2048", h.Spec.Model.ThinkingTokens)
	}
}

func TestResolveSkipsWhenOverMaxOutput(t *testing.T) {
	h := resolveHarness(t)
	h.Spec.Model.MaxOutputTokens = 4000
	if applied := resolveHarnessDefaults(h, catalogWith(iptr(8000))); applied {
		t.Error("a default reaching maxOutputTokens was applied")
	}
	if h.Spec.Model.ThinkingTokens != 0 {
		t.Errorf("thinkingTokens = %d, want 0 (not applied)", h.Spec.Model.ThinkingTokens)
	}
}

func TestResolveZeroMeansNoCap(t *testing.T) {
	h := resolveHarness(t)
	if applied := resolveHarnessDefaults(h, catalogWith(iptr(0))); applied {
		t.Error("a zero default was applied as a cap")
	}
	if h.Spec.Model.ThinkingTokens != 0 {
		t.Errorf("thinkingTokens = %d, want 0", h.Spec.Model.ThinkingTokens)
	}
}

// TestRunSubmitsResolvedBudget checks the document s.run hands the runner
// carries the resolved budget: with no catalogue file the built-in default
// (8000) reaches a claude-code agent that asked for none.
func TestRunSubmitsResolvedBudget(t *testing.T) {
	ts := newTestServer(t)
	doc := ts.s.applyHarnessDefaults([]byte(atEndpoint("worker", "http://lab.lan:11434")))
	h, err := spec.Parse(doc)
	if err != nil {
		t.Fatalf("the resolved document does not parse: %v", err)
	}
	if h.Spec.Model.ThinkingTokens != 8000 {
		t.Errorf("the runner would get thinkingTokens %d, want 8000", h.Spec.Model.ThinkingTokens)
	}
}

func TestExplainShowsHarnessBudget(t *testing.T) {
	ts := newTestServer(t)
	doc := ts.s.applyHarnessDefaults([]byte(atEndpoint("worker", "http://lab.lan:11434")))
	chk, _ := checkHarness(string(doc))
	explained := strings.Join(chk.Explain, "\n")
	if !strings.Contains(explained, "up to 8,000 tokens per answer") {
		t.Errorf("the explanation lost the budget:\n%s", explained)
	}
	if !strings.Contains(explained, "Claude Code") {
		t.Errorf("the explanation does not name the harness as the budget's source:\n%s", explained)
	}

	// With no cap in the catalogue, the explanation says the harness decides.
	if err := os.WriteFile(ts.s.harnessesPath(), []byte("harnesses:\n  - name: claude-code\n    thinkingTokens: 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc = ts.s.applyHarnessDefaults([]byte(atEndpoint("worker", "http://lab.lan:11434")))
	chk, _ = checkHarness(string(doc))
	explained = strings.Join(chk.Explain, "\n")
	if !strings.Contains(explained, "decides") {
		t.Errorf("with no cap the explanation does not say the harness decides:\n%s", explained)
	}
}

// TestHarnessDefaultsRoundTrip guards the resolution's safety: the document
// applyHarnessDefaults marshals must parse back to the very same harness,
// so the runner runs what the Control Center checked and explained.
func TestHarnessDefaultsRoundTrip(t *testing.T) {
	h := resolveHarness(t)
	h.Spec.Model.ThinkingTokens = 8000
	data, err := yaml.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	again, err := spec.Parse(data)
	if err != nil {
		t.Fatalf("the resolved document does not parse back: %v", err)
	}
	if !reflect.DeepEqual(h, again) {
		t.Errorf("marshal/parse changed the harness:\nbefore %+v\nafter  %+v", h, again)
	}
}

// TestCheckEndpointResolvesBudget pins the wiring through the HTTP layer:
// POST /api/check resolves the catalogue's thinking budget into the harness
// it explains, so the check a person reviews before a run names the budget
// the run would use. Without the resolution wired into checkDoc the harness
// would explain as uncapped instead, and this would not find the budget.
func TestCheckEndpointResolvesBudget(t *testing.T) {
	ts := newTestServer(t)
	var c Check
	ts.do(http.MethodPost, "/api/check", map[string]string{"yaml": atEndpoint("worker", "http://lab.lan:11434")}, &c)
	if !c.Valid {
		t.Fatalf("the harness did not check: %v", c.Errors)
	}
	if explained := strings.Join(c.Explain, "\n"); !strings.Contains(explained, "up to 8,000 tokens per answer") {
		t.Errorf("the check did not resolve the budget:\n%s", explained)
	}
}

// harnessCatalogEntry is one entry of the GET /api/harness-catalog answer.
type harnessCatalogEntry struct {
	Name           string `json:"name"`
	DisplayName    string `json:"displayName"`
	ThinkingTokens int    `json:"thinkingTokens"`
}

// TestHarnessCatalogGetAnswers lists the built-in catalogue: the one
// harness hcc can run, with its budget and the name a person reads.
func TestHarnessCatalogGetAnswers(t *testing.T) {
	ts := newTestServer(t)
	var out struct {
		Harnesses []harnessCatalogEntry `json:"harnesses"`
	}
	if code := ts.do(http.MethodGet, "/api/harness-catalog", nil, &out); code != http.StatusOK {
		t.Fatalf("GET /api/harness-catalog = %d", code)
	}
	if len(out.Harnesses) != 1 || out.Harnesses[0].Name != "claude-code" {
		t.Fatalf("the catalogue is %+v", out.Harnesses)
	}
	if out.Harnesses[0].DisplayName != "Claude Code" || out.Harnesses[0].ThinkingTokens != 8000 {
		t.Errorf("the built-in entry = %+v", out.Harnesses[0])
	}
}

// TestHarnessCatalogPutSavesAndValidates: a save writes the budget and the
// next read shows it; a budget the spec would reject is refused and leaves
// the file alone.
func TestHarnessCatalogPutSavesAndValidates(t *testing.T) {
	ts := newTestServer(t)
	var out map[string]any
	if code := ts.do(http.MethodPut, "/api/harness-catalog/claude-code", map[string]any{"thinkingTokens": 999999}, &out); code != http.StatusBadRequest {
		t.Errorf("PUT with an out-of-range budget = %d, want 400", code)
	}
	if _, err := ts.s.loadHarnessCatalog(); err != nil {
		t.Fatalf("a refused save must not write the file: %v", err)
	}
	if code := ts.do(http.MethodPut, "/api/harness-catalog/claude-code", map[string]any{"thinkingTokens": 4096}, &out); code != http.StatusOK {
		t.Fatalf("PUT = %d: %v", code, out)
	}
	cat, err := ts.s.loadHarnessCatalog()
	if err != nil {
		t.Fatal(err)
	}
	d, ok := cat.Defaults("claude-code")
	if !ok || d.ThinkingTokens == nil || *d.ThinkingTokens != 4096 {
		t.Errorf("the saved budget did not stick: %+v", cat.Harnesses)
	}
}

// harnessAt is a claude-code harness with a model at endpoint and no budget
// of its own, for the resolution's endpoint rules.
func harnessAt(endpoint string) *spec.Harness {
	return &spec.Harness{Spec: spec.Spec{Runtime: spec.RuntimeClaudeCode, Model: &spec.Model{Name: "m", Endpoint: endpoint}}}
}

// TestResolveSkipsAnthropicEndpoint: the catalogue's default is for models
// outside Anthropic's API. There Claude Code thinks adaptively on its own
// and the guest exports only MAX_THINKING_TOKENS, so a fixed cap would turn
// adaptive thinking into a cap nobody chose. The host is matched after
// normalising it, exactly as the guest's hcc_thinking_env does.
func TestResolveSkipsAnthropicEndpoint(t *testing.T) {
	for _, ep := range []string{"https://api.anthropic.com", "https://API.Anthropic.com.", "http://api.anthropic.com:443"} {
		h := harnessAt(ep)
		if applied := resolveHarnessDefaults(h, catalogWith(iptr(8000))); applied {
			t.Errorf("%s: the default was applied at Anthropic's API", ep)
		}
		if h.Spec.Model.ThinkingTokens != 0 {
			t.Errorf("%s: thinkingTokens = %d, want 0", ep, h.Spec.Model.ThinkingTokens)
		}
	}
}

// TestResolveSkipsEmptyEndpoint: an agent with no endpoint runs on the
// runtime's own Anthropic default, so the catalogue's default must not cap it.
func TestResolveSkipsEmptyEndpoint(t *testing.T) {
	h := harnessAt("")
	if applied := resolveHarnessDefaults(h, catalogWith(iptr(8000))); applied {
		t.Error("the default was applied to an agent with no endpoint")
	}
	if h.Spec.Model.ThinkingTokens != 0 {
		t.Errorf("thinkingTokens = %d, want 0", h.Spec.Model.ThinkingTokens)
	}
}

// TestResolveKeepsAgentValueAtAnthropic: an agent's own budget still applies
// at Anthropic's API - only the catalogue's default is skipped there.
func TestResolveKeepsAgentValueAtAnthropic(t *testing.T) {
	h := harnessAt("https://api.anthropic.com")
	h.Spec.Model.ThinkingTokens = 2048
	if applied := resolveHarnessDefaults(h, catalogWith(iptr(8000))); applied {
		t.Error("the catalogue overrode the agent's own budget")
	}
	if h.Spec.Model.ThinkingTokens != 2048 {
		t.Errorf("thinkingTokens = %d, want the agent's 2048", h.Spec.Model.ThinkingTokens)
	}
}

// TestExplainAnthropicAgentDecides: an Anthropic agent with no budget of its
// own explains as uncapped - Claude Code decides - not as carrying the
// catalogue's default.
func TestExplainAnthropicAgentDecides(t *testing.T) {
	ts := newTestServer(t)
	doc := ts.s.applyHarnessDefaults([]byte(atEndpoint("worker", "https://api.anthropic.com")))
	chk, _ := checkHarness(string(doc))
	if !chk.Valid {
		t.Fatalf("the harness did not check: %v", chk.Errors)
	}
	explained := strings.Join(chk.Explain, "\n")
	if !strings.Contains(explained, "Claude Code decides") {
		t.Errorf("an Anthropic agent's explanation does not say Claude Code decides:\n%s", explained)
	}
	if strings.Contains(explained, "8,000 tokens") {
		t.Errorf("the catalogue default reached an Anthropic agent:\n%s", explained)
	}
}

// TestSupervisorBundleMemberGetsDefault: a supervisor's member travels in the
// same bundle, so it must arrive with the catalogue's thinking budget
// resolved in, exactly as it would when run alone - not uncapped just because
// a supervisor watches it.
func TestSupervisorBundleMemberGetsDefault(t *testing.T) {
	ts := newTestServer(t)
	member := atEndpoint("member", "http://lab.lan:11434") // a member with no budget of its own
	bundle := ts.s.superviseeDocs("supervisor document", []supervisee{{name: "member", doc: member}})
	_, memberPart, ok := strings.Cut(bundle, "\n---\n")
	if !ok {
		t.Fatalf("the bundle did not append the member:\n%s", bundle)
	}
	h, err := spec.Parse([]byte(memberPart))
	if err != nil {
		t.Fatalf("the appended member does not parse: %v", err)
	}
	if h.Spec.Model.ThinkingTokens != 8000 {
		t.Errorf("the bundle member arrived with thinkingTokens %d, want the default 8000", h.Spec.Model.ThinkingTokens)
	}
}

// catalogWithOut is a catalogue holding one claude-code entry with both
// levers, so a test can set the output cap alone.
func catalogWithOut(tokens, out *int) HarnessCatalog {
	return HarnessCatalog{Harnesses: []HarnessDefaults{{Name: spec.RuntimeClaudeCode, ThinkingTokens: tokens, MaxOutputTokens: out}}}
}

func catalogWithTurns(turns *int) HarnessCatalog {
	return HarnessCatalog{Harnesses: []HarnessDefaults{{Name: spec.RuntimeClaudeCode, MaxTurns: turns}}}
}

// TestResolveAppliesTurnDefault: the catalogue's turn limit reaches a
// harness that set none. It caps the agent, not the model, so it applies
// with no model at all - the model-less early return must not skip it.
func TestResolveAppliesTurnDefault(t *testing.T) {
	h := resolveHarness(t)
	if applied := resolveHarnessDefaults(h, catalogWithTurns(iptr(40))); !applied {
		t.Error("the turn limit was not applied to a harness with none")
	}
	if h.Spec.Budget.MaxTurns != 40 {
		t.Errorf("maxTurns = %d, want 40", h.Spec.Budget.MaxTurns)
	}

	// An agent's own limit wins, as every other default yields.
	h = resolveHarness(t)
	h.Spec.Budget.MaxTurns = 5
	if applied := resolveHarnessDefaults(h, catalogWithTurns(iptr(40))); applied {
		t.Error("the catalogue overrode the agent's own turn limit")
	}
	if h.Spec.Budget.MaxTurns != 5 {
		t.Errorf("maxTurns = %d, want the agent's 5", h.Spec.Budget.MaxTurns)
	}

	// A zero default is no limit and sets nothing.
	h = resolveHarness(t)
	if applied := resolveHarnessDefaults(h, catalogWithTurns(iptr(0))); applied {
		t.Error("a zero turn default was applied as a limit")
	}
	if h.Spec.Budget.MaxTurns != 0 {
		t.Errorf("maxTurns = %d, want 0", h.Spec.Budget.MaxTurns)
	}

	// No model: the limit is still the agent's.
	noModel, err := spec.Parse([]byte(`apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: worker}
spec:
  runtime: claude-code
  prompt: hi
`))
	if err != nil {
		t.Fatal(err)
	}
	if applied := resolveHarnessDefaults(noModel, catalogWithTurns(iptr(40))); !applied {
		t.Error("a harness with no model got no turn limit")
	}
	if noModel.Spec.Budget.MaxTurns != 40 {
		t.Errorf("maxTurns = %d, want 40", noModel.Spec.Budget.MaxTurns)
	}
}

// TestResolveAppliesOutputDefault: the catalogue's output cap reaches an
// agent that set none, as the thinking budget does.
func TestResolveAppliesOutputDefault(t *testing.T) {
	h := resolveHarness(t)
	if applied := resolveHarnessDefaults(h, catalogWithOut(nil, iptr(32000))); !applied {
		t.Error("the output default was not applied to an agent with no cap")
	}
	if h.Spec.Model.MaxOutputTokens != 32000 {
		t.Errorf("maxOutputTokens = %d, want 32000", h.Spec.Model.MaxOutputTokens)
	}
}

// TestResolveKeepsAgentOutputValue: an agent's own cap wins over the
// catalogue's, as its thinking budget does.
func TestResolveKeepsAgentOutputValue(t *testing.T) {
	h := resolveHarness(t)
	h.Spec.Model.MaxOutputTokens = 4096
	if applied := resolveHarnessDefaults(h, catalogWithOut(nil, iptr(32000))); applied {
		t.Error("the catalogue overrode the agent's own output cap")
	}
	if h.Spec.Model.MaxOutputTokens != 4096 {
		t.Errorf("maxOutputTokens = %d, want the agent's 4096", h.Spec.Model.MaxOutputTokens)
	}
}

// TestHarnessCatalogPutSavesOutputCap: one save writes both levers; a cap
// the spec would reject is refused and leaves the file alone.
func TestHarnessCatalogPutSavesOutputCap(t *testing.T) {
	ts := newTestServer(t)
	var out map[string]any
	if code := ts.do(http.MethodPut, "/api/harness-catalog/claude-code", map[string]any{"maxOutputTokens": 300000}, &out); code != http.StatusBadRequest {
		t.Errorf("PUT with an out-of-range cap = %d, want 400", code)
	}
	if _, err := ts.s.loadHarnessCatalog(); err != nil {
		t.Fatalf("a refused save must not write the file: %v", err)
	}
	if code := ts.do(http.MethodPut, "/api/harness-catalog/claude-code", map[string]any{"thinkingTokens": 4096, "maxOutputTokens": 32000}, &out); code != http.StatusOK {
		t.Fatalf("PUT = %d: %v", code, out)
	}
	cat, err := ts.s.loadHarnessCatalog()
	if err != nil {
		t.Fatal(err)
	}
	d, ok := cat.Defaults("claude-code")
	if !ok || d.ThinkingTokens == nil || *d.ThinkingTokens != 4096 || d.MaxOutputTokens == nil || *d.MaxOutputTokens != 32000 {
		t.Errorf("the saved levers did not stick: %+v", cat.Harnesses)
	}
}

// TestHarnessCatalogCarriesAgentNames: the Used by tab lists the agents a
// harness governs, so the view carries their names, not only their count.
func TestHarnessCatalogCarriesAgentNames(t *testing.T) {
	ts := newTestServer(t)
	if code := ts.do(http.MethodPut, "/api/harnesses", map[string]string{"yaml": harnessNamed("worker-a", "uses claude-code")}, nil); code != http.StatusOK {
		t.Fatalf("save agent: %d", code)
	}
	var out struct {
		Harnesses []struct {
			Name   string `json:"name"`
			Agents []struct {
				Name           string `json:"name"`
				Target         string `json:"target"`
				ThinkingTokens int    `json:"thinkingTokens"`
			} `json:"agents"`
		} `json:"harnesses"`
	}
	if code := ts.do(http.MethodGet, "/api/harness-catalog", nil, &out); code != http.StatusOK {
		t.Fatalf("GET /api/harness-catalog = %d", code)
	}
	if len(out.Harnesses) != 1 || len(out.Harnesses[0].Agents) != 1 {
		t.Fatalf("the view does not carry the agents: %+v", out.Harnesses)
	}
	if a := out.Harnesses[0].Agents[0]; a.Name != "worker-a" || a.Target == "" || a.ThinkingTokens != 0 {
		t.Errorf("the agent row is wrong: %+v", a)
	}
}

// The Harnesses page offers effort and a turn limit beside the budget, so
// the catalogue answers with them: an empty effort and 0 turns mean the
// harness sets neither.
func TestHarnessCatalogCarriesEffortAndTurns(t *testing.T) {
	ts := newTestServer(t)
	var out struct {
		Harnesses []struct {
			Name     string `json:"name"`
			Effort   string `json:"effort"`
			MaxTurns int    `json:"maxTurns"`
		} `json:"harnesses"`
	}
	if code := ts.do(http.MethodPut, "/api/harness-catalog/claude-code",
		map[string]any{"effort": "high", "maxTurns": 25}, &out); code != http.StatusOK {
		t.Fatalf("PUT = %d: %v", code, out)
	}
	if len(out.Harnesses) != 1 || out.Harnesses[0].Effort != "high" || out.Harnesses[0].MaxTurns != 25 {
		t.Fatalf("the saved entry did not come back: %+v", out.Harnesses)
	}
	cat, err := ts.s.loadHarnessCatalog()
	if err != nil {
		t.Fatal(err)
	}
	d, _ := cat.Defaults("claude-code")
	if d.Effort != "high" || d.MaxTurns == nil || *d.MaxTurns != 25 {
		t.Errorf("the file holds %+v", d)
	}
	// A level the spec would refuse never reaches the file.
	if code := ts.do(http.MethodPut, "/api/harness-catalog/claude-code",
		map[string]any{"effort": "ultra"}, &out); code != http.StatusBadRequest {
		t.Errorf("PUT with an unknown effort = %d, want 400", code)
	}
}

// TestResolveAppliesEffortDefault: the catalogue's effort reaches an agent
// that named none, and an agent's own level wins. Effort is not tied to an
// endpoint the way a thinking budget is: it says how the model works
// wherever it runs.
func TestResolveAppliesEffortDefault(t *testing.T) {
	cat := HarnessCatalog{Harnesses: []HarnessDefaults{{Name: spec.RuntimeClaudeCode, Effort: "xhigh"}}}
	h := resolveHarness(t)
	if !resolveHarnessDefaults(h, cat) || h.Spec.Model.Effort != "xhigh" {
		t.Errorf("effort = %q, want the catalogue's xhigh", h.Spec.Model.Effort)
	}
	h = resolveHarness(t)
	h.Spec.Model.Effort = "low"
	resolveHarnessDefaults(h, cat)
	if h.Spec.Model.Effort != "low" {
		t.Errorf("effort = %q, want the agent's own low", h.Spec.Model.Effort)
	}
	// An empty default sets nothing, as a zero budget does.
	h = resolveHarness(t)
	resolveHarnessDefaults(h, HarnessCatalog{Harnesses: []HarnessDefaults{{Name: spec.RuntimeClaudeCode}}})
	if h.Spec.Model.Effort != "" {
		t.Errorf("effort = %q, want none", h.Spec.Model.Effort)
	}
}

// The effort level is part of what the run does, so hcc explain says it:
// the level the harness asks for, and nothing when it asks for none.
func TestExplainShowsEffort(t *testing.T) {
	cat := HarnessCatalog{Harnesses: []HarnessDefaults{{Name: spec.RuntimeClaudeCode, Effort: "xhigh"}}}
	h := resolveHarness(t)
	if !resolveHarnessDefaults(h, cat) {
		t.Fatal("the effort default was not applied")
	}
	eng, err := policy.New(h)
	if err != nil {
		t.Fatal(err)
	}
	explained := strings.Join(eng.Explain(), "\n")
	if !strings.Contains(explained, "at xhigh effort") {
		t.Errorf("the explanation does not name the effort:\n%s", explained)
	}
	h = resolveHarness(t)
	eng, err = policy.New(h)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(eng.Explain(), "\n"), "effort") {
		t.Errorf("a harness with no effort level grew an effort line:\n%s", strings.Join(eng.Explain(), "\n"))
	}
}
