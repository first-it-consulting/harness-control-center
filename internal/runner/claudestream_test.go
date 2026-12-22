package runner

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestParseClaudeLine(t *testing.T) {
	cases := []struct {
		name string
		line string
		want []SessionEvent // nil means: no events, no error
		err  bool
	}{
		{
			name: "assistant text",
			line: `{"type":"assistant","message":{"content":[{"type":"text","text":"hello"}]}}`,
			want: []SessionEvent{{Kind: EventText, Author: AuthorAgent, Text: "hello"}},
		},
		{
			name: "assistant tool use",
			line: `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"ls"}}]}}`,
			want: []SessionEvent{{Kind: EventTool, Author: AuthorAgent, Text: `Bash: {"command":"ls"}`}},
		},
		{
			name: "two parts in one message",
			line: `{"type":"assistant","message":{"content":[{"type":"text","text":"thinking"},{"type":"tool_use","name":"Read","input":{"path":"a"}}]}}`,
			want: []SessionEvent{
				{Kind: EventText, Author: AuthorAgent, Text: "thinking"},
				{Kind: EventTool, Author: AuthorAgent, Text: `Read: {"path":"a"}`},
			},
		},
		{
			name: "tool result",
			line: `{"type":"user","message":{"content":[{"type":"tool_result","content":"a\nb"}]}}`,
			want: []SessionEvent{{Kind: EventToolResult, Author: AuthorAgent, Text: "a\nb"}},
		},
		{
			name: "result ends the turn",
			line: `{"type":"result","subtype":"success","total_cost_usd":0.02}`,
			want: []SessionEvent{{Kind: EventTurnEnd, Author: AuthorSystem, Text: "success"}},
		},
		{name: "system init is not conversation", line: `{"type":"system","subtype":"init"}`},
		{name: "not json", line: `not json`, err: true},
		{name: "no type", line: `{}`, err: true},
		{name: "empty", line: ``, err: true},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseClaudeLine([]byte(tt.line))
			if tt.err {
				if err == nil {
					t.Fatalf("ParseClaudeLine(%q) = %v, want an error", tt.line, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseClaudeLine(%q): %v", tt.line, err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("ParseClaudeLine(%q) = %+v, want %d events", tt.line, got, len(tt.want))
			}
			for i, w := range tt.want {
				if got[i].Kind != w.Kind || got[i].Author != w.Author || got[i].Text != w.Text {
					t.Errorf("event %d = %+v, want %+v", i, got[i], w)
				}
			}
		})
	}
}

// toolResultEvent is one tool_result line of the shape Claude Code prints.
func toolResultEvent(t *testing.T, payload string) SessionEvent {
	t.Helper()
	body, err := json.Marshal(map[string]any{"type": "user",
		"message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "content": payload}}}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseClaudeLine(body)
	if err != nil {
		t.Fatalf("ParseClaudeLine: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d events, want 1", len(got))
	}
	return got[0]
}

// ParseThinking reads only the runtime's reasoning estimate: the
// system/thinking_tokens line's estimated_tokens. Everything else - other
// system lines, assistant text, a zero or missing estimate, a line that is
// not JSON - is not a thinking line.
func TestParseThinking(t *testing.T) {
	if n, ok := ParseThinking([]byte(`{"type":"system","subtype":"thinking_tokens","estimated_tokens":42}`)); !ok || n != 42 {
		t.Errorf("a thinking line = (%d, %v), want (42, true)", n, ok)
	}
	for _, line := range []string{
		`{"type":"system","subtype":"init"}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"hi"}]}}`,
		`{"type":"system","subtype":"thinking_tokens"}`,
		`{"type":"system","subtype":"thinking_tokens","estimated_tokens":0}`,
		`not json at all`,
		``,
	} {
		if n, ok := ParseThinking([]byte(line)); ok {
			t.Errorf("ParseThinking(%q) = (%d, true), want false", line, n)
		}
	}
}

// A tool's payload is kept short in the log, and the cut is marked. What the
// agent said is not cut at all: see TestSessionAgentTextIsNotCut.
func TestSessionLogCutsLongToolText(t *testing.T) {
	stored := newSessionLog(nil)
	stored.append(toolResultEvent(t, strings.Repeat("x", 5<<10)))
	text := stored.since(0)[0].Text
	if n := len([]rune(text)); n != maxToolText+1 {
		t.Errorf("text is %d runes, want %d (cut to %d plus the ellipsis)", n, maxToolText+1, maxToolText)
	}
	if !strings.HasSuffix(text, "…") {
		t.Errorf("cut text must end with an ellipsis, ends with %q", text[len(text)-8:])
	}
}

// A multi-byte character must not be cut in half: the text goes to a
// browser, and invalid UTF-8 there becomes replacement characters.
func TestSessionLogCutKeepsUTF8(t *testing.T) {
	stored := newSessionLog(nil)
	stored.append(toolResultEvent(t, strings.Repeat("ä", 5<<10)))
	text := stored.since(0)[0].Text
	if !utf8.ValidString(text) {
		t.Errorf("cut text is not valid UTF-8 any more: %q", text[len(text)-8:])
	}
}

// FuzzParseClaudeLine: hostile input must never panic, and any event it
// does produce must carry one of the six kinds the web view knows.
func FuzzParseClaudeLine(f *testing.F) {
	seeds := []string{
		`{"type":"assistant","message":{"content":[{"type":"text","text":"hi"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"ls"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"out"}]}}`,
		`{"type":"result","subtype":"success"}`,
		`{"type":"system","subtype":"init"}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":[{"type":"text","text":"a"},{"type":"image"}]}]}}`,
		`not json`, `{}`, `{"type"`, `{"type":"assistant","message":{"content":"not a list"}}`,
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	kinds := map[string]bool{EventText: true, EventTool: true, EventToolResult: true,
		EventTurnEnd: true, EventMessage: true, EventNotice: true}
	authors := map[string]bool{AuthorAgent: true, AuthorUser: true, AuthorSystem: true}
	f.Fuzz(func(t *testing.T, line []byte) {
		evs, err := ParseClaudeLine(line)
		if err != nil {
			return
		}
		for _, e := range evs {
			if !kinds[e.Kind] {
				t.Fatalf("event kind %q is not one of the six (%q)", e.Kind, line)
			}
			if !authors[e.Author] {
				t.Fatalf("event author %q is not one of the three (%q)", e.Author, line)
			}
		}
	})
}
