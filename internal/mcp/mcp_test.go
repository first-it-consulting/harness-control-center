package mcp

import (
	"strings"
	"testing"
)

func TestToolCalls(t *testing.T) {
	calls, err := ToolCalls([]byte(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"create_issue","arguments":{"title": "x",  "n": 1}}}`))
	if err != nil || len(calls) != 1 || calls[0].Tool != "create_issue" || calls[0].Arguments != `{"title":"x","n":1}` {
		t.Fatalf("calls = %+v, %v", calls, err)
	}
	calls, err = ToolCalls([]byte(`[{"jsonrpc":"2.0","id":1,"method":"tools/list"},{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"a"}},{"jsonrpc":"2.0","method":"notifications/initialized"}]`))
	if err != nil || len(calls) != 1 || calls[0].Tool != "a" || calls[0].Arguments != "{}" {
		t.Fatalf("batch: %+v, %v", calls, err)
	}
	for _, bad := range []string{
		`not json`,
		`{"method":"tools/call","params":{}}`,
		`{"method":"tools/call","params":{"name":""}}`,
		`{"method":"tools/call","params":{"name":"` + strings.Repeat("x", 200) + `"}}`,
		`[{"method":"tools/call","params":{"name":"a"}}, 5]`,
		`{"method":"tools/call","params":{"name":"a","arguments":{"x":}}}`,
	} {
		if _, err := ToolCalls([]byte(bad)); err == nil {
			t.Errorf("ToolCalls(%.40q) accepted", bad)
		}
	}
	if _, err := DescribeToolCall(ToolCall{Tool: "a", Arguments: strings.Repeat("x", MaxDetails)}); err == nil {
		t.Error("arguments too long to show were accepted")
	}
}

func FuzzToolCalls(f *testing.F) {
	f.Add([]byte(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"x","arguments":{}}}`))
	f.Add([]byte(`[{"method":"tools/call","params":{"name":"y"}}]`))
	f.Fuzz(func(t *testing.T, b []byte) {
		calls, err := ToolCalls(b)
		if err != nil {
			return
		}
		for _, c := range calls {
			if c.Tool == "" || len(c.Tool) > MaxToolName {
				t.Fatalf("accepted tool name %q", c.Tool)
			}
		}
	})
}

func TestParse(t *testing.T) {
	for in, want := range map[string]Message{
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`:         {ID: "1", Method: "tools/list"},
		`{"jsonrpc":"2.0","id":"a b","method":"x"}`:              {ID: `"a b"`, Method: "x"},
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`: {Method: "notifications/initialized"},
		`{"jsonrpc":"2.0","id":7,"result":{}}`:                   {ID: "7"},
	} {
		got, err := Parse([]byte(in))
		if err != nil || got != want {
			t.Errorf("Parse(%s) = %+v, %v", in, got, err)
		}
	}
	for _, bad := range []string{`[]`, `{"id":1,"method":"x"}`, `{"jsonrpc":"2.0"}`, `{"jsonrpc":"2.0","id":null}`, `x`} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("Parse(%s) accepted", bad)
		}
	}
	r := ErrorResponse(`"q"`, CodeNotApproved, `not "approved"`)
	if m, err := Parse(r); err != nil || !m.IsResponse() || m.ID != `"q"` {
		t.Errorf("ErrorResponse = %s (%+v, %v)", r, m, err)
	}
}

func TestResponseJSON(t *testing.T) {
	const answer = `{"jsonrpc":"2.0","id":1,"result":{"serverInfo":{"name":"notes"}}}`
	const other = `{"jsonrpc":"2.0","id":2,"result":{}}`

	// A JSON body is the message itself.
	for _, ct := range []string{"application/json", "application/json; charset=utf-8", "Application/JSON"} {
		got, err := ResponseJSON([]byte(answer), ct, "1")
		if err != nil || string(got) != answer {
			t.Errorf("ResponseJSON(%q, %q) = %s, %v", answer, ct, got, err)
		}
	}
	// A batch holds the response among its messages.
	got, err := ResponseJSON([]byte(`[`+other+`,`+answer+`]`), "application/json", "1")
	if err != nil || string(got) != answer {
		t.Errorf("batch: %s, %v", got, err)
	}
	// In a stream the answer is the event data that responds to the id.
	sse := "event: message\ndata: " + `{"jsonrpc":"2.0","method":"notifications/message","params":{}}` +
		"\n\ndata: " + answer + "\n\n"
	got, err = ResponseJSON([]byte(sse), "text/event-stream", "1")
	if err != nil || string(got) != answer {
		t.Errorf("stream: %s, %v", got, err)
	}
	// Everything else is an error, and no error quotes the body.
	for _, bad := range []struct {
		body, ct, id, why string
	}{
		{answer, "application/json", "2", "another request"},
		{answer, "application/json", "", "no request id"},
		{`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "application/json", "1", "a request is no response"},
		{`{"id":1,"result":{}}`, "application/json", "1", "not JSON-RPC 2.0"},
		{`{"jsonrpc":"2.0","id":1,"result":`, "application/json", "1", "not strict JSON"},
		{sse, "text/event-stream", "2", "stream without the answer"},
		{`{"jsonrpc":"2.0","id":1,"result":{}}`, "text/html", "1", "unknown content type"},
		{answer, "", "1", "no content type"},
	} {
		out, err := ResponseJSON([]byte(bad.body), bad.ct, bad.id)
		if err == nil {
			t.Errorf("ResponseJSON accepted (%s)", bad.why)
		} else if strings.Contains(err.Error(), "serverInfo") {
			t.Errorf("the error quotes the body: %v", err)
		}
		if out != nil {
			t.Errorf("ResponseJSON returned a body alongside the error (%s)", bad.why)
		}
	}
}
