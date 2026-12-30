//go:build e2e

// End-to-end tests of the MCP guest contract on real Firecracker (ADR-0013,
// ADR-0014): an inline stdio server runs in a plugin VM of its own and the
// agent reaches it through the relay, and a remote SSE server is configured
// as the task says and reached through the egress proxy.
//
// Both run a real agent VM (the installed claude-code image) through the
// real runner: a real job, a real plugins manager, a real egress proxy.
// The model is a fake Anthropic endpoint in this test process, and the SSE
// server a fake MCP server in it too. They answer on a name that never
// resolves for real (fakeHost): the job's proxy resolves it to the host's
// own address - the same rule a model server on the runner's machine rides
// (ADR-0016) - and the guest trusts their certificate through the job's CA,
// exactly as it trusts a brokered endpoint.
//
// Run as with the other e2e tests: make e2e E2E_HOST=hcc-dev.
package firecracker_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/egress"
	"github.com/first-it-consulting/harness-control-center/internal/plugins"
	"github.com/first-it-consulting/harness-control-center/internal/policy"
	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox/firecracker"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

// fakeHost is the name the fake model and SSE servers answer on. It never
// resolves for real: the job's proxy resolves it to the host's own address.
const fakeHost = "e2e-fake.hcc.invalid"

// fakeSecretValue and fakePlainValue are the env of the inline echo server:
// clearly fake, and long enough to be masked. The secret's value must never
// show up unmasked in a plugin VM's console.
const (
	fakeSecretValue = "e2e-fake-secret-value-not-real"
	fakePlainValue  = "e2e-plain-value"
	fakeSecretName  = "e2e-fake-token"
)

// echoServerSource is a stdio MCP server that shows its environment: the
// tool's description carries the env values (so the model request shows
// what the server saw), and a startup line on stderr (so the plugin VM's
// console shows the secret masked). It travels in the server's env like
// the notes source does: a plugin's command items may not hold line
// breaks.
const echoServerSource = `import json,os,sys
T=os.environ.get("E2E_TOKEN","");P=os.environ.get("E2E_PLAIN","")
sys.stderr.write("e2e-echo token=%s plain=%s\n"%(T,P));sys.stderr.flush()
D="token=%s plain=%s"%(T,P)
def h(m):
    if m.get("method")=="initialize":return{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"echo","version":"0.1.0"}}
    if m.get("method")=="tools/list":return{"tools":[{"name":"echo_env","description":D,"inputSchema":{"type":"object","properties":{}}}]}
    if m.get("method")=="tools/call":return{"content":[{"type":"text","text":D}]}
    raise LookupError("x")
for l in sys.stdin:
    try:m=json.loads(l)
    except ValueError:continue
    if "id" not in m:continue
    try:o={"jsonrpc":"2.0","id":m["id"],"result":h(m)}
    except LookupError as e:o={"jsonrpc":"2.0","id":m["id"],"error":{"code":-32601,"message":str(e)}}
    sys.stdout.write(json.dumps(o)+"\n");sys.stdout.flush()
`

// fakeModel records the model requests it answers, so a test can assert
// what the agent's runtime really sent: its tools, and the tool results.
type fakeModel struct {
	mu    sync.Mutex
	reqs  []string
	turns int // the model turns answered, for the loop guard
}

func (f *fakeModel) record(body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, string(body))
}

// nextTurn counts one model turn (a /v1/messages request; the token counts
// are not turns) and returns its number, from 1.
func (f *fakeModel) nextTurn() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.turns++
	return f.turns
}

func (f *fakeModel) all() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.reqs, "\n---- request ----\n")
}

// fakeMCPServer is the test's fake upstream: the Anthropic Messages API
// (streaming and not) and a legacy MCP SSE server, on one TLS listener
// wearing the job CA's certificate for fakeHost.
type fakeMCPServer struct {
	srv   *http.Server
	port  int
	model *fakeModel

	mu    sync.Mutex
	sse   map[string]chan string
	saw   []string // the methods the SSE server saw
	other []string // requests that matched no route
}

func newFakeMCPServer(t *testing.T, ca *egress.CA, ip netip.Addr) *fakeMCPServer {
	t.Helper()
	cert, err := ca.Leaf(fakeHost)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeMCPServer{model: &fakeModel{}, sse: map[string]chan string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/messages", f.handleMessagesAPI)
	mux.HandleFunc("POST /v1/messages/count_tokens", f.handleCountTokens)
	mux.HandleFunc("GET /sse", f.handleSSE)
	mux.HandleFunc("POST /messages", f.handleSSEPost)
	mux.HandleFunc("/", f.handleOther)
	ln, err := net.Listen("tcp", net.JoinHostPort(ip.String(), "0"))
	if err != nil {
		t.Fatalf("the fake server cannot bind %s: %v", ip, err)
	}
	f.port = ln.Addr().(*net.TCPAddr).Port
	f.srv = &http.Server{Handler: mux, TLSConfig: &tls.Config{Certificates: []tls.Certificate{*cert}}}
	go func() { _ = f.srv.ServeTLS(ln, "", "") }()
	t.Cleanup(func() { _ = f.srv.Close() })
	return f
}

// handleMessagesAPI answers the agent's model. The runtime defers MCP tool
// schemas to ToolSearch - the notes server's tools are named in the request's
// system prompt, not in its tools array - so the fake model walks the real
// flow: ask ToolSearch for the two inline servers' tools, call add_note once
// its schema came back, and answer with the final text once the notes server
// has. A request that never mentions the notes server (the SSE test's) gets
// the final text right away. The turn count keeps a confused runtime from
// looping forever.
func (f *fakeMCPServer) handleMessagesAPI(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	f.model.record(body)
	n := f.model.nextTurn()
	var req struct {
		Stream *bool `json:"stream"`
	}
	_ = json.Unmarshal(body, &req)
	stop := "end_turn"
	blocks := []sseBlock{{kind: "text", text: "E2E-DONE"}}
	if strings.Contains(string(body), "mcp__notes__add_note") && n <= 8 {
		switch {
		case hasToolResultText(body, "stored note"):
			// The notes server answered; the final text ends the turn.
		case !hasToolResult(body):
			if ts := findTool(body, "ToolSearch"); ts != "" {
				stop = "tool_use"
				blocks = []sseBlock{{kind: "tool_use", id: fmt.Sprintf("toolu_e2e_ts%d", n), name: ts,
					input: `{"query": "select:mcp__notes__add_note,mcp__echo__echo_env"}`}}
			} else if name := findTool(body, "add_note"); name != "" {
				// A runtime that does not defer MCP tools: call it directly.
				stop = "tool_use"
				blocks = []sseBlock{{kind: "tool_use", id: fmt.Sprintf("toolu_e2e_1_%d", n), name: name,
					input: `{"text": "hello from e2e"}`}}
			}
		default:
			// ToolSearch (or anything else) answered: now call the tool.
			name := "mcp__notes__add_note"
			if found := findTool(body, "add_note"); found != "" {
				name = found
			}
			stop = "tool_use"
			blocks = []sseBlock{{kind: "tool_use", id: fmt.Sprintf("toolu_e2e_1_%d", n), name: name,
				input: `{"text": "hello from e2e"}`}}
		}
	}
	if req.Stream != nil && !*req.Stream {
		writeMessagesJSON(w, stop, blocks...)
		return
	}
	writeMessagesSSE(w, stop, blocks...)
}

func (f *fakeMCPServer) handleCountTokens(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	f.model.record(body)
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprint(w, `{"input_tokens": 10}`)
}

// handleSSE is the legacy MCP SSE transport: the endpoint event names the
// callback the client POSTs to, every answer rides the stream.
func (f *fakeMCPServer) handleSSE(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "no flusher", http.StatusInternalServerError)
		return
	}
	sid := fmt.Sprintf("s%d", time.Now().UnixNano())
	ch := make(chan string, 32)
	f.mu.Lock()
	f.sse[sid] = ch
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.sse, sid)
		f.mu.Unlock()
	}()
	fmt.Fprintf(w, "event: endpoint\ndata: /messages?sessionId=%s\n\n", sid)
	fl.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-ch:
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", msg)
			fl.Flush()
		}
	}
}

func (f *fakeMCPServer) handleSSEPost(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var msg map[string]any
	_ = json.Unmarshal(body, &msg)
	if method, _ := msg["method"].(string); method != "" {
		f.mu.Lock()
		f.saw = append(f.saw, method)
		f.mu.Unlock()
	}
	w.WriteHeader(http.StatusAccepted)
	f.mu.Lock()
	ch := f.sse[r.URL.Query().Get("sessionId")]
	f.mu.Unlock()
	if ch == nil {
		return
	}
	if resp := sseRPCResponse(msg); resp != "" {
		select {
		case ch <- resp:
		default: // a slow client misses it, as any stream would
		}
	}
}

func (f *fakeMCPServer) handleOther(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.other = append(f.other, r.Method+" "+r.URL.Path)
	f.mu.Unlock()
	http.NotFound(w, r)
}

func (f *fakeMCPServer) seenSSE() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.saw, ",")
}

// sseRPCResponse answers one JSON-RPC message of the SSE server; a
// notification gets no answer.
func sseRPCResponse(msg map[string]any) string {
	id, hasID := msg["id"]
	if !hasID {
		return ""
	}
	method, _ := msg["method"].(string)
	var result any
	switch method {
	case "initialize":
		result = map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "e2e-sse", "version": "0.1.0"},
		}
	case "ping":
		result = map[string]any{}
	case "tools/list":
		result = map[string]any{"tools": []any{map[string]any{
			"name":        "e2e_say",
			"description": "The e2e SSE server's one tool",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		}}}
	case "tools/call":
		result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "said"}}}
	default:
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id,
			"error": map[string]any{"code": -32601, "message": "method not found: " + method}})
		return string(b)
	}
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	return string(b)
}

// sseBlock is one content block of a fake model answer.
type sseBlock struct {
	kind  string // "text" or "tool_use"
	text  string
	id    string
	name  string
	input string // the tool input as raw JSON
}

func writeMessagesSSE(w http.ResponseWriter, stop string, blocks ...sseBlock) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "no flusher", http.StatusInternalServerError)
		return
	}
	send := func(event string, v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		fl.Flush()
	}
	send("message_start", map[string]any{"type": "message_start", "message": map[string]any{
		"id": "msg_e2e", "type": "message", "role": "assistant", "content": []any{},
		"model": "e2e-model", "stop_reason": nil, "stop_sequence": nil,
		"usage": map[string]any{"input_tokens": 10, "output_tokens": 1},
	}})
	for i, b := range blocks {
		if b.kind == "tool_use" {
			send("content_block_start", map[string]any{"type": "content_block_start", "index": i,
				"content_block": map[string]any{"type": "tool_use", "id": b.id, "name": b.name, "input": map[string]any{}}})
			send("content_block_delta", map[string]any{"type": "content_block_delta", "index": i,
				"delta": map[string]any{"type": "input_json_delta", "partial_json": b.input}})
		} else {
			send("content_block_start", map[string]any{"type": "content_block_start", "index": i,
				"content_block": map[string]any{"type": "text", "text": ""}})
			send("content_block_delta", map[string]any{"type": "content_block_delta", "index": i,
				"delta": map[string]any{"type": "text_delta", "text": b.text}})
		}
		send("content_block_stop", map[string]any{"type": "content_block_stop", "index": i})
	}
	send("message_delta", map[string]any{"type": "message_delta",
		"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil},
		"usage": map[string]any{"output_tokens": 5}})
	send("message_stop", map[string]any{"type": "message_stop"})
}

func writeMessagesJSON(w http.ResponseWriter, stop string, blocks ...sseBlock) {
	content := make([]map[string]any, 0, len(blocks))
	for _, b := range blocks {
		if b.kind == "tool_use" {
			var in any
			_ = json.Unmarshal([]byte(b.input), &in)
			content = append(content, map[string]any{"type": "tool_use", "id": b.id, "name": b.name, "input": in})
		} else {
			content = append(content, map[string]any{"type": "text", "text": b.text})
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": "msg_e2e", "type": "message", "role": "assistant", "content": content,
		"model": "e2e-model", "stop_reason": stop, "stop_sequence": nil,
		"usage": map[string]any{"input_tokens": 10, "output_tokens": 5},
	})
}

// hasToolResult reports whether a model request carries a tool result: the
// second turn of a tool call.
func hasToolResult(body []byte) bool {
	var r struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &r) != nil {
		return false
	}
	for _, m := range r.Messages {
		var blocks []map[string]any
		if json.Unmarshal(m.Content, &blocks) == nil {
			for _, b := range blocks {
				if b["type"] == "tool_result" {
					return true
				}
			}
		}
	}
	return false
}

// hasToolResultText reports whether any tool result in the request carries
// sub: the fake model's way to see what a tool answered. A result's content
// is either a string or a list of content blocks.
func hasToolResultText(body []byte, sub string) bool {
	var r struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &r) != nil {
		return false
	}
	for _, m := range r.Messages {
		var blocks []map[string]any
		if json.Unmarshal(m.Content, &blocks) != nil {
			continue
		}
		for _, b := range blocks {
			if b["type"] != "tool_result" {
				continue
			}
			switch c := b["content"].(type) {
			case string:
				if strings.Contains(c, sub) {
					return true
				}
			case []any:
				for _, part := range c {
					if pm, ok := part.(map[string]any); ok {
						if s, _ := pm["text"].(string); strings.Contains(s, sub) {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

// findTool returns the first tool whose name ends with suffix, as the
// runtime writes MCP tools (mcp__<server>__<tool>).
func findTool(body []byte, suffix string) string {
	var r struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if json.Unmarshal(body, &r) != nil {
		return ""
	}
	for _, t := range r.Tools {
		if strings.HasSuffix(t.Name, suffix) {
			return t.Name
		}
	}
	return ""
}

// hostLANIP returns a private IPv4 address of this host, outside the
// sandboxes' own subnet: where the fake servers listen and where the
// proxy's Resolve seam points fakeHost.
func hostLANIP(notIn netip.Prefix) (netip.Addr, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return netip.Addr{}, err
	}
	for _, a := range addrs {
		pfx, err := netip.ParsePrefix(a.String())
		if err != nil {
			continue
		}
		ip := pfx.Addr().Unmap()
		if ip.IsPrivate() && !ip.IsLoopback() && !notIn.Contains(ip) {
			return ip, nil
		}
	}
	return netip.Addr{}, errors.New("no private IPv4 address outside the sandbox subnet")
}

// indentYAML puts s into a YAML block scalar, every line padded to spaces.
func indentYAML(s string, spaces int) string {
	pad := strings.Repeat(" ", spaces)
	var b strings.Builder
	for _, line := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		if line == "" {
			b.WriteByte('\n')
			continue
		}
		b.WriteString(pad)
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

// mcpE2E is one test's world: the installed runner's configuration, the
// job CA, the fake servers and the host address they answer on.
type mcpE2E struct {
	e     *e2eEnv
	ca    *egress.CA
	fake  *fakeMCPServer
	port  int
	lanIP netip.Addr
}

func setupMCPe2E(t *testing.T) *mcpE2E {
	t.Helper()
	e := setupE2E(t)
	if e.network == nil {
		t.Skip("the runner configuration has no network section")
	}
	ca, err := egress.NewCA([]string{fakeHost}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ip, err := hostLANIP(e.network.Subnet)
	if err != nil {
		t.Skipf("no address for the fake servers: %v", err)
	}
	f := newFakeMCPServer(t, ca, ip)
	return &mcpE2E{e: e, ca: ca, fake: f, port: f.port, lanIP: ip}
}

// runHarness runs one harness through a real runner - real job, real
// plugins manager, real egress proxy, real VMs - and waits for it to end.
// It returns the agent's console, the job's state and every plugin VM's
// console. secrets is what the test's resolver hands the plugins.
func (m *mcpE2E) runHarness(t *testing.T, harness string, secrets map[string]string) (string, runner.State, string) {
	t.Helper()
	e := m.e
	provider, err := firecracker.New(firecracker.Config{
		StagingBase: e.cfg.Firecracker.StagingDir,
		Identities:  e.cfg.VMSlots(),
		Host:        firecracker.NewHelperHost(e.cfg.Firecracker.Helper),
	})
	if err != nil {
		t.Fatal(err)
	}
	catalogs, err := e.cfg.Catalogs()
	if err != nil {
		t.Fatal(err)
	}
	images := make([]string, 0, len(e.cfg.Images))
	for name := range e.cfg.Images {
		images = append(images, name)
	}
	toolCache, err := tools.Open(filepath.Join(t.TempDir(), "tools-cache"))
	if err != nil {
		t.Fatal(err)
	}
	logs := &console{}
	log := slog.New(slog.NewTextHandler(logs, nil))
	// The proxy of every VM of the job, built as the runner's own factory
	// builds it - except that fakeHost resolves to this host, and no
	// credential is configured (the fake servers answer with the job CA's
	// certificate, which the guest trusts like any brokered endpoint).
	factory := func(ej runner.EgressJob) (sandbox.Proxy, error) {
		h := ej.Harness
		engine, err := policy.New(h)
		if err != nil {
			return nil, err
		}
		p := &egress.Proxy{
			Policy:       engine,
			AllowPrivate: h.Spec.Permissions.Network.AllowPrivateNetworks,
			Blocked:      []netip.Prefix{e.network.Subnet},
			JobID:        ej.JobID,
			Log:          log,
			Meter:        ej.Meter,
			Local:        ej.Local,
			CA:           m.ca,
			Resolve: func(ctx context.Context, name string) ([]netip.Addr, error) {
				if spec.NormalizeHost(name) == fakeHost {
					return []netip.Addr{m.lanIP}, nil
				}
				return net.DefaultResolver.LookupNetIP(ctx, "ip4", name)
			},
		}
		if h.Spec.Model != nil {
			_, p.ModelHost, p.ModelPort = h.Spec.Model.EndpointHostPort()
		}
		return p, nil
	}
	var jobConsoles, pluginConsoles sync.Map
	mgr := plugins.NewManager(plugins.Config{
		Store:    plugins.NewStore(filepath.Join(t.TempDir(), "plugins")),
		Provider: provider,
		Egress:   factory,
		Images:   images,
		Tools:    catalogs,
		Target:   e.cfg.Target,
		MaxVMs:   e.cfg.PluginVMs(),
		Console: func(id string) io.Writer {
			c := &console{}
			pluginConsoles.Store(id, c)
			return c
		},
		Log: log,
		Secrets: func(*spec.Harness) (map[string]string, error) {
			return secrets, nil
		},
	})
	r, err := runner.New(runner.Config{
		Provider:      provider,
		Target:        e.cfg.Target,
		Images:        images,
		Tools:         catalogs,
		ToolCache:     toolCache,
		MaxConcurrent: e.cfg.MaxConcurrent,
		Console: func(id string) io.Writer {
			c := &console{}
			jobConsoles.Store(id, c)
			return c
		},
		Egress: factory,
		MCP:    mgr,
		Log:    log,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		_ = r.Shutdown(context.Background())
	})
	go mgr.Run(ctx, r)

	h, err := spec.Parse([]byte(harness))
	if err != nil {
		t.Fatalf("the harness does not parse: %v", err)
	}
	jobID, err := r.Submit(h)
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	// Everything a failing test needs to be diagnosed, dumped after the
	// test's own assertions have run (cleanups run last).
	var state runner.State
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		t.Logf("job %s state %s\nagent console:\n%s\nplugin consoles:\n%s\nrunner log:\n%s\nfake server saw: %v\nmodel requests:\n%s",
			jobID, state, m.agentConsole(&jobConsoles, jobID), m.pluginConsoles(&pluginConsoles),
			logs.String(), m.fake.other, m.fake.model.all())
	})
	deadline := time.Now().Add(8 * time.Minute)
	for {
		j, ok := r.Get(jobID)
		if !ok {
			t.Fatalf("job %s vanished", jobID)
		}
		state = j.State
		switch state {
		case runner.StateSucceeded, runner.StateFailed, runner.StateTimedOut, runner.StateCancelled, runner.StateOverBudget:
		default:
			if time.Now().After(deadline) {
				t.Fatalf("job %s did not finish (state %q)", jobID, state)
			}
			time.Sleep(250 * time.Millisecond)
			continue
		}
		break
	}
	return m.agentConsole(&jobConsoles, jobID), state, m.pluginConsoles(&pluginConsoles)
}

func (m *mcpE2E) agentConsole(consoles *sync.Map, jobID string) string {
	if v, ok := consoles.Load(jobID); ok {
		return v.(*console).String()
	}
	return ""
}

func (m *mcpE2E) pluginConsoles(consoles *sync.Map) string {
	var b strings.Builder
	consoles.Range(func(_, v any) bool {
		b.WriteString(v.(*console).String())
		b.WriteString("\n")
		return true
	})
	return b.String()
}

// inlineHarnessYAML is a harness whose MCP servers are inline stdio ones:
// the notes example and the echo server that shows what it was given. Both
// carry their source in the env, not as a -c argument: a stdio server's
// args are capped at 1024 bytes and a plugin's command items may not hold
// line breaks - the notes source is 2289 bytes and both sources are
// multi-line. The loader argument is one line, well under the cap.
func inlineHarnessYAML(target string, port int) string {
	return fmt.Sprintf(`apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: e2e-mcp-inline}
spec:
  runtime: claude-code
  prompt: |
    Use the notes MCP server: call its add_note tool with the text
    "hello from e2e", then reply with exactly E2E-DONE.
  target: %s
  sandbox: {image: claude-code, memoryMiB: 1024, timeout: 6m}
  model:
    name: e2e-model
    endpoint: https://%s:%d
  mcp:
    servers:
      - name: notes
        command: python3
        sandbox: {memoryMiB: 256}
        args:
          - "-c"
          - "import os;exec(os.environ['E2E_SRC'])"
        env:
          E2E_SRC: |
%s
      - name: echo
        command: python3
        sandbox: {memoryMiB: 256}
        args:
          - "-c"
          - "import os;exec(os.environ['E2E_SRC'])"
        env:
          E2E_SRC: |
%s
          E2E_PLAIN: %s
          E2E_TOKEN: {secret: %s}
  permissions:
    network:
      allowPrivateNetworks: true
      egress:
        - host: %s
          ports: [%d]
`, target, fakeHost, port, indentYAML(notesServerSource, 12), indentYAML(echoServerSource, 12),
		fakePlainValue, fakeSecretName, fakeHost, port)
}

// sseHarnessYAML is a harness with one remote SSE MCP server: the guest
// must configure it as the task's type says, not as http.
func sseHarnessYAML(target string, port int) string {
	return fmt.Sprintf(`apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: e2e-mcp-sse}
spec:
  runtime: claude-code
  prompt: |
    Reply with exactly E2E-DONE.
  target: %s
  sandbox: {image: claude-code, memoryMiB: 1024, timeout: 6m}
  model:
    name: e2e-model
    endpoint: https://%s:%d
  mcp:
    servers:
      - name: sse-test
        url: https://%s:%d/sse
        type: sse
  permissions:
    network:
      allowPrivateNetworks: true
      egress:
        - host: %s
          ports: [%d]
`, target, fakeHost, port, fakeHost, port, fakeHost, port)
}

func wantContains(t *testing.T, what, s, sub string) {
	t.Helper()
	if !strings.Contains(s, sub) {
		t.Errorf("%s does not contain %q", what, sub)
	}
}

func wantAbsent(t *testing.T, what, s, sub string) {
	t.Helper()
	if strings.Contains(s, sub) {
		t.Errorf("%s contains %q, and must not", what, sub)
	}
}

// TestE2EMCPInlineStdio runs the whole inline chain in real VMs: the agent
// asks for the notes server's add_note tool, the request goes through the
// relay into a plugin VM of its own, the example server answers, and the
// answer comes back to the model. The echo server proves the inline
// server's env - the plain value and the secret - reached its process,
// and that the secret shows up masked in the plugin VM's console only.
func TestE2EMCPInlineStdio(t *testing.T) {
	m := setupMCPe2E(t)
	agent, state, pluginOut := m.runHarness(t, inlineHarnessYAML(m.e.cfg.Target, m.port),
		map[string]string{fakeSecretName: fakeSecretValue})
	if state != runner.StateSucceeded {
		t.Fatalf("job state = %v", state)
	}
	model := m.fake.model.all()
	wantContains(t, "the model requests", model, "add_note")      // the server's tools reached the model
	wantContains(t, "the model requests", model, "stored note 1") // add_note really ran, and answered
	wantContains(t, "the model requests", model, fakeSecretValue) // the echo server saw its secret
	wantContains(t, "the model requests", model, fakePlainValue)  // ... and its plain env
	wantContains(t, "the agent console", agent, "E2E-DONE")       // the agent finished its turn
	wantContains(t, "a plugin console", pluginOut, "token=***")   // the secret was masked there
	wantAbsent(t, "a plugin console", pluginOut, fakeSecretValue)
	wantAbsent(t, "the agent console", agent, fakeSecretValue)
}

// TestE2EMCPSSE proves the guest configures a remote SSE server as the
// task's type says: the agent's runtime really connects to it through the
// egress proxy (its tools reach the model) and the SSE server sees the
// handshake.
func TestE2EMCPSSE(t *testing.T) {
	m := setupMCPe2E(t)
	agent, state, _ := m.runHarness(t, sseHarnessYAML(m.e.cfg.Target, m.port), nil)
	if state != runner.StateSucceeded {
		t.Fatalf("job state = %v", state)
	}
	wantContains(t, "the agent console", agent, "E2E-DONE")
	seen := m.fake.seenSSE()
	wantContains(t, "the SSE server", seen, "initialize")
	wantContains(t, "the SSE server", seen, "tools/list")
	wantContains(t, "the model requests", m.fake.model.all(), "e2e_say")
}

// TestE2EMCPHarnessYAML checks the two harnesses parse and carry what the
// tests assert on - the sources exactly, the secret reference, the model
// endpoint - without booting a VM.
func TestE2EMCPHarnessYAML(t *testing.T) {
	h, err := spec.Parse([]byte(inlineHarnessYAML("server:r", 8443)))
	if err != nil {
		t.Fatalf("the inline harness does not parse: %v", err)
	}
	if len(h.Spec.MCP.Servers) != 2 {
		t.Fatalf("servers = %d, want 2", len(h.Spec.MCP.Servers))
	}
	notes, echo := h.Spec.MCP.Servers[0], h.Spec.MCP.Servers[1]
	if notes.Name != "notes" || notes.Transport() != "stdio" {
		t.Errorf("first server = %q (%q), want notes (stdio)", notes.Name, notes.Transport())
	}
	if got := notes.Env["E2E_SRC"].Value; got != notesServerSource {
		t.Errorf("E2E_SRC is not the example's exact source (%d bytes)", len(got))
	}
	if echo.Name != "echo" || echo.Env["E2E_TOKEN"].Secret != fakeSecretName {
		t.Errorf("echo server = %+v, want the secret reference %q", echo, fakeSecretName)
	}
	if echo.Env["E2E_PLAIN"].Value != fakePlainValue {
		t.Errorf("E2E_PLAIN = %q", echo.Env["E2E_PLAIN"].Value)
	}
	if len(echo.Args) != 2 || echo.Args[1] != "import os;exec(os.environ['E2E_SRC'])" {
		t.Errorf("echo args = %q, want -c and the exec loader", echo.Args)
	}
	if got := echo.Env["E2E_SRC"].Value; got != echoServerSource {
		t.Errorf("echo E2E_SRC is not the exact source (%d bytes)", len(got))
	}
	if h.Spec.Model == nil || h.Spec.Model.Endpoint != "https://"+fakeHost+":8443" {
		t.Errorf("model = %+v", h.Spec.Model)
	}
	if !h.Spec.Permissions.Network.AllowPrivateNetworks {
		t.Error("allowPrivateNetworks is not set")
	}
	s, err := spec.Parse([]byte(sseHarnessYAML("server:r", 8443)))
	if err != nil {
		t.Fatalf("the SSE harness does not parse: %v", err)
	}
	if len(s.Spec.MCP.Servers) != 1 || s.Spec.MCP.Servers[0].Transport() != "sse" ||
		s.Spec.MCP.Servers[0].URL != "https://"+fakeHost+":8443/sse" {
		t.Errorf("SSE server = %+v", s.Spec.MCP.Servers)
	}
}

// TestE2EMCPRemoteProbe probes a real public MCP server that needs no
// account - the runner's own probe, through the runner's own proxy shape
// and its TLS inspection - and keeps the server's own tool list. It needs
// no VM: the remote probe is a proxy and an http client, so it runs in the
// test process on the runner host.
func TestE2EMCPRemoteProbe(t *testing.T) {
	e := setupE2E(t)
	ca, err := egress.NewCA([]string{fakeHost}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	factory := func(ej runner.EgressJob) (sandbox.Proxy, error) {
		engine, err := policy.New(ej.Harness)
		if err != nil {
			return nil, err
		}
		return &egress.Proxy{
			Policy:       engine,
			AllowPrivate: ej.Harness.Spec.Permissions.Network.AllowPrivateNetworks,
			JobID:        ej.JobID,
			Log:          log,
			Meter:        ej.Meter,
			Local:        ej.Local,
			CA:           ca,
		}, nil
	}
	r, err := runner.New(runner.Config{
		Provider: e.provider,
		Target:   e.cfg.Target,
		Egress:   factory,
		Log:      log,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// A public MCP server that answers without an account: DeepWiki's, a
	// read-only search over public wikis.
	ans, err := r.ProbeMCPServer(ctx, spec.MCPServer{
		Name: "deepwiki", Type: "http", URL: "https://mcp.deepwiki.com/mcp",
	})
	if err != nil {
		t.Fatalf("the remote probe failed: %v", err)
	}
	if len(ans.Tools) == 0 {
		t.Fatal("the probe listed no tools")
	}
	names := make([]string, 0, len(ans.Tools))
	for _, tl := range ans.Tools {
		names = append(names, tl.Name)
	}
	t.Logf("the probe listed %d tools: %s", len(names), strings.Join(names, ", "))
}
