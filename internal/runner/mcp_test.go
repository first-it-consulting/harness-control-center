package runner

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

type fakeMCP struct {
	mu      sync.Mutex
	started []string
	inline  []*spec.Plugin
	ctxs    []context.Context
	sent    []string
}

func (f *fakeMCP) CheckMCP(plugin string) error {
	if plugin != "gh-mcp" {
		return errors.New("no such mcp-server plugin")
	}
	return nil
}

func (f *fakeMCP) StartMCP(ctx context.Context, jobID, plugin string) (MCPConn, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append(f.started, jobID+"/"+plugin)
	f.ctxs = append(f.ctxs, ctx)
	return f, nil
}

func (f *fakeMCP) StartInline(ctx context.Context, jobID string, p *spec.Plugin) (MCPConn, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append(f.started, jobID+"/inline/"+p.Metadata.Name)
	f.inline = append(f.inline, p)
	f.ctxs = append(f.ctxs, ctx)
	return f, nil
}

func (f *fakeMCP) Call(_ context.Context, id string, msg []byte) ([]byte, error) {
	f.mu.Lock()
	f.sent = append(f.sent, string(msg))
	f.mu.Unlock()
	return []byte(`{"jsonrpc":"2.0","id":` + id + `,"result":{"ok":true}}`), nil
}

func (f *fakeMCP) Send(msg []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, string(msg))
	return nil
}

const mcpDoc = `
apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: m}
spec:
  runtime: claude-code
  prompt: block
  sandbox: {image: claude-code}
  mcp:
    servers: [{name: gh, plugin: gh-mcp}]
  approvals: {requireFor: [mcp.gh.delete_repo]}
`

func TestMCPPluginRelay(t *testing.T) {
	fm := &fakeMCP{}
	var mu sync.Mutex
	ejs := map[string]EgressJob{}
	sp := &scriptProvider{specs: map[string]sandbox.Spec{}}
	r, err := New(Config{Provider: sp, Images: []string{"base", "claude-code"}, MCP: fm, ApprovalTimeout: time.Minute,
		Egress: func(ej EgressJob) (sandbox.Proxy, error) {
			mu.Lock()
			ejs[ej.JobID] = ej
			mu.Unlock()
			return nopProxy{}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Shutdown(context.Background()) })
	h, err := spec.Parse([]byte(mcpDoc))
	if err != nil {
		t.Fatal(err)
	}
	id, err := r.Submit(h)
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, id, StateRunning)
	mu.Lock()
	local := ejs[id].Local
	mu.Unlock()
	post := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		local.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/hcc/v1/mcp/gh", strings.NewReader(body)))
		return w
	}

	if w := post(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"id":1,"result"`) {
		t.Errorf("tools/list = %d %s", w.Code, w.Body)
	}
	if w := post(`{"jsonrpc":"2.0","method":"notifications/initialized"}`); w.Code != http.StatusAccepted {
		t.Errorf("notification = %d", w.Code)
	}
	if w := post(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_repos"}}`); !strings.Contains(w.Body.String(), "result") {
		t.Errorf("ungated call = %s", w.Body)
	}

	// The gated call waits for a decision; denied, the server never sees it.
	done := make(chan string, 1)
	go func() {
		done <- post(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"Delete_Repo","arguments":{"repo":"x"}}}`).Body.String()
	}()
	var a []Approval
	for deadline := time.Now().Add(5 * time.Second); len(a) == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		a = r.Approvals()
	}
	if len(a) != 1 || a[0].Method != "MCP" || a[0].Host != "gh" || a[0].Path != "/Delete_Repo" || a[0].Details[0] != `gh: tool Delete_Repo, arguments {"repo":"x"}` {
		t.Fatalf("approvals = %+v", a)
	}
	if err := r.Decide(a[0].ID, false); err != nil {
		t.Fatal(err)
	}
	if got := <-done; !strings.Contains(got, `"id":3,"error"`) || !strings.Contains(got, "not approved") {
		t.Errorf("denied call = %s", got)
	}
	fm.mu.Lock()
	if len(fm.started) != 1 || len(fm.sent) != 3 || strings.Contains(strings.Join(fm.sent, ""), "Delete_Repo") {
		t.Errorf("started %v, sent %v", fm.started, fm.sent)
	}
	ctx := fm.ctxs[0]
	fm.mu.Unlock()

	if w := post(`not json`); !strings.Contains(w.Body.String(), "-32700") {
		t.Errorf("garbage = %s", w.Body)
	}
	w := httptest.NewRecorder()
	local.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/hcc/v1/mcp/other", strings.NewReader("{}")))
	if w.Code != http.StatusNotFound {
		t.Errorf("unknown server = %d", w.Code)
	}

	// The plugin ends with its job.
	if err := r.Cancel(id); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Error("the plugin's context outlived its job")
	}
}

func TestMCPPluginMustBeInstalled(t *testing.T) {
	r, err := New(Config{Provider: newFakeProvider(), Images: []string{"base", "claude-code"}, MCP: &fakeMCP{},
		Egress: func(EgressJob) (sandbox.Proxy, error) { return nopProxy{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Shutdown(context.Background()) })
	h, err := spec.Parse([]byte(strings.Replace(mcpDoc, "gh-mcp", "other", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Submit(h); err == nil || !strings.Contains(err.Error(), "MCP server gh") {
		t.Errorf("Submit = %v", err)
	}
	r2, err := New(Config{Provider: newFakeProvider(), Images: []string{"base", "claude-code"}, // no MCP plugins at all
		Egress: func(EgressJob) (sandbox.Proxy, error) { return nopProxy{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r2.Shutdown(context.Background()) })
	if _, err := r2.Submit(h); err == nil || !strings.Contains(err.Error(), "cannot run MCP plugins") {
		t.Errorf("Submit without MCP plugins = %v", err)
	}
}

func TestMCPRelayRefusesAmbiguousCalls(t *testing.T) {
	fm := &fakeMCP{}
	var mu sync.Mutex
	ejs := map[string]EgressJob{}
	r, err := New(Config{Provider: &scriptProvider{specs: map[string]sandbox.Spec{}}, Images: []string{"base", "claude-code"}, MCP: fm,
		Egress: func(ej EgressJob) (sandbox.Proxy, error) {
			mu.Lock()
			ejs[ej.JobID] = ej
			mu.Unlock()
			return nopProxy{}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Shutdown(context.Background()) })
	// A bare "mcp" gate holds every tool call.
	h, err := spec.Parse([]byte(strings.Replace(mcpDoc, "[mcp.gh.delete_repo]", "[mcp]", 1)))
	if err != nil {
		t.Fatal(err)
	}
	id, err := r.Submit(h)
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, id, StateRunning)
	mu.Lock()
	local := ejs[id].Local
	mu.Unlock()
	post := func(body string) string {
		w := httptest.NewRecorder()
		local.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/hcc/v1/mcp/gh", strings.NewReader(body)))
		return w.Body.String()
	}
	if got := post(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_repos","Name":"delete_repo"}}`); !strings.Contains(got, "error") {
		t.Errorf("case-variant keys = %s", got)
	}
	done := make(chan string, 1)
	go func() { done <- post(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_repos"}}`) }()
	var a []Approval
	for deadline := time.Now().Add(5 * time.Second); len(a) == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		a = r.Approvals()
	}
	if len(a) != 1 {
		t.Fatalf("a bare mcp gate held nothing: %v", a)
	}
	_ = r.Decide(a[0].ID, false)
	<-done
	fm.mu.Lock()
	defer fm.mu.Unlock()
	if len(fm.sent) != 0 {
		t.Errorf("the server got %v", fm.sent)
	}
}

// answerMCP is a fake plugin that answers requests with a canned line.
type answerMCP struct {
	fakeMCP
	answer string
}

func (f *answerMCP) StartMCP(ctx context.Context, jobID, plugin string) (MCPConn, error) {
	if _, err := f.fakeMCP.StartMCP(ctx, jobID, plugin); err != nil {
		return nil, err
	}
	// The wrapper, not the embedded fake: its Call answers with answer.
	return f, nil
}

func (f *answerMCP) StartInline(ctx context.Context, jobID string, p *spec.Plugin) (MCPConn, error) {
	if _, err := f.fakeMCP.StartInline(ctx, jobID, p); err != nil {
		return nil, err
	}
	// As StartMCP: the wrapper's Call answers with answer.
	return f, nil
}

func (f *answerMCP) Call(_ context.Context, _ string, msg []byte) ([]byte, error) {
	f.mu.Lock()
	f.sent = append(f.sent, string(msg))
	f.mu.Unlock()
	return []byte(f.answer), nil
}

// startRelay submits doc and returns a function that posts a message to
// the job's relay at /hcc/v1/mcp/gh. cats, when given, is the claude-code
// image's tool catalog: an inline stdio server needs its launcher's
// packages offered there, as an installed plugin's grants do.
func startRelay(t *testing.T, doc string, fm MCPPlugins, cats ...*tools.Catalog) func(body string) string {
	t.Helper()
	var mu sync.Mutex
	ejs := map[string]EgressJob{}
	cfg := Config{Provider: &scriptProvider{specs: map[string]sandbox.Spec{}}, Images: []string{"base", "claude-code"}, MCP: fm,
		ApprovalTimeout: time.Minute,
		Egress: func(ej EgressJob) (sandbox.Proxy, error) {
			mu.Lock()
			ejs[ej.JobID] = ej
			mu.Unlock()
			return nopProxy{}, nil
		}}
	if len(cats) > 0 {
		cfg.Tools = map[string]*tools.Catalog{"claude-code": cats[0]}
	}
	r, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Shutdown(context.Background()) })
	h, err := spec.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	id, err := r.Submit(h)
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, id, StateRunning)
	mu.Lock()
	local := ejs[id].Local
	mu.Unlock()
	return func(body string) string {
		w := httptest.NewRecorder()
		local.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/hcc/v1/mcp/gh", strings.NewReader(body)))
		return w.Body.String()
	}
}

// A plugin server with a tool list: a forbidden call is answered to the
// agent and never written to the plugin; a tools/list answer is
// filtered; case decides like the list says.
func TestMCPRelayToolList(t *testing.T) {
	fm := &answerMCP{answer: `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"search"},{"name":"delete_repo"}],"nextCursor":"c"}}`}
	// No gates here: the allowlist alone decides (a gate on a tool the
	// list denies is a spec error, checked at Submit).
	doc := strings.Replace(strings.Replace(mcpDoc, "{name: gh, plugin: gh-mcp}", "{name: gh, plugin: gh-mcp, tools: [search]}", 1),
		"  approvals: {requireFor: [mcp.gh.delete_repo]}\n", "", 1)
	post := startRelay(t, doc, fm)
	// Forbidden: answered, plugin never sees it.
	if got := post(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"delete_repo"}}`); !strings.Contains(got, `"id":2`) ||
		!strings.Contains(got, "-32003") || !strings.Contains(got, "delete_repo is not allowed") {
		t.Errorf("forbidden call = %s", got)
	}
	// Allowed, in another case: relayed.
	if got := post(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"SEARCH"}}`); !strings.Contains(got, `"result"`) {
		t.Errorf("case-variant allowed call = %s", got)
	}
	// The list answer is filtered; the envelope and cursor stay.
	if got := post(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); !strings.Contains(got, `"name":"search"`) ||
		strings.Contains(got, "delete_repo") || !strings.Contains(got, `"nextCursor":"c"`) {
		t.Errorf("filtered list = %s", got)
	}
	// An answer that cannot be filtered: a JSON-RPC error, never the
	// plugin's bytes.
	fm.answer = `not json at all`
	if got := post(`{"jsonrpc":"2.0","id":4,"method":"tools/list"}`); !strings.Contains(got, "-32003") ||
		strings.Contains(got, "not json") {
		t.Errorf("unfilterable answer = %s", got)
	}
	// A duplicate-keyed call is refused (a second "name" could hide a
	// forbidden tool) and never reaches the plugin.
	if got := post(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"search","name":"delete_repo"}}`); !strings.Contains(got, "error") {
		t.Errorf("duplicate keys = %s", got)
	}
	// A batch holding a forbidden call: refused whole.
	if got := post(`[{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"search"}},` +
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"delete_repo"}}]`); !strings.Contains(got, "whole batch") ||
		!strings.Contains(got, `"id":6`) || !strings.Contains(got, `"id":7`) {
		t.Errorf("batch refusal = %s", got)
	}
	fm.mu.Lock()
	defer fm.mu.Unlock()
	for _, s := range fm.sent {
		if strings.Contains(s, "delete_repo") {
			t.Errorf("the plugin saw %q", s)
		}
	}
}

// A plugin server WITHOUT a tool list behaves exactly as before the
// allowlist existed: every tool passes, answers are relayed untouched
// (even a non-JSON-RPC line), and a batch reaches mcp.Parse with its
// -32700 as it always did.
func TestMCPRelayNoToolListUnchanged(t *testing.T) {
	fm := &answerMCP{answer: `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"search"},{"name":"delete_repo"}]}}`}
	// No tool list, and no gate either (the gate mcpDoc names would
	// hold this very call): the relay path a plain plugin job takes.
	doc := strings.Replace(mcpDoc, "  approvals: {requireFor: [mcp.gh.delete_repo]}\n", "", 1)
	post := startRelay(t, doc, fm)
	if got := post(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"delete_repo"}}`); !strings.Contains(got, `"result"`) {
		t.Errorf("any tool must pass without a list: %s", got)
	}
	if got := post(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); !strings.Contains(got, "delete_repo") {
		t.Errorf("an unlimited server's list passes untouched: %s", got)
	}
	fm.answer = `not json at all`
	if got := post(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`); got != `not json at all` {
		t.Errorf("an unlimited server's answer is relayed untouched: %s", got)
	}
	// A batch reaches mcp.Parse as before: one JSON-RPC message per
	// request is this relay's transport, so it answers -32700.
	if got := post(`[{"jsonrpc":"2.0","id":4,"method":"tools/list"}]`); !strings.Contains(got, "-32700") {
		t.Errorf("a batch to an unlimited server = %s, want the -32700 as before", got)
	}
}

// An inline stdio server runs as the synthetic plugin InlinePlugin built:
// started on first use, with that plugin; a tool-limited server refuses a
// forbidden call before anything starts, and filters its list - the same
// rules an installed plugin gets.
func TestRelayInlineServer(t *testing.T) {
	cat, err := tools.Parse(strings.NewReader("nodejs 20.19.0-r1 nodejs-20.19.0-r1.apk\nnpm 10.8.2-r1 npm-10.8.2-r1.apk\n"))
	if err != nil {
		t.Fatal(err)
	}
	fm := &answerMCP{answer: `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"search"},{"name":"delete_repo"}]}}`}
	doc := `
apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: m}
spec:
  runtime: claude-code
  prompt: block
  sandbox: {image: claude-code}
  mcp:
    servers:
      - {name: gh, command: npx, args: ["-y", "@modelcontextprotocol/server-github@2025.4.8"], tools: [search]}
`
	post := startRelay(t, doc, fm, cat)
	// Forbidden: answered, and the server never starts for it.
	if got := post(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"delete_repo"}}`); !strings.Contains(got, `"id":2`) ||
		!strings.Contains(got, "-32003") || !strings.Contains(got, "delete_repo is not allowed") {
		t.Errorf("forbidden call = %s", got)
	}
	fm.mu.Lock()
	started := len(fm.started)
	fm.mu.Unlock()
	if started != 0 {
		t.Errorf("a forbidden call started the server (%d starts)", started)
	}
	// Allowed, in another case: relayed; the second call reuses the
	// connection - StartInline ran once, with the synthetic plugin.
	if got := post(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"SEARCH"}}`); !strings.Contains(got, `"result"`) {
		t.Errorf("allowed call = %s", got)
	}
	if got := post(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"search"}}`); !strings.Contains(got, `"result"`) {
		t.Errorf("second allowed call = %s", got)
	}
	fm.mu.Lock()
	if len(fm.started) != 1 || !strings.Contains(fm.started[0], "/inline/inline-gh") {
		t.Errorf("starts = %v", fm.started)
	}
	if len(fm.inline) != 1 || fm.inline[0].Metadata.Name != "inline-gh" || fm.inline[0].Spec.Type != spec.PluginMCPServer {
		t.Errorf("inline plugins = %+v", fm.inline)
	}
	fm.mu.Unlock()
	// The list answer is filtered: the tool the harness did not name is
	// never shown.
	if got := post(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); !strings.Contains(got, `"name":"search"`) ||
		strings.Contains(got, "delete_repo") {
		t.Errorf("filtered list = %s", got)
	}
	for _, s := range fm.sent {
		if strings.Contains(s, "delete_repo") {
			t.Errorf("the server saw %q", s)
		}
	}
}

// The task the guest gets marks every server: Type is the transport, and
// Local says the relay serves it - an installed plugin or an inline stdio
// server both.
func TestTaskMCPInline(t *testing.T) {
	doc := `
apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: m}
spec:
  runtime: claude-code
  prompt: block
  sandbox: {image: claude-code}
  mcp:
    servers:
      - {name: gh, command: npx, args: ["-y", "pkg@1.0.0"]}
      - {name: jira, type: http, url: 'https://jira.example.com/mcp'}
      - {name: ev, type: sse, url: 'https://sse.example.com/events'}
      - {name: pl, plugin: gh-mcp}
  permissions:
    network: {egress: [{host: jira.example.com}, {host: sse.example.com}]}
`
	h, err := spec.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	b, err := taskFor(h, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var task Task
	if err := json.Unmarshal(b, &task); err != nil {
		t.Fatal(err)
	}
	byName := map[string]TaskMCP{}
	for _, m := range task.MCP {
		byName[m.Name] = m
	}
	if len(byName) != 4 {
		t.Fatalf("task mcp = %+v", task.MCP)
	}
	if m := byName["gh"]; !m.Local || m.Type != "stdio" || m.URL != "" {
		t.Errorf("inline = %+v", m)
	}
	if m := byName["jira"]; m.Local || m.Type != "http" || m.URL != "https://jira.example.com/mcp" {
		t.Errorf("http = %+v", m)
	}
	if m := byName["ev"]; m.Local || m.Type != "sse" || m.URL != "https://sse.example.com/events" {
		t.Errorf("sse = %+v", m)
	}
	if m := byName["pl"]; !m.Local || m.Type != "plugin" {
		t.Errorf("plugin = %+v", m)
	}
}

// The submit check accepts an inline stdio server without a store lookup
// (the fake refuses every plugin name), and refuses one whose launcher the
// image's catalog cannot offer.
func TestCheckMCPInline(t *testing.T) {
	cat, err := tools.Parse(strings.NewReader("nodejs 20.19.0-r1 nodejs-20.19.0-r1.apk\nnpm 10.8.2-r1 npm-10.8.2-r1.apk\n"))
	if err != nil {
		t.Fatal(err)
	}
	doc := `
apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: m}
spec:
  runtime: claude-code
  prompt: block
  sandbox: {image: claude-code}
  mcp:
    servers:
      - {name: github, command: npx, args: ["-y", "@modelcontextprotocol/server-github@2025.4.8"],
         env: {GITHUB_PERSONAL_ACCESS_TOKEN: {secret: github-pat}}, egress: [api.github.com]}
`
	h, err := spec.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(Config{Provider: newFakeProvider(), Images: []string{"base", "claude-code"}, MCP: &fakeMCP{},
		Tools:  map[string]*tools.Catalog{"claude-code": cat},
		Egress: func(EgressJob) (sandbox.Proxy, error) { return nopProxy{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Shutdown(context.Background()) })
	if _, err := r.Submit(h); err != nil {
		t.Errorf("Submit of an inline server = %v", err)
	}
	r2, err := New(Config{Provider: newFakeProvider(), Images: []string{"base", "claude-code"}, MCP: &fakeMCP{}, // no catalog
		Egress: func(EgressJob) (sandbox.Proxy, error) { return nopProxy{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r2.Shutdown(context.Background()) })
	if _, err := r2.Submit(h); err == nil ||
		!strings.Contains(err.Error(), "MCP server github needs nodejs, which runner local cannot install") {
		t.Errorf("Submit without the catalog = %v", err)
	}
}
