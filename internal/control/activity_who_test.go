package control

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// hasWho reports whether any event names the given actor.
func hasWho(s *Server, who string) bool {
	for _, e := range s.activity.Snapshot(0, true, 0) {
		if fieldOf(e, "who") == who {
			return true
		}
	}
	return false
}

// The log must name who acted, and never claim "owner" for a request nobody
// signed in to.
func TestActivityWhoOwner(t *testing.T) {
	ts := newTestServer(t)
	if code := ts.do(http.MethodGet, "/api/version", nil, nil); code != http.StatusOK {
		t.Fatalf("version: %d", code)
	}
	if !hasWho(ts.s, "owner") {
		t.Error("no owner event")
	}
}

func TestActivityWhoNotSignedIn(t *testing.T) {
	ts := newTestServer(t)
	anon := &testServer{t: t, s: ts.s} // no session
	if code := anon.raw(http.MethodGet, "/api/version", "", nil).Code; code != http.StatusUnauthorized {
		t.Fatalf("anon version: %d, want 401", code)
	}
	if !hasWho(ts.s, "not signed in") {
		t.Error("a request nobody signed in to was not logged as \"not signed in\"")
	}
	if hasWho(ts.s, "owner") {
		t.Error("a refused request must not claim owner")
	}
}

func TestActivityWhoDevice(t *testing.T) {
	ts := newTestServer(t)
	cli, base, token := remoteOn(t, ts, "Pixel")
	code, _, _ := remoteGet(t, cli, base+"/api/version", token)
	if code != http.StatusOK {
		t.Fatalf("device version: %d", code)
	}
	if !hasWho(ts.s, "device:Pixel") {
		t.Error("no device:Pixel event")
	}
}

func TestActivityWhoMCP(t *testing.T) {
	ts := newTestServer(t)
	// An allowlisted tool runs; the event says who=mcp.
	if _, err := ts.s.callTool(context.Background(), "list_runners", nil); err != nil {
		t.Fatalf("callTool: %v", err)
	}
	if !hasWho(ts.s, "mcp") {
		t.Error("no mcp event")
	}
	// A tool not on the allowlist is refused, also recorded.
	if _, err := ts.s.callTool(context.Background(), "drop_everything", nil); err == nil {
		t.Fatal("unknown tool should be refused")
	}
	var refused bool
	for _, e := range ts.s.activity.Snapshot(0, true, 0) {
		if e.Kind == "mcp" && strings.Contains(e.Sentence, "refused") {
			refused = true
		}
	}
	if !refused {
		t.Error("the refused MCP tool was not recorded")
	}
}
