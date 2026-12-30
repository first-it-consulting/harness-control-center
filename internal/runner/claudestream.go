package runner

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

// The kinds a session event may have. Only these appear in a session log;
// the web view draws a row per kind.
const (
	EventText       = "text"        // what the agent said
	EventTool       = "tool"        // a tool the agent called
	EventToolResult = "tool_result" // what that tool answered
	EventTurnEnd    = "turn_end"    // the answer is complete
	EventMessage    = "message"     // a message from a person or a supervisor
	EventNotice     = "notice"      // the runner itself, e.g. truncation
)

// Who wrote a session event.
const (
	AuthorAgent  = "agent"
	AuthorUser   = "user"
	AuthorSystem = "system"
	// AuthorSupervisor: another agent that the person put in charge of this
	// one (ADR-0023). It is its own author rather than "user" or "system"
	// because a person has to be able to see, afterwards, that an agent - and
	// not they - steered this one.
	AuthorSupervisor = "supervisor"
)

// maxToolText bounds the tool input and tool result shown per event: a
// file an agent read is not the conversation. What the agent *said* is not
// cut - that is what a person came to read. sessionLog.append applies this
// after masking, so a cut can never leave the head of a secret behind.
const maxToolText = 2 << 10

// ParseClaudeLine turns one line of `claude -p --output-format
// stream-json --verbose` into session events. Lines that carry no
// conversation (the init banner, hooks) give no events and no error;
// something that is not a stream event at all is an error, so a caller can
// count what it could not read instead of silently losing it. It never
// panics on hostile input.
func ParseClaudeLine(line []byte) ([]SessionEvent, error) {
	var msg struct {
		Type    string `json:"type"`
		Subtype string `json:"subtype"`
		Message struct {
			Content []struct {
				Type    string          `json:"type"`
				Name    string          `json:"name"`
				Text    string          `json:"text"`
				Input   json.RawMessage `json:"input"`
				Content json.RawMessage `json:"content"`
			} `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(line, &msg); err != nil {
		return nil, err
	}
	if msg.Type == "" {
		return nil, errors.New("a stream line must have a type")
	}
	switch msg.Type {
	case "assistant":
		var out []SessionEvent
		for _, c := range msg.Message.Content {
			switch c.Type {
			case "text":
				if c.Text != "" {
					out = append(out, SessionEvent{Kind: EventText, Author: AuthorAgent, Text: c.Text})
				}
			case "tool_use":
				out = append(out, SessionEvent{Kind: EventTool, Author: AuthorAgent, Text: c.Name + ": " + compactJSON(c.Input)})
			}
		}
		return out, nil
	case "user":
		var out []SessionEvent
		for _, c := range msg.Message.Content {
			if c.Type != "tool_result" {
				continue
			}
			out = append(out, SessionEvent{Kind: EventToolResult, Author: AuthorAgent, Text: partsText(c.Content)})
		}
		return out, nil
	case "result":
		return []SessionEvent{{Kind: EventTurnEnd, Author: AuthorSystem, Text: msg.Subtype}}, nil
	default:
		return nil, nil
	}
}

// ParseThinking reads one stream line's reasoning estimate. The runtime
// reports its thinking as system/thinking_tokens lines carrying
// estimated_tokens; this returns that estimate and true for such a line and
// false for anything else, including lines that are not stream events at all.
// The estimate is a figure for the page's working row, never a session event:
// a turn thinks in thousands of lines.
func ParseThinking(line []byte) (int, bool) {
	var msg struct {
		Type    string `json:"type"`
		Subtype string `json:"subtype"`
		Tokens  int    `json:"estimated_tokens"`
	}
	if err := json.Unmarshal(line, &msg); err != nil {
		return 0, false
	}
	if msg.Type != "system" || msg.Subtype != "thinking_tokens" || msg.Tokens <= 0 {
		return 0, false
	}
	return msg.Tokens, true
}

// compactJSON prints a tool's input on one line, keys in the order Go
// marshals them, so the same call always shows the same way.
func compactJSON(raw json.RawMessage) string {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "{}"
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return string(raw)
	}
	return buf.String()
}

// partsText reads a tool_result's content, which is either a plain string
// or a list of parts, and returns the text of it.
func partsText(raw json.RawMessage) string {
	if len(bytes.TrimSpace(raw)) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err != nil {
		return string(raw)
	}
	var b strings.Builder
	for _, p := range parts {
		if p.Type != "text" || p.Text == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(p.Text)
	}
	return b.String()
}

// cutText keeps the first maxToolText bytes of s and marks the cut. It runs
// after masking, never before: see sessionLog.append. The cut
// moves back to a character boundary: cutting bytes can split a multi-byte
// character, and this text goes to a browser, where invalid UTF-8 shows as
// replacement characters.
func cutText(s string) string {
	if len(s) <= maxToolText {
		return s
	}
	cut := maxToolText
	for !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}
