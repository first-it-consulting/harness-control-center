package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/mcp"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// A streamable HTTP server that speaks the probe's handshake: it hands
// out a session id on initialize and records what came back on it.
func probeTestServer(t *testing.T, contentType string) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var sessions []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			t.Errorf("reading the probe's request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		msg, err := mcp.Parse(body)
		if err != nil {
			t.Errorf("the probe sent something unreadable")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		sessions = append(sessions, r.Header.Get("Mcp-Session-Id"))
		mu.Unlock()
		w.Header().Set("Content-Type", contentType)
		switch msg.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "sess-1")
			fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"protocolVersion\":\"2025-06-18\",\"serverInfo\":{\"name\":\"gh\",\"version\":\"2.0\"}}}\n\n", msg.ID)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"tools\":[{\"name\":\"search\",\"description\":\"finds things\"}]}}\n\n", msg.ID)
		default:
			t.Errorf("unexpected method %s", msg.Method)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &sessions
}

func TestRemoteHandshake(t *testing.T) {
	srv, sessions := probeTestServer(t, "text/event-stream")
	ans, err := remoteHandshake(context.Background(), srv.Client(), srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(ans.Tools) != 1 || ans.Tools[0].Name != "search" || ans.Tools[0].Description != "finds things" {
		t.Errorf("tools = %+v", ans.Tools)
	}
	if ans.ServerInfo.Name != "gh" || ans.ServerInfo.Version != "2.0" {
		t.Errorf("serverInfo = %+v", ans.ServerInfo)
	}
	// The session id initialize handed out goes back on every later
	// request; the first one carries none.
	if strings.Join(*sessions, ",") != ",sess-1,sess-1" {
		t.Errorf("sessions = %v", *sessions)
	}
}

func TestRemoteHandshakeJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		msg, err := mcp.Parse(body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch msg.Method {
		case "initialize":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"serverInfo":{"name":"json-server"}}}`, msg.ID)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[]}}`, msg.ID)
		}
	}))
	defer srv.Close()
	ans, err := remoteHandshake(context.Background(), srv.Client(), srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	if ans.ServerInfo.Name != "json-server" || len(ans.Tools) != 0 {
		t.Errorf("answer = %+v", ans)
	}
}

func TestRemoteHandshakeRefusals(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"a failing status": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		},
		"an answer to another request": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":99,"result":{"serverInfo":{"name":"x"}}}`)
		},
		"a body that is not JSON": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, "not json")
		},
		"a stream with no answer": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\"}\n\n")
		},
		"a JSON-RPC refusal": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"error":{"code":-1,"message":"no"}}`)
		},
	} {
		srv := httptest.NewServer(handler)
		if _, err := remoteHandshake(context.Background(), srv.Client(), srv.URL, ""); err == nil {
			t.Errorf("%s: the probe accepted the answer", name)
		}
		srv.Close()
	}
}

func TestToolListBound(t *testing.T) {
	list := func(n int) []byte {
		var b strings.Builder
		b.WriteString(`{"jsonrpc":"2.0","id":2,"result":{"tools":[`)
		for i := range n {
			if i > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `{"name":"t%d"}`, i)
		}
		b.WriteString(`]}}`)
		return []byte(b.String())
	}
	if _, err := toolList(list(MaxProbeTools)); err != nil {
		t.Errorf("the cap refused %d tools: %v", MaxProbeTools, err)
	}
	if _, err := toolList(list(MaxProbeTools + 1)); err == nil {
		t.Error("the cap was not enforced")
	}
	// A long refusal is cut, not kept in full.
	long := `{"jsonrpc":"2.0","id":2,"error":{"code":-1,"message":"` + strings.Repeat("x", 5000) + `"}}`
	_, err := toolList([]byte(long))
	if err == nil || len(err.Error()) > mcp.MaxDetails+100 {
		t.Errorf("a long refusal was kept in full: %v", err)
	}
}

// blockingConn never answers: the probe's context is the only thing that
// ends it.
type blockingConn struct{}

func (blockingConn) Call(ctx context.Context, _ string, _ []byte) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (blockingConn) Send(_ []byte) error { return nil }

func TestHandshakeSilentServer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := handshake(ctx, blockingConn{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("handshake = %v, want the deadline", err)
	}
}

func TestProbeDispatch(t *testing.T) {
	r := &Runner{cfg: Config{}}
	if _, err := r.ProbeMCPServer(context.Background(), spec.MCPServer{Name: "e", Type: "sse", URL: "https://e.example.com/sse"}); err == nil || !strings.Contains(err.Error(), "cannot be probed") {
		t.Errorf("sse = %v", err)
	}
	if _, err := r.ProbeMCPServer(context.Background(), spec.MCPServer{Name: "n", Command: "notes-server"}); err == nil || !strings.Contains(err.Error(), "cannot run MCP servers") {
		t.Errorf("stdio without a plugin manager = %v", err)
	}
	if _, err := r.ProbeMCPServer(context.Background(), spec.MCPServer{Name: "g", URL: "https://api.github.com/mcp"}); err == nil || !strings.Contains(err.Error(), "cannot test remote") {
		t.Errorf("http without egress = %v", err)
	}
}

func TestProbeJobID(t *testing.T) {
	if got := probeJobID(spec.MCPServer{Name: "notes"}); got != "mcp-probe-notes" {
		t.Errorf("probeJobID = %q", got)
	}
	if got := probeJobID(spec.MCPServer{Name: strings.Repeat("x", 60)}); got != "mcp-probe" {
		t.Errorf("a long name = %q", got)
	}
}

func TestProbeHarnessYAML(t *testing.T) {
	h, err := spec.Parse([]byte(probeHarnessYAML("api.github.com", 8443, "")))
	if err != nil {
		t.Fatal(err)
	}
	net := h.Spec.Permissions.Network
	if !net.AllowPrivateNetworks {
		t.Error("the probe harness refuses private hosts")
	}
	if len(net.Egress) != 1 || net.Egress[0].Host != "api.github.com" || len(net.Egress[0].Ports) != 1 || net.Egress[0].Ports[0] != 8443 {
		t.Errorf("egress = %+v, want exactly the server's host and port", net.Egress)
	}
	if len(h.Spec.Permissions.Credentials) != 0 {
		t.Errorf("a server without a credential granted %v", h.Spec.Permissions.Credentials)
	}
	// A server with a credential: the probe harness grants it, as a run
	// does, so the broker adds its header to the probe's requests.
	h, err = spec.Parse([]byte(probeHarnessYAML("api.github.com", 443, "github")))
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Spec.Permissions.Credentials) != 1 || h.Spec.Permissions.Credentials[0] != "github" {
		t.Errorf("credentials = %v, want [github]", h.Spec.Permissions.Credentials)
	}
}

// A server that refuses the probe's credential: the error names it, so
// the person knows what to check; without one there is nothing to name.
func TestRemoteHandshakeRefusedAuth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	_, err := remoteHandshake(context.Background(), srv.Client(), srv.URL, "github")
	if err == nil || !strings.Contains(err.Error(), `credential "github"`) || !strings.Contains(err.Error(), "401") {
		t.Errorf("refusal = %v, want the status and the credential", err)
	}
	_, err = remoteHandshake(context.Background(), srv.Client(), srv.URL, "")
	if err == nil || !strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "credential") {
		t.Errorf("refusal without a credential = %v", err)
	}
}
