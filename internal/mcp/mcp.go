// Package mcp reads Model Context Protocol messages (JSON-RPC 2.0) where
// the runner must understand them: tool calls that approval gates hold
// or a tool allowlist refuses, and the requests and responses it relays
// for MCP servers run as plugins (ADR-0014).
package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Limits for showing tool calls.
const (
	MaxDetails  = 2048
	MaxToolName = 128
	// MaxTools bounds the tools of one tools/list result a filter reads;
	// more is refused rather than passed through.
	MaxTools = 1024
)

// ToolCall is one MCP tools/call in a JSON-RPC message.
type ToolCall struct {
	Tool string
	// Arguments as sent (compact JSON).
	Arguments string
}

// ToolCalls reads a JSON-RPC message (an object, or a batch) and returns
// its tool calls. It fails for anything it cannot read in full, so a
// gated call can never hide in a message it does not understand.
func ToolCalls(body []byte) ([]ToolCall, error) {
	var calls []ToolCall
	err := eachMessage(body, func(m msgFields, _ string) error {
		if m.Method == nil || *m.Method != "tools/call" {
			return nil
		}
		if m.Params.Name == nil || *m.Params.Name == "" || len(*m.Params.Name) > MaxToolName {
			return errors.New("a tool call without a valid tool name")
		}
		args := "{}"
		if len(m.Params.Arguments) > 0 {
			var buf bytes.Buffer
			if err := json.Compact(&buf, m.Params.Arguments); err != nil {
				return fmt.Errorf("tool arguments: %w", err)
			}
			args = buf.String()
		}
		calls = append(calls, ToolCall{Tool: *m.Params.Name, Arguments: args})
		return nil
	})
	return calls, err
}

// Refusal checks the tools/call messages of a request body (an object or
// a batch, read strictly) against bad, which names the tools this agent
// may not call. With none bad it returns refused=false. When one is bad
// the whole body is refused (a batch holding one forbidden call must not
// reach the server at all) and Refusal returns one JSON-RPC error per
// message of the body that expects a response, so no waiting client
// hangs. A body that cannot be read strictly is an error: the caller
// refuses it too (fail closed), as gates do.
func Refusal(body []byte, bad func(tool string) bool) (responses [][]byte, refused bool, err error) {
	var badNames []string
	if err := eachMessage(body, func(m msgFields, _ string) error {
		if m.Method == nil || *m.Method != "tools/call" {
			return nil
		}
		if m.Params.Name == nil || *m.Params.Name == "" || len(*m.Params.Name) > MaxToolName {
			return errors.New("a tool call without a valid tool name")
		}
		if bad(*m.Params.Name) {
			badNames = append(badNames, *m.Params.Name)
		}
		return nil
	}); err != nil {
		return nil, false, err
	}
	if len(badNames) == 0 {
		return nil, false, nil
	}
	msgs, batch, err := rawMessages(body)
	if err != nil {
		return nil, false, err
	}
	// Answer every message of the body that expects a response, each
	// with its own reason (a tool call names its tool; a batch says the
	// whole batch fell).
	seen := map[string]bool{}
	for _, m := range msgs {
		var f msgFields
		if err := json.Unmarshal(m, &f); err != nil {
			return nil, false, fmt.Errorf("not a JSON-RPC message: %w", err)
		}
		id := compact(f.ID)
		if !f.requestsAnswer(id) || seen[id] {
			continue // notifications get no answer; one answer per id
		}
		seen[id] = true
		why := "this message is part of a batch that holds a tool this agent may not call, so the whole batch is refused"
		if !batch {
			why = fmt.Sprintf("tool %s is not allowed for this agent (the harness lists the tools it may call)", badNames[0])
		}
		responses = append(responses, ErrorResponse(id, CodeToolNotAllowed, why))
	}
	return responses, true, nil
}

// HasMethod reports whether the message or batch (read strictly) holds a
// request with method.
func HasMethod(body []byte, method string) (bool, error) {
	found := false
	err := eachMessage(body, func(m msgFields, _ string) error {
		if m.Method != nil && *m.Method == method {
			found = true
		}
		return nil
	})
	return found, err
}

// msgFields are the parts of a message the readers here need.
type msgFields struct {
	Method *string         `json:"method"`
	ID     json.RawMessage `json:"id"`
	Params struct {
		Name      *string         `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"params"`
}

// requestsAnswer reports whether the message (method, id) expects a
// response.
func (m msgFields) requestsAnswer(id string) bool {
	return m.Method != nil && *m.Method != "" && id != ""
}

// eachMessage reads a JSON-RPC message or batch strictly and calls fn
// per message, with its fields and its id (compact JSON, "" when it has
// none). It fails for anything it cannot read in full.
func eachMessage(body []byte, fn func(m msgFields, id string) error) error {
	msgs, _, err := rawMessages(body)
	if err != nil {
		return err
	}
	for _, m := range msgs {
		var f msgFields
		if err := json.Unmarshal(m, &f); err != nil {
			return fmt.Errorf("not a JSON-RPC message: %w", err)
		}
		if err := fn(f, compact(f.ID)); err != nil {
			return err
		}
	}
	return nil
}

// rawMessages splits a strictly-read body into its messages and reports
// whether it was a batch.
func rawMessages(body []byte) ([]json.RawMessage, bool, error) {
	body = bytes.TrimSpace(body)
	if err := StrictJSON(body); err != nil {
		return nil, false, err
	}
	if len(body) == 0 {
		return nil, false, errors.New("empty body")
	}
	if body[0] == '[' {
		var msgs []json.RawMessage
		if err := json.Unmarshal(body, &msgs); err != nil {
			return nil, false, fmt.Errorf("not a JSON-RPC batch: %w", err)
		}
		return msgs, true, nil
	}
	return []json.RawMessage{body}, false, nil
}

// compact writes raw compactly ("" for empty or null).
func compact(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return ""
	}
	return buf.String()
}

// DescribeToolCall is what a person approving a call sees; it must show
// the call in full.
func DescribeToolCall(c ToolCall) (string, error) {
	d := fmt.Sprintf("tool %s, arguments %s", c.Tool, c.Arguments)
	if len(d) > MaxDetails {
		return "", fmt.Errorf("its arguments are longer than %d bytes", MaxDetails)
	}
	return d, nil
}

// Message is a JSON-RPC message's envelope.
type Message struct {
	// ID is set for requests and responses (compact JSON).
	ID string
	// Method is set for requests and notifications.
	Method string
}

// Parse reads one JSON-RPC message (no batches: MCP's current transport
// sends one message per request).
func Parse(b []byte) (Message, error) {
	var m struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
	}
	b = bytes.TrimSpace(b)
	if len(b) == 0 || b[0] != '{' {
		return Message{}, errors.New("not a JSON-RPC message object")
	}
	if err := StrictJSON(b); err != nil {
		return Message{}, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return Message{}, fmt.Errorf("not a JSON-RPC message: %w", err)
	}
	if m.JSONRPC != "2.0" {
		return Message{}, errors.New(`not JSON-RPC 2.0 ("jsonrpc": "2.0" missing)`)
	}
	out := Message{Method: m.Method}
	if len(m.ID) > 0 && string(m.ID) != "null" {
		var buf bytes.Buffer
		if err := json.Compact(&buf, m.ID); err != nil {
			return Message{}, err
		}
		out.ID = buf.String()
	}
	if out.ID == "" && out.Method == "" {
		return Message{}, errors.New("a JSON-RPC message with neither id nor method")
	}
	return out, nil
}

// IsRequest reports a method call that expects a response.
func (m Message) IsRequest() bool { return m.Method != "" && m.ID != "" }

// IsNotification reports a method call without a response.
func (m Message) IsNotification() bool { return m.Method != "" && m.ID == "" }

// IsResponse reports a result or error for a request.
func (m Message) IsResponse() bool { return m.Method == "" && m.ID != "" }

// ErrorResponse is a JSON-RPC error response to the request with id.
func ErrorResponse(id string, code int, message string) []byte {
	if id == "" {
		id = "null"
	}
	msg, _ := json.Marshal(message)
	return []byte(`{"jsonrpc":"2.0","id":` + id + `,"error":{"code":` + fmt.Sprint(code) + `,"message":` + string(msg) + `}}`)
}

// Error codes the proxy and the runner answer with.
const (
	CodeNotApproved = -32001
	CodeUnavailable = -32002
	// CodeToolNotAllowed answers a tools/call of a tool the harness does
	// not name, and a tools/list answer that could not be filtered.
	CodeToolNotAllowed = -32003
)

// FilterToolsList filters a tools/list response so the agent sees only
// the tools allow() names. contentType decides how the body is read:
// "application/json" (one JSON-RPC message or batch) and
// "text/event-stream" (MCP's SSE responses; parameters such as charset
// are accepted). In an SSE body only the events whose data is a JSON-RPC
// response are filtered; other events keep every byte as they came. A
// body it cannot read strictly, or that offers more than MaxTools
// tools, is an error, never a passthrough: whoever calls this refuses
// instead (fail closed).
func FilterToolsList(body []byte, contentType string, allow func(string) bool) ([]byte, error) {
	base, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(contentType)), ";")
	switch base {
	case "application/json":
		return filterJSONTools(body, allow)
	case "text/event-stream":
		return filterSSETools(body, allow)
	default:
		return nil, fmt.Errorf("its content type %q is not one that can be filtered", contentType)
	}
}

// ResponseJSON pulls the JSON-RPC response to the request with the given
// id (compact JSON) out of a streamable HTTP answer. contentType decides
// how the body is read, as FilterToolsList's does: "application/json" (one
// JSON-RPC message or batch) and "text/event-stream" (MCP's SSE responses;
// parameters such as charset are accepted). In a stream the answer is the
// data of the event that responds to the id; other events are skipped.
// Whoever calls this refuses instead (fail closed): a body it cannot read
// strictly, a stream with no such response, a message that is not a
// response, or an answer to another request is an error, and no error
// quotes the body.
func ResponseJSON(body []byte, contentType, id string) ([]byte, error) {
	if id == "" {
		return nil, errors.New("no request id to answer")
	}
	base, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(contentType)), ";")
	switch base {
	case "application/json":
		return responseInBody(body, id)
	case "text/event-stream":
		for _, ev := range splitSSE(body) {
			if !ev.hasData {
				continue
			}
			if out, err := responseInBody(bytes.TrimSpace(ev.data), id); err == nil {
				return out, nil
			}
		}
		return nil, errors.New("the stream holds no response to the request")
	default:
		return nil, fmt.Errorf("its content type %q is not one a server answers in", contentType)
	}
}

// responseInBody reads one JSON-RPC message or batch strictly and returns
// the message that is the response to id.
func responseInBody(body []byte, id string) ([]byte, error) {
	msgs, _, err := rawMessages(body)
	if err != nil {
		return nil, err
	}
	for _, m := range msgs {
		var f struct {
			JSONRPC string          `json:"jsonrpc"`
			Method  *string         `json:"method"`
			ID      json.RawMessage `json:"id"`
		}
		if err := json.Unmarshal(m, &f); err != nil {
			return nil, fmt.Errorf("not a JSON-RPC message: %w", err)
		}
		if f.JSONRPC != "2.0" || f.Method != nil || compact(f.ID) != id {
			continue
		}
		return m, nil
	}
	return nil, fmt.Errorf("no response to request %s", id)
}

// filterJSONTools filters one JSON-RPC message or batch.
func filterJSONTools(body []byte, allow func(string) bool) ([]byte, error) {
	msgs, batch, err := rawMessages(body)
	if err != nil {
		return nil, err
	}
	parts := make([][]byte, len(msgs))
	for i, m := range msgs {
		out, err := filterToolsResult(m, allow)
		if err != nil {
			return nil, fmt.Errorf("message %d: %w", i, err)
		}
		parts[i] = out
	}
	if !batch {
		return parts[0], nil
	}
	var b bytes.Buffer
	b.WriteByte('[')
	for i, p := range parts {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(p)
	}
	b.WriteByte(']')
	return b.Bytes(), nil
}

// filterToolsResult filters one message's result if it lists tools;
// anything else (an error response, a notification, a result without a
// tool list) is returned as it came.
func filterToolsResult(raw json.RawMessage, allow func(string) bool) ([]byte, error) {
	// Whether a "result" key is there at all needs a raw decode.
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, fmt.Errorf("not a JSON-RPC message: %w", err)
	}
	res, hasResult := probe["result"]
	if _, hasMethod := probe["method"]; hasMethod || !hasResult {
		return bytes.Clone(raw), nil // not a response
	}
	var result struct {
		Tools json.RawMessage `json:"tools"`
	}
	if err := json.Unmarshal(res, &result); err != nil {
		return nil, fmt.Errorf("its result cannot be read: %w", err)
	}
	if len(result.Tools) == 0 {
		return bytes.Clone(raw), nil // a result without a tool list
	}
	var tools []json.RawMessage
	if err := json.Unmarshal(result.Tools, &tools); err != nil {
		return nil, fmt.Errorf("its tool list cannot be read: %w", err)
	}
	if len(tools) > MaxTools {
		return nil, fmt.Errorf("it offers more than %d tools", MaxTools)
	}
	kept := make([]json.RawMessage, 0, len(tools))
	changed := false
	for _, t := range tools {
		name, err := toolName(t)
		if err != nil {
			return nil, err
		}
		if allow(name) {
			kept = append(kept, t)
		} else {
			changed = true
		}
	}
	if !changed {
		// Nothing hidden: the bytes the server sent stay as they are.
		return bytes.Clone(raw), nil
	}
	// Rebuild the response: the same envelope, the result's tools
	// replaced, everything else of the result kept.
	var resultFields map[string]json.RawMessage
	if err := json.Unmarshal(res, &resultFields); err != nil {
		return nil, fmt.Errorf("its result cannot be read: %w", err)
	}
	resultFields["tools"] = keptTools(kept)
	newRes, err := json.Marshal(resultFields)
	if err != nil {
		return nil, err
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("not a JSON-RPC message: %w", err)
	}
	env["result"] = newRes
	return json.Marshal(env)
}

// toolName reads one tool object's name by raw keys: exactly one key
// spelled "name" (any case) with a plain, bounded string. Go's decoder
// would let "NAME" answer for "name" (it matches keys case-insensitively),
// and two spellings leave it guessing which one the server meant - both
// are refused, not guessed: the kept or hidden decision must not rest on
// what a decoder happened to prefer.
func toolName(raw json.RawMessage) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return "", fmt.Errorf("one of its tools cannot be read: %w", err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return "", errors.New("one of its tools is not an object")
	}
	name := ""
	found := 0
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return "", fmt.Errorf("one of its tools cannot be read: %w", err)
		}
		key, ok := k.(string)
		if !ok {
			return "", errors.New("one of its tools has a key that is not text")
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return "", fmt.Errorf("one of its tools cannot be read: %w", err)
		}
		if strings.EqualFold(key, "name") {
			found++
			name = string(v)
		}
	}
	if _, err := dec.Token(); err != nil { // closing brace
		return "", fmt.Errorf("one of its tools cannot be read: %w", err)
	}
	if found != 1 {
		return "", fmt.Errorf("one of its tools names itself %d times", found)
	}
	var s string
	if err := json.Unmarshal([]byte(name), &s); err != nil {
		return "", fmt.Errorf("one of its tools has a name that is not text: %w", err)
	}
	if s == "" || len(s) > MaxToolName {
		return "", errors.New("one of its tools has no usable name")
	}
	return s, nil
}

// keptTools writes the kept tool objects as one array.
func keptTools(kept []json.RawMessage) json.RawMessage {
	var b bytes.Buffer
	b.WriteByte('[')
	for i, t := range kept {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(t)
	}
	b.WriteByte(']')
	return b.Bytes()
}

// filterSSETools filters the data of every SSE event whose data is a
// JSON-RPC response; every other event keeps its bytes as they came.
func filterSSETools(body []byte, allow func(string) bool) ([]byte, error) {
	out := make([]byte, 0, len(body)+16)
	for _, ev := range splitSSE(body) {
		if ev.foreign {
			// A line that is no SSE field a server sends (data, event,
			// id, retry) or a comment: a client reading leniently could
			// take it for a message, so nothing in it can be checked.
			return nil, errors.New("one of its lines is not a server-sent event field")
		}
		d := bytes.TrimSpace(ev.data)
		if !ev.hasData || len(d) == 0 {
			out = append(out, ev.raw...) // a comment, a keep-alive, an empty event
			continue
		}
		if !ev.hasJSON {
			// No data line is a JSON-RPC message (or batch): no event of
			// this one can carry a tool list, so it passes byte for byte.
			// A mixed event (one line JSON, one not) still goes to the
			// strict read below, which fails closed.
			out = append(out, ev.raw...)
			continue
		}
		if d[0] != '{' && d[0] != '[' {
			// The whole data joins to something that is not JSON-RPC
			// (e.g. a JSON line and a text line): it could hold tools in
			// any form. Fail closed.
			return nil, errors.New("one of its events is not JSON-RPC")
		}
		// One data line carrying the whole message: rewrite that line in
		// place and keep every other line's bytes. A message split over
		// several data lines is rebuilt as one data line (valid SSE).
		lines := splitLines(ev.lines)
		kept := make([][]byte, 0, len(lines))
		term := ""
		for _, ln := range lines {
			if _, ok := sseData(ln); !ok {
				kept = append(kept, ln)
				continue
			}
			_, term = cutTerm(ln)
		}
		if term == "" {
			term = "\n" // the event had no terminator on its last line
		}
		filtered, err := filterJSONTools(ev.data, allow)
		if err != nil {
			return nil, err
		}
		for _, ln := range kept {
			out = append(out, ln...)
		}
		out = append(out, "data: "...)
		out = append(out, filtered...)
		out = append(out, term...)
		out = append(out, ev.blank...) // the blank line that ended the event
	}
	return out, nil
}

// sseEvent is one event of a server-sent-events body: the lines before
// its closing blank line (lines), that blank line's terminator (blank),
// the event's joined data fields as a client reads them (data, only
// meaningful when hasData), and every raw byte it came as (raw).
type sseEvent struct {
	lines   []byte
	blank   string
	hasData bool
	// hasJSON says at least one data line starts with '{' or '[' (a
	// JSON-RPC message or batch).
	hasJSON bool
	// foreign says a line is neither a comment nor one of the fields
	// data, event, id or retry.
	foreign bool
	data    []byte
	raw     []byte
}

// splitSSE splits an SSE body into events; an event ends at the blank
// line after it (that blank line stays in raw).
func splitSSE(body []byte) []sseEvent {
	var events []sseEvent
	start := 0
	for i := 0; i < len(body); {
		j := i
		for j < len(body) && body[j] != '\n' && body[j] != '\r' {
			j++
		}
		term := ""
		if j < len(body) {
			if body[j] == '\r' && j+1 < len(body) && body[j+1] == '\n' {
				term = "\r\n"
			} else {
				term = string(body[j])
			}
		}
		if j+len(term) > i && len(bytes.Trim(body[i:j], "\r\n")) == 0 { // blank line: the event ends
			events = append(events, makeSSEEvent(body[start:i], term))
			start = j + len(term)
		}
		i = j + len(term)
	}
	if start < len(body) {
		events = append(events, makeSSEEvent(body[start:], ""))
	}
	return events
}

func makeSSEEvent(lines []byte, blankTerm string) sseEvent {
	raw := lines
	if blankTerm != "" {
		raw = append(bytes.Clone(lines), blankTerm...) // the blank line belongs to the event
	}
	ev := sseEvent{lines: lines, blank: blankTerm, raw: raw}
	for _, ln := range splitLines(lines) {
		if !sseKnownLine(ln) {
			ev.foreign = true
		}
		v, ok := sseData(ln)
		if !ok {
			continue
		}
		ev.hasData = true
		d := bytes.TrimLeft(v, " \t")
		if len(d) > 0 && (d[0] == '{' || d[0] == '[') {
			ev.hasJSON = true
		}
		if v == nil {
			v = []byte{}
		}
		if len(ev.data) > 0 {
			ev.data = append(ev.data, '\n')
		}
		ev.data = append(ev.data, v...)
	}
	return ev
}

// splitLines splits body into lines, each keeping its terminator
// (CRLF, LF or CR) if it had one.
func splitLines(body []byte) [][]byte {
	var lines [][]byte
	start := 0
	for i := 0; i < len(body); i++ {
		if body[i] != '\n' && body[i] != '\r' {
			continue
		}
		end := i + 1 // one terminator byte
		if body[i] == '\r' && i+1 < len(body) && body[i+1] == '\n' {
			end++ // CRLF belongs to this line
		}
		lines = append(lines, body[start:end])
		start = end
	}
	if start < len(body) {
		lines = append(lines, body[start:])
	}
	return lines
}

// cutTerm splits a line into its content and terminator.
func cutTerm(ln []byte) ([]byte, string) {
	if bytes.HasSuffix(ln, []byte("\r\n")) {
		return ln[:len(ln)-2], "\r\n"
	}
	if len(ln) > 0 && (ln[len(ln)-1] == '\n' || ln[len(ln)-1] == '\r') {
		return ln[:len(ln)-1], string(ln[len(ln)-1])
	}
	return ln, ""
}

// sseKnownLine reports whether an SSE line is empty, a comment, or one
// of the fields data, event, id and retry (the field name runs up to
// the first colon, or is the whole line).
func sseKnownLine(ln []byte) bool {
	body, _ := cutTerm(ln)
	if len(body) == 0 || body[0] == ':' {
		return true
	}
	name, _, _ := bytes.Cut(body, []byte(":"))
	switch string(name) {
	case "data", "event", "id", "retry":
		return true
	}
	return false
}

// sseData returns an SSE line's data-field value, if it has one.
func sseData(ln []byte) ([]byte, bool) {
	body, _ := cutTerm(ln)
	rest, ok := bytes.CutPrefix(body, []byte("data:"))
	if !ok {
		if !bytes.Equal(body, []byte("data")) {
			return nil, false
		}
		return nil, true // the bare "data" field: an empty value
	}
	return bytes.TrimPrefix(rest, []byte(" ")), true
}
