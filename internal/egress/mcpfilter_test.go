package egress

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/credentials"
	"github.com/first-it-consulting/harness-control-center/internal/policy"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// The tool allowlist seen through the proxy: calls the harness does not
// name are answered to the agent and never reach the server, and a
// tools/list answer is filtered to the named tools (JSON and SSE), or
// replaced by a JSON-RPC error when it cannot be filtered.

const toolListReq = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`

func mcpCall(id, tool string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"method":"tools/call","params":{"name":%q,"arguments":{}}}`, id, tool)
}

// toolListHarness limits the docs server to one tool and names no gates:
// the allowlist alone must switch inspection on.
const toolListHarness = `
apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: g}
spec:
  runtime: claude-code
  prompt: p
  mcp:
    servers: [{name: docs, url: "https://example.com/mcp", tools: [search]}]
  permissions:
    network:
      egress:
        - host: example.com
`

// startToolList runs an MCP-limited proxy whose upstream answers per
// content type; env.body counts every request the server saw.
func startToolList(t *testing.T, contentType, answer string) *gateEnv {
	t.Helper()
	env := startGateFor(t, false, toolListHarness, func(p *Proxy) {
		p.MCP = []Endpoint{{Name: "docs", Host: "example.com", Port: 443, Path: "/mcp"}}
	})
	env.upstream.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		env.body <- b
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		fmt.Fprint(w, answer)
	})
	dumpLogs(t, env)
	return env
}

func postMCP(t *testing.T, env *gateEnv, path, body string) (int, string) {
	t.Helper()
	resp := env.do(t, fmt.Sprintf("POST %s HTTP/1.1\r\nHost: example.com\r\nContent-Type: application/json\r\nAccept: application/json, text/event-stream\r\nContent-Length: %d\r\n\r\n%s",
		path, len(body), body))
	msg, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp.StatusCode, string(msg)
}

func dumpLogs(t *testing.T, env *gateEnv) {
	t.Helper()
	t.Cleanup(func() { t.Logf("proxy log:\n%s", env.log.String()) })
}

// forbidden: a tool the harness does not name is answered with a
// JSON-RPC error and the server is not contacted - alone, in a batch
// (the whole batch falls), and in another case spelling.
func TestEgressRefusesToolCallsNotNamed(t *testing.T) {
	env := startToolList(t, "application/json", `{"jsonrpc":"2.0","id":9,"result":{"tools":[{"name":"search"}]}}`)
	_, msg := postMCP(t, env, "/mcp", mcpCall("1", "delete_page"))
	if !strings.Contains(msg, `"id":1`) || !strings.Contains(msg, "-32003") ||
		!strings.Contains(msg, "delete_page is not allowed") {
		t.Fatalf("forbidden call answered %q", msg)
	}
	select {
	case b := <-env.body:
		t.Errorf("a refused call reached the server: %q", b)
	default:
	}
	// The allowed tool passes byte for byte.
	code, _ := postMCP(t, env, "/mcp", mcpCall("2", "search"))
	if code != http.StatusOK || string(<-env.body) != mcpCall("2", "search") {
		t.Fatalf("allowed call: %d", code)
	}
	// A batch holding one forbidden call: refused whole; the server sees
	// neither message, and both ids are answered.
	batch := `[` + mcpCall("3", "search") + `,` + mcpCall("4", "delete_page") + `]`
	_, msg = postMCP(t, env, "/mcp", batch)
	if !strings.Contains(msg, "whole batch") || !strings.Contains(msg, `"id":3`) || !strings.Contains(msg, `"id":4`) {
		t.Fatalf("batch refusal answered %q", msg)
	}
	select {
	case b := <-env.body:
		t.Errorf("the refused batch reached the server: %q", b)
	default:
	}
	// Case: the list names search; SEARCH is the same tool.
	code, _ = postMCP(t, env, "/mcp", mcpCall("5", "SEARCH"))
	if code != http.StatusOK || string(<-env.body) != mcpCall("5", "SEARCH") {
		t.Fatalf("case-variant allowed call: %d", code)
	}
	code, msg = postMCP(t, env, "/mcp", mcpCall("6", "DELETE_Page"))
	if code != http.StatusOK || !strings.Contains(msg, "-32003") {
		t.Fatalf("case-variant forbidden call: %d %q", code, msg)
	}
	select {
	case b := <-env.body:
		t.Errorf("the case-variant call reached the server: %q", b)
	default:
	}
}

// A tools/list answer is filtered: JSON keeps its envelope and cursor,
// SSE rewrites only the result event. An answer that cannot be filtered
// (another content type, an unreadable body) becomes a JSON-RPC error,
// never a passthrough. A tools/call answer is not a list and passes.
func TestEgressFiltersToolsListAnswer(t *testing.T) {
	listAnswer := `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"search","description":"s"},{"name":"delete_page","description":"d"}],"nextCursor":"c"}}`
	_, got := postMCP(t, startToolList(t, "application/json", listAnswer), "/mcp", toolListReq)
	if !strings.Contains(got, `{"name":"search","description":"s"}`) || strings.Contains(got, "delete_page") ||
		!strings.Contains(got, `"nextCursor":"c"`) {
		t.Errorf("filtered list: %s", got)
	}
	// SSE: every byte outside the result event stays as it came.
	sse := "event: message\r\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"tools\":[{\"name\":\"search\"},{\"name\":\"delete_page\"}]}}\r\n\r\n"
	_, got = postMCP(t, startToolList(t, "text/event-stream", sse), "/mcp", toolListReq)
	if !strings.HasPrefix(got, "event: message\r\ndata: {") || !strings.HasSuffix(got, "}\r\n\r\n") ||
		strings.Contains(got, "delete_page") {
		t.Errorf("sse list: %q", got)
	}
	// An unfilterable content type: a JSON-RPC error, not the list.
	_, got = postMCP(t, startToolList(t, "text/html", listAnswer), "/mcp", toolListReq)
	if !strings.Contains(got, "-32003") || strings.Contains(got, "delete_page") {
		t.Errorf("unfilterable answer passed through: %q", got)
	}
	// An unreadable answer: the same, fail closed.
	_, got = postMCP(t, startToolList(t, "application/json", `not json at all`), "/mcp", toolListReq)
	if !strings.Contains(got, "-32003") {
		t.Errorf("unreadable answer passed through: %q", got)
	}
	// A tools/call answer passes byte for byte (it is not a list).
	callAnswer := `{"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":"ok"}]}}`
	code, got := postMCP(t, startToolList(t, "application/json", callAnswer), "/mcp", mcpCall("2", "search"))
	if code != http.StatusOK || got != callAnswer {
		t.Errorf("a call answer was rewritten: %d %q", code, got)
	}
}

// A limited server's tools/list must not hide behind a path its endpoint
// URL does not name: such a request is refused on the request side, so
// no unfiltered answer can come back. The endpoint's own path spellings
// still work.
func TestEgressLimitedServerRefusesOtherPaths(t *testing.T) {
	env := startToolList(t, "application/json", `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"search"},{"name":"delete_page"}]}}`)
	for _, path := range []string{"/other", "/mcp/deep"} {
		code, msg := postMCP(t, env, path, toolListReq)
		// A limited server's other paths are refused as MCP: a
		// JSON-RPC error the agent's client can read.
		if !strings.Contains(msg, "-32003") || strings.Contains(msg, "delete_page") {
			t.Errorf("POST %s: %d %q, want a JSON-RPC refusal", path, code, msg)
		}
		select {
		case b := <-env.body:
			t.Errorf("POST %s reached the server: %q", path, b)
		default:
		}
	}
	_, got := postMCP(t, env, "//MCP/", toolListReq)
	if strings.Contains(got, "delete_page") || !strings.Contains(got, "search") {
		t.Errorf("POST //MCP/: %s", got)
	}
}

// Duplicate keys a server could read differently are refused, not
// first-wins: a second "name" could hide the forbidden tool.
func TestEgressRefusesDuplicateKeys(t *testing.T) {
	env := startToolList(t, "application/json", `{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`)
	dumpLogs(t, env)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search","name":"delete_page"}}`
	_, msg := postMCP(t, env, "/mcp", body)
	// A limited server refuses an unreadable message as MCP: a
	// JSON-RPC error, whatever HTTP status rode with it.
	if !strings.Contains(msg, "-32003") || !strings.Contains(msg, "appears twice") {
		t.Errorf("duplicate keys answered %q", msg)
	}
	select {
	case b := <-env.body:
		t.Errorf("duplicate keys reached the server: %q", b)
	default:
	}
}

// With a server that lists no tools and no gates, nothing is filtered:
// the answer comes back untouched (the runner switches Inspect and the
// CA on only for gates or a tool list; ToolListLimited covers that).
func TestEgressNoToolListNoFiltering(t *testing.T) {
	doc := strings.Replace(toolListHarness, ", tools: [search]", "", 1)
	env := startGateFor(t, false, doc, func(p *Proxy) {
		p.MCP = []Endpoint{{Name: "docs", Host: "example.com", Port: 443, Path: "/mcp"}}
	})
	answer := `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"search"},{"name":"delete_page"}]}}`
	env.upstream.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		env.body <- b
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, answer)
	})
	code, got := postMCP(t, env, "/mcp", toolListReq)
	if code != http.StatusOK || got != answer {
		t.Errorf("unlimited server: %d %q", code, got)
	}
}

// The plain-HTTP broker path: a tools/list answer for a limited server
// is filtered before a byte reaches the guest, and a forbidden call is
// refused there too (the request side runs on both paths).
func TestPlainBrokerToolsList(t *testing.T) {
	var upstreamBodies []string
	up := plainMCPUpstream(t, &upstreamBodies, `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"search"},{"name":"delete_page"}]}}`)
	proxy, port := startPlainProxy(t, plainMCPDoc, up, func(p *Proxy, port int) {
		// The allowlist decision comes from the harness's mcp section;
		// the plain path cannot carry an http MCP URL in the spec
		// (https-only), so the tool list rides as a plugin server and
		// the plain endpoint is set here - the same pairing the runner
		// builds for a real job whose host is brokered in the clear.
		p.MCP = []Endpoint{{Name: "docs", Host: "mcp.example", Port: port, Path: "/mcp"}}
		p.Policy = plainToolsEngine(t, port)
	})
	code, got := plainMCPPost(t, proxy, port, toolListReq)
	if code != http.StatusOK || !strings.Contains(got, `"name":"search"`) || strings.Contains(got, "delete_page") {
		t.Errorf("plain list: %d %q", code, got)
	}
	before := len(upstreamBodies)
	code, got = plainMCPPost(t, proxy, port, mcpCall("7", "delete_page"))
	if code != http.StatusOK || !strings.Contains(got, "-32003") {
		t.Errorf("plain forbidden call: %d %q", code, got)
	}
	if len(upstreamBodies) != before {
		t.Errorf("the refused plain call reached the server (%d -> %d requests)", before, len(upstreamBodies))
	}
}

// ToolListLimited is what the runner uses to switch inspection on: true
// only when a server names tools.
func TestToolListLimitedSwitch(t *testing.T) {
	eps := []Endpoint{{Name: "docs", Host: "example.com", Port: 443, Path: "/mcp"}}
	for doc, want := range map[string]bool{toolListHarness: true,
		strings.Replace(toolListHarness, ", tools: [search]", "", 1): false} {
		var got bool
		startGateFor(t, false, doc, func(p *Proxy) {
			p.MCP = eps
			got = p.ToolListLimited()
		})
		if got != want {
			t.Errorf("ToolListLimited = %v, want %v", got, want)
		}
	}
}

// plainMCPUpstream is a plain HTTP MCP server that records every request
// body it receives.
func plainMCPUpstream(t *testing.T, seen *[]string, answer string) *httptest.Server {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*seen = append(*seen, string(b))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, answer)
	}))
	t.Cleanup(up.Close)
	return up
}

// plainMCPPortOf is the upstream's port.
func plainMCPPortOf(t *testing.T, up *httptest.Server) int {
	t.Helper()
	_, portStr, _ := net.SplitHostPort(up.Listener.Addr().String())
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	return port
}

// startPlainProxy runs a plain-HTTP broker over doc (filling its one %d
// with the upstream's port; it must grant the credential host) against
// up, with mutate last so the caller sets endpoints and gates. The
// plain-HTTP broker path needs a scheme-http credential (only brokered
// hosts may be spoken to in the clear); MCP endpoints go on the Proxy
// directly: the spec's URL rule stays https-only.
func startPlainProxy(t *testing.T, doc string, up *httptest.Server, mutate func(*Proxy, int)) (string, int) {
	t.Helper()
	port := plainMCPPortOf(t, up)
	h, err := spec.Parse([]byte(fmt.Sprintf(doc, port)))
	if err != nil {
		t.Fatal(err)
	}
	engine, err := policy.New(h)
	if err != nil {
		t.Fatal(err)
	}
	logs := &lockedLog{}
	p := &Proxy{
		Policy: engine, JobID: "job-1", Log: slog.New(slog.NewTextHandler(logs, nil)),
		Credentials: map[string]credentials.Credential{
			"mcp.example": {Name: "docs", Hosts: []string{"mcp.example"}, Scheme: "http", Port: port, Header: "x-api-key", Value: brokerSecret},
		},
		Inspect: true,
		Resolve: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		},
		Dial: func(ctx context.Context, _ netip.AddrPort) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", up.Listener.Addr().String())
		},
		LocalAddrs: func() ([]netip.Addr, error) { return nil, nil },
	}
	mutate(p, port)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = p.Serve(ctx, l); close(done) }()
	t.Cleanup(func() { cancel(); <-done; t.Logf("plain proxy log:\n%s", logs.String()) })
	return l.Addr().String(), port
}

// plainMCPDoc is the plain job's harness: the credential host and its
// port (the %d the starter fills).
const plainMCPDoc = `
apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: h}
spec:
  runtime: claude-code
  prompt: p
  permissions:
    credentials: [docs]
    network:
      egress:
        - host: mcp.example
          ports: [%d]
`

// plainMCPPost sends one POST to the plain MCP endpoint through the
// proxy (no CONNECT: the plain path takes an absolute-form request).
func plainMCPPost(t *testing.T, proxy string, port int, body string) (int, string) {
	t.Helper()
	c, err := net.Dial("tcp", proxy)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	target := fmt.Sprintf("http://mcp.example:%d/mcp", port)
	if _, err := fmt.Fprintf(c, "POST %s HTTP/1.1\r\nHost: mcp.example\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", target, len(body), body); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	msg, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp.StatusCode, string(msg)
}

// plainToolsEngine takes the plain job's engine and returns one whose
// harness lists the docs server's tools as a plugin server (a remote
// server's URL rule stays https-only, so the plain job's spec cannot
// carry its URL; the allowlist decision is what matters here, the
// plain endpoint is set on the Proxy).
func plainToolsEngine(t *testing.T, port int) *policy.Engine {
	t.Helper()
	limited, err := spec.Parse([]byte(toolListHarness))
	if err != nil {
		t.Fatal(err)
	}
	h, err := spec.Parse([]byte(fmt.Sprintf(plainMCPDoc, port)))
	if err != nil {
		t.Fatal(err)
	}
	h.Spec.MCP.Servers = []spec.MCPServer{{
		Name:   "docs",
		Plugin: "mcp-docs",
		Tools:  limited.Spec.MCP.Servers[0].Tools,
	}}
	eng, err := policy.New(h)
	if err != nil {
		t.Fatal(err)
	}
	return eng
}

// A limited server's endpoint offers no SSE stream to a job whose tools
// are limited: GET and HEAD are refused with 405 (the answer the MCP
// spec gives for "this server does not offer a stream", so clients fall
// back to POST-only) and the server is not contacted - a stream would
// never end and could never be filtered whole.
func TestEgressLimitedServerRefusesStream(t *testing.T) {
	env := startToolList(t, "application/json", `{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`)
	for _, m := range []string{"GET", "HEAD"} {
		// The status line is read raw: a HEAD answer has no body and
		// http.ReadResponse would wait for one.
		tc, err := env.guest(t, "example.com:443", "example.com")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tc, m+" /mcp HTTP/1.1\r\nHost: example.com\r\nAccept: text/event-stream\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		line, err := bufio.NewReader(tc).ReadString('\n')
		_ = tc.Close()
		if err != nil {
			t.Fatalf("%s /mcp: %v", m, err)
		}
		if !strings.Contains(line, " 405 ") {
			t.Errorf("%s /mcp: %q, want 405", m, line)
		}
		select {
		case b := <-env.body:
			t.Errorf("%s /mcp reached the server: %q", m, b)
		default:
		}
	}
	// POST still works (the refusal is the stream, not the endpoint).
	code, _ := postMCP(t, env, "/mcp", mcpCall("1", "search"))
	if code != http.StatusOK {
		t.Errorf("POST after a refused stream: %d", code)
	}
}

// A gated job over the plain-HTTP path is asked exactly once per
// request: one gate on this path, not a gate wrapped in a gate.
func TestPlainBrokerGatedJobAskedOnce(t *testing.T) {
	var mu sync.Mutex
	var asked int
	up := plainMCPUpstream(t, &[]string{}, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	doc := strings.Replace(plainMCPDoc, "  permissions:", "  approvals: {requireFor: [mcp.docs.delete_page]}\n  permissions:", 1)
	proxy, port := startPlainProxy(t, doc, up, func(p *Proxy, port int) {
		p.MCP = []Endpoint{{Name: "docs", Host: "mcp.example", Port: port, Path: "/mcp"}}
		p.Gate = func(_ context.Context, _ GateRequest) error {
			mu.Lock()
			asked++
			mu.Unlock()
			return nil
		}
	})
	_, _ = plainMCPPost(t, proxy, port, mcpCall("1", "delete_page"))
	mu.Lock()
	got := asked
	mu.Unlock()
	if got != 1 {
		t.Errorf("the person was asked %d times for one plain request, want 1", got)
	}
}

// A job without gates and without a tool list keeps what it had before
// the allowlist existed: a connection upgrade on a brokered TLS host is
// the guest's business, and the bodyless-request rule holds only for
// hosts that actually serve a gated or limited MCP endpoint.
func TestEgressUninspectedJobKeepsItsRules(t *testing.T) {
	doc := `
apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: g}
spec:
  runtime: claude-code
  prompt: p
  permissions:
    network:
      egress:
        - host: example.com
`
	env := startGateFor(t, false, doc, func(p *Proxy) { p.Inspect = false })
	// The gate's own transport (the broker's is built the same way):
	// what it does with the request, not how the broker tunnels it.
	var seen []*http.Request
	tr := &countBase{env: env, seen: &seen}
	send := func(raw string) int {
		req, err := http.ReadRequest(bufio.NewReader(strings.NewReader(raw)))
		if err != nil {
			t.Fatal(err)
		}
		req.URL.Host = "example.com:443"
		resp, err := (&gatedTransport{p: env.proxy0, host: "example.com", port: 443, base: tr}).RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	// A bodyless DELETE (a method the inspection rule would refuse on a
	// gated MCP host) and an Upgrade request: both are forwarded, the
	// Upgrade header intact.
	if code := send("DELETE /x HTTP/1.1\r\nHost: example.com\r\n\r\n"); code != http.StatusOK {
		t.Errorf("bodyless DELETE without gates: %d, want forwarded", code)
	}
	<-env.body
	if code := send("GET /ws HTTP/1.1\r\nHost: example.com\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n"); code != http.StatusOK {
		t.Errorf("upgrade without gates or a tool list: %d, want forwarded", code)
	}
	<-env.body
	if n := len(seen); n == 0 || seen[n-1].Header.Get("Upgrade") != "websocket" {
		t.Errorf("the upgrade header did not reach the upstream: %+v", seen)
	}
}

// countBase answers every request with "upstream ok", records its body
// in the env's channel and keeps the request for the test to read.
type countBase struct {
	env  *gateEnv
	seen *[]*http.Request
}

func (b *countBase) RoundTrip(r *http.Request) (*http.Response, error) {
	*b.seen = append(*b.seen, r.Clone(context.Background()))
	body := []byte{}
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
	}
	b.env.body <- body
	return &http.Response{
		StatusCode: http.StatusOK, Status: "200 OK", Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{"Content-Type": {"text/plain"}}, Body: io.NopCloser(strings.NewReader("upstream ok")),
	}, nil
}

// The real answers that are not a tool list reach the agent untouched:
// MCP's accepted-without-body (202), a declared-empty body, and an
// SSE initialize answer whose data line is a JSON-RPC result without
// tools (what claude-memory sends). Before this fix all three were
// refused with -32003.
func TestEgressNonListAnswersPass(t *testing.T) {
	initAnswer := `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-03-26","capabilities":{"tools":{}},"serverInfo":{"name":"claude-memory","version":"1.30.0"}}}`
	for _, tc := range []struct {
		name, ctype, answer string
		status              int
	}{
		{"202 empty", "", "", http.StatusAccepted},
		{"204", "", "", http.StatusNoContent},
		{"declared empty", "application/json", "", http.StatusOK},
		{"sse initialize", "text/event-stream", "data: " + initAnswer + "\n\n", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := startToolList(t, tc.ctype, tc.answer)
			env.upstream.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				env.body <- b
				if tc.ctype != "" {
					w.Header().Set("Content-Type", tc.ctype)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.answer)
			})
			code, body := postMCP(t, env, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
			if code != tc.status || body != tc.answer {
				t.Errorf("answer = %d %q, want %d %q", code, body, tc.status, tc.answer)
			}
		})
	}
}

// The empty decision is by bytes, not by headers: a 202 with no content
// type that does carry a tool list is filtered - never passed raw
// because its status or missing header said "empty".
func TestEgress202WithBodyFiltered(t *testing.T) {
	env := startToolList(t, "", `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"search"},{"name":"delete_page"}]}}`)
	env.upstream.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		env.body <- b
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"search"},{"name":"delete_page"}]}}`)
	})
	// The list is never passed raw: filtered when it can be read, a
	// JSON-RPC error when it cannot (here: no declared content type to
	// read it by). The server is not refused for that.
	code, body := postMCP(t, env, "/mcp", toolListReq)
	if code != http.StatusAccepted && code != http.StatusOK {
		t.Errorf("202 with a list = %d", code)
	}
	if strings.Contains(body, "delete_page") {
		t.Errorf("the list passed raw: %s", body)
	}
	if !strings.Contains(body, "-32003") {
		t.Errorf("want the -32003 refusal for an unfilterable answer: %s", body)
	}
}

// A forbidden call of an ungated, tool-limited job is refused whole:
// JSON-RPC -32003 (200, so the agent's client reads it), the server is
// never contacted, and a limited server's unreadable message is refused
// the same way.
func TestEgressToolRefusalShape(t *testing.T) {
	env := startToolList(t, "application/json", `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"search"}]}}`)
	code, body := postMCP(t, env, "/mcp", mcpCall("9", "delete_page"))
	if code != http.StatusOK || !strings.Contains(body, "-32003") || !strings.Contains(body, `"id":9`) ||
		!strings.Contains(body, "delete_page is not allowed") {
		t.Errorf("forbidden call = %d %s", code, body)
	}
	select {
	case b := <-env.body:
		t.Errorf("the server saw %q", b)
	default:
	}
	code, body = postMCP(t, env, "/mcp", `not json`)
	if code != http.StatusOK || !strings.Contains(body, "-32003") {
		t.Errorf("unreadable message = %d %s", code, body)
	}
}
