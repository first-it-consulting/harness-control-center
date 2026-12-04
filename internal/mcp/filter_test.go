package mcp

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// allowOnly allows just the named tool (case-insensitively, as policy
// compares).
func allowOnly(names ...string) func(string) bool {
	return func(t string) bool {
		for _, n := range names {
			if strings.EqualFold(n, t) {
				return true
			}
		}
		return false
	}
}

func TestFilterToolsListJSON(t *testing.T) {
	resp := `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"search_threads","description":"s"},` +
		`{"name":"delete_thread","description":"d"}],"nextCursor":"c1"}}`
	out, err := FilterToolsList([]byte(resp), "application/json", allowOnly("search_threads"))
	if err != nil {
		t.Fatal(err)
	}
	if !containsJSON(string(out), `"id":1`, `"nextCursor":"c1"`, `{"name":"search_threads","description":"s"}`) ||
		strings.Contains(string(out), "delete_thread") {
		t.Errorf("filtered = %s", out)
	}
	// A tool the list allows only in another case is kept.
	if out, err = FilterToolsList([]byte(resp), "application/json; charset=utf-8", allowOnly("SEARCH_THREADS")); err != nil ||
		!strings.Contains(string(out), "search_threads") || strings.Contains(string(out), "delete_thread") {
		t.Errorf("case-folded allow = %s, %v", out, err)
	}
	// Nothing hidden: the bytes pass unchanged.
	all, err := FilterToolsList([]byte(resp), "application/json", allowOnly("search_threads", "delete_thread"))
	if err != nil || string(all) != resp {
		t.Errorf("nothing hidden = %s, %v", all, err)
	}
	// An error response, a notification and a result without tools pass.
	for _, pass := range []string{
		`{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"x"}}`,
		`{"jsonrpc":"2.0","method":"notifications/foo"}`,
		`{"jsonrpc":"2.0","id":1,"result":{"serverInfo":{"name":"s"}}}`,
	} {
		out, err := FilterToolsList([]byte(pass), "application/json", allowOnly("x"))
		if err != nil || string(out) != pass {
			t.Errorf("pass-through = %s, %v", out, err)
		}
	}
	// A batch: only its result message is filtered.
	batch := `[{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"a"},{"name":"b"}]}},{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"a"}]}}]`
	out, err = FilterToolsList([]byte(batch), "application/json", allowOnly("a"))
	if err != nil || !strings.HasPrefix(string(out), "[{") || !strings.HasSuffix(string(out), "}]") ||
		strings.Count(string(out), `"name":"a"`) != 2 || strings.Contains(string(out), `"name":"b"`) {
		t.Errorf("batch = %s, %v", out, err)
	}
	// Fail closed: an unreadable body, a tool without a name, too many
	// tools, an unknown content type - never a passthrough.
	for _, bad := range []string{
		`not json`,
		`{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"a","NAME":"b"}]}}`,
		`{"jsonrpc":"2.0","id":1,"result":{"tools":[5]}}`,
	} {
		if _, err := FilterToolsList([]byte(bad), "application/json", allowOnly("a")); err == nil {
			t.Errorf("FilterToolsList(%.40q) accepted", bad)
		}
	}
	many := `[` + strings.TrimSuffix(strings.Repeat(`{"name":"t"},`, MaxTools+1), ",") + `]`
	if _, err := FilterToolsList([]byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":`+many+`}}`),
		"application/json", allowOnly("t")); err == nil {
		t.Error("more than MaxTools tools accepted")
	}
	if _, err := FilterToolsList([]byte(resp), "text/html", allowOnly("a")); err == nil {
		t.Error("an unfilterable content type accepted")
	}
}

func TestFilterToolsListSSE(t *testing.T) {
	body := "event: message\r\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"tools\":[" +
		"{\"name\":\"search_threads\"},{\"name\":\"delete_thread\"}]}}\r\n\r\n"
	out, err := FilterToolsList([]byte(body), "text/event-stream", allowOnly("search_threads"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(out), "event: message\r\ndata: {") ||
		!strings.HasSuffix(string(out), "}\r\n\r\n") ||
		!strings.Contains(string(out), `"name":"search_threads"`) ||
		strings.Contains(string(out), "delete_thread") {
		t.Errorf("sse = %q", out)
	}
	// Several events, one of them the result: the others keep every byte.
	body = "event: x\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\n" +
		": keep-alive\n\n" +
		"data: {\"jsonrpc\":\"2.0\",\"id\":7,\"result\":{\"tools\":[{\"name\":\"a\"},{\"name\":\"b\"}]}}\n\n"
	out, err = FilterToolsList([]byte(body), "text/event-stream; charset=utf-8", allowOnly("a"))
	if err != nil {
		t.Fatal(err)
	}
	// The other events keep every byte; only the result event is rewritten.
	if !strings.HasPrefix(string(out), "event: x\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\n: keep-alive\n\ndata: {") ||
		!strings.HasSuffix(string(out), "}\n\n") ||
		strings.Contains(string(out), `"name":"b"`) {
		t.Errorf("sse events = %q", out)
	}
	// An unparseable result event is an error, never a passthrough. A
	// data line that starts as JSON but is not one (below) still goes to
	// the strict read; a line that is plainly not JSON-RPC (no { or [)
	// cannot carry a tool list and passes (see
	// TestFilterSSEPassesNonJSONEvents).
	if _, err := FilterToolsList([]byte("data: {\"jsonrpc\":oops}\n\n"), "text/event-stream", allowOnly("a")); err == nil {
		t.Error("an unreadable SSE event accepted")
	}
}

// containsJSON reports that s holds every fragment.
func containsJSON(s string, frags ...string) bool {
	for _, f := range frags {
		if !strings.Contains(s, f) {
			return false
		}
	}
	return true
}

func TestRefusal(t *testing.T) {
	call := func(id, tool string) string {
		return `{"jsonrpc":"2.0","id":` + id + `,"method":"tools/call","params":{"name":"` + tool + `"}}`
	}
	bad := func(tool string) bool { return tool == "delete_thread" }
	// Nothing bad: proceed.
	if r, refused, err := Refusal([]byte(call("1", "search_threads")), bad); err != nil || refused || len(r) != 0 {
		t.Errorf("allowed call: %v %v %q", r, refused, err)
	}
	// One forbidden call: refused with a JSON-RPC error for its id.
	r, refused, err := Refusal([]byte(call("2", "delete_thread")), bad)
	if err != nil || !refused || len(r) != 1 || !strings.Contains(string(r[0]), `"id":2`) ||
		!strings.Contains(string(r[0]), "-32003") || !strings.Contains(string(r[0]), "delete_thread is not allowed") {
		t.Errorf("forbidden call: %q, %v, %v", r, refused, err)
	}
	// A batch with one forbidden call: refused whole, every request of
	// the batch answered (the allowed call included - the server gets
	// none of it), the notification not answered.
	batch := `[` + call("1", "search_threads") + `,` + call("2", "delete_thread") +
		`,{"jsonrpc":"2.0","method":"notifications/initialized"}]`
	r, refused, err = Refusal([]byte(batch), bad)
	if err != nil || !refused || len(r) != 2 {
		t.Fatalf("batch: %d answers, %v, %v", len(r), refused, err)
	}
	for _, want := range []string{`"id":1`, `"id":2`, "whole batch"} {
		if !strings.Contains(string(r[0])+string(r[1]), want) {
			t.Errorf("batch answers %q lack %q", r, want)
		}
	}
	// The batch answers say the batch fell, without blaming a tool the
	// agent may call.
	if strings.Contains(string(r[0])+string(r[1]), "delete_thread") {
		t.Errorf("the batch answers name a tool: %q", r)
	}
	// A body that cannot be read strictly is an error (the caller
	// refuses, fail closed).
	if _, _, err := Refusal([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"a","name":"delete_thread"}}`), bad); err == nil {
		t.Error("duplicate keys accepted")
	}
	// A tool name in another case is checked case-insensitively by the
	// caller's bad(); Refusal passes what the message says.
	r, refused, err = Refusal([]byte(call("3", "Delete_Thread")), func(t string) bool { return strings.EqualFold(t, "delete_thread") })
	if err != nil || !refused || len(r) != 1 || !strings.Contains(string(r[0]), `"id":3`) {
		t.Errorf("case-variant call: %q, %v, %v", r, refused, err)
	}
}

func TestHasMethod(t *testing.T) {
	if ok, err := HasMethod([]byte(`[{"jsonrpc":"2.0","id":1,"method":"tools/list"}]`), "tools/list"); err != nil || !ok {
		t.Errorf("batch tools/list: %v %v", ok, err)
	}
	if ok, err := HasMethod([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call"}`), "tools/list"); err != nil || ok {
		t.Errorf("tools/call answered tools/list: %v %v", ok, err)
	}
	if _, err := HasMethod([]byte(`{"`), "tools/list"); err == nil {
		t.Error("unreadable body accepted")
	}
}

func FuzzFilterToolsList(f *testing.F) {
	f.Add([]byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"a"},{"name":"b"}]}}`), "application/json")
	f.Add([]byte("data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"tools\":[{\"name\":\"a\"}]}}\n\n"), "text/event-stream")
	f.Add([]byte("event: message\r\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"n\"}\r\n\r\n"), "text/event-stream")
	f.Add([]byte(`[{"jsonrpc":"2.0","id":1,"result":{"tools":[5]}}]`), "application/json")
	f.Add([]byte(`garbage`), "text/plain")
	f.Fuzz(func(t *testing.T, body []byte, contentType string) {
		allow := func(tool string) bool { return tool != "b" }
		out, err := FilterToolsList(body, contentType, allow)
		if err != nil {
			return // refused: the caller answers an error, nothing passes
		}
		// Whatever passed, no tool named b (the allow function's "hide
		// this") survives as a tool name. Only a JSON-RPC response's
		// result.tools is filtered; anything else (an error response, a
		// notification, unfiltered pass-through forms) is not a tool
		// list, and the proxy only calls this for a limited server's
		// answer - where a non-list is exactly what passes.
		for _, msg := range outMessages(t, out) {
			if tools, ok := resultTools(msg); ok {
				for _, name := range tools {
					if name == "b" {
						t.Fatalf("a filtered answer still names tool b: %s", out)
					}
				}
			}
		}
	})
}

// outMessages splits a filtered answer (object or batch) into its
// messages, for the fuzz property.
func outMessages(t *testing.T, out []byte) [][]byte {
	t.Helper()
	trimmed := bytes.TrimSpace(out)
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] == '[' {
		var msgs []json.RawMessage
		if err := json.Unmarshal(trimmed, &msgs); err != nil {
			t.Fatalf("the filter emitted a batch that does not parse: %s: %v", out, err)
		}
		b := make([][]byte, len(msgs))
		for i, m := range msgs {
			b[i] = m
		}
		return b
	}
	if trimmed[0] == '{' {
		return [][]byte{trimmed}
	}
	// SSE: each event's data line that parses as JSON.
	var msgs [][]byte
	for _, ln := range bytes.Split(trimmed, []byte("\n")) {
		v := bytes.TrimPrefix(bytes.TrimSpace(ln), []byte("data:"))
		v = bytes.TrimSpace(v)
		if len(v) > 0 && v[0] == '{' {
			msgs = append(msgs, v)
		}
	}
	return msgs
}

// resultTools reads a message's result.tools names, when it is a
// response that lists tools.
func resultTools(msg []byte) ([]string, bool) {
	var probe map[string]json.RawMessage
	if json.Unmarshal(msg, &probe) != nil {
		return nil, false
	}
	res, ok := probe["result"]
	if !ok {
		return nil, false
	}
	var r struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if json.Unmarshal(res, &r) != nil {
		return nil, false
	}
	if r.Tools == nil {
		return nil, false
	}
	names := make([]string, len(r.Tools))
	for i, tl := range r.Tools {
		names[i] = tl.Name
	}
	return names, true
}

// Real answers that are not a tool list pass untouched - the shapes
// claude-memory (and MCP clients) actually send.

func TestFilterToolsListPassesNonLists(t *testing.T) {
	allow := func(name string) bool { return name == "search_memory" }
	// (An empty body never reaches the filter: the egress side passes a
	// declared-empty answer before reading it.)
	for _, body := range []string{
		`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-03-26","capabilities":{"tools":{}},"serverInfo":{"name":"claude-memory","version":"1.30.0"}}}`,
		`{"jsonrpc":"2.0","id":2,"result":null}`,
		`{"jsonrpc":"2.0","method":"notifications/message","params":{"level":"info","data":"hi"}}`,
	} {
		out, err := FilterToolsList([]byte(body), "application/json", allow)
		if err != nil || string(out) != body {
			t.Errorf("initialize-shaped %q: %s, %v", body, out, err)
		}
	}
}

func TestFilterSSEPassesNonJSONEvents(t *testing.T) {
	allow := func(name string) bool { return name == "search_memory" }
	// A real SSE initialize answer (data line + blank line), comments,
	// keep-alives and a non-JSON data event pass byte for byte; a tool
	// list in the same body is still filtered.
	body := ": ok\n\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2025-03-26\"}}\n\n" +
		"event: message\ndata: plain text, not json\n\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[{\"name\":\"search_memory\"},{\"name\":\"add_memory\"}]}}\n\n"
	out, err := FilterToolsList([]byte(body), "text/event-stream", allow)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if !strings.Contains(s, "protocolVersion") || !strings.Contains(s, "plain text, not json") ||
		!strings.Contains(s, ": ok") || strings.Contains(s, "add_memory") {
		t.Errorf("SSE: %s", s)
	}
	if !strings.HasPrefix(s, ": ok\n\n") {
		t.Errorf("the comment event lost bytes: %q", s)
	}
	// A mixed event (one JSON line, one not) is unreadable as one
	// message: fail closed.
	if _, err := FilterToolsList([]byte("data: {\"id\":1,\ndata: oops\n\n"), "text/event-stream", allow); err == nil {
		t.Error("mixed event passed")
	}
}

// A line that is no SSE field (data, event, id, retry) or comment is
// not something the filter can check: a lenient client could read a
// raw JSON tool list there. It fails closed (the fuzzer's find: a body
// "[" under text/event-stream passed untouched).
func TestFilterSSERefusesForeignLines(t *testing.T) {
	allow := func(name string) bool { return name == "search_memory" }
	for _, body := range []string{
		"[",
		`{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"add_memory"}]}}`,
		"[{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"tools\":[{\"name\":\"add_memory\"}]}}]\n\n",
		": ok\n{\"id\":1}\n\n",
		"dataX: {\"id\":1}\n\n",
	} {
		if out, err := FilterToolsList([]byte(body), "text/event-stream", allow); err == nil {
			t.Errorf("%q passed as %q", body, out)
		}
	}
	// The fields a server does send still pass.
	ok := "id: 7\nretry: 1000\nevent: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"n\"}\n\n"
	if out, err := FilterToolsList([]byte(ok), "text/event-stream", allow); err != nil || string(out) != ok {
		t.Errorf("known fields: %q, %v", out, err)
	}
}
