package runner

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strings"
)

// streamPrefix starts every stream-json line on the console: streamWriter
// puts the type first. Claude Code does not always (2.1.353 begins its result
// line with "duration_api_ms"), so what comes from the agent is told by its
// fields, see isStream.
const streamPrefix = `{"type":"`

// streamHint finds what every line of the stream carries somewhere, in
// whatever order. It judges only lines too long to be parsed, and there a
// doubt drops the line: its secrets could not be decoded and masked.
var streamHint = regexp.MustCompile(`"(session_id|message|tool_use_id|parent_tool_use_id)"|"type"\s*:\s*"(assistant|user|result|system)"`)

// jsonStart is what a line has to begin with to be held and looked at.
const jsonStart = `{"`

// maxStreamLine bounds one stream-json line held in memory. A longer one (a
// tool that answered with a large file) is replaced by a note.
const maxStreamLine = 1 << 20

// streamWriter tidies the agent's stream-json on its way to the console. The
// agent's steps are worth keeping; the lines as they come are not:
//
//   - a secret inside a JSON string is escaped (`pa"ss` is `pa\"ss`), so a
//     mask that reads bytes walks past it. Here every string is decoded,
//     masked and encoded again.
//   - a tool's answer may be a whole file and would use up the console's
//     size limit before the agent gives its own. Long strings are cut - after
//     masking, so that a cut never leaves the head of a secret behind.
//   - thinking is reported in thousands of lines that say only a number.
//
// The lines keep the shape Claude Code gives them, so whoever reads a console
// reads old and new ones alike. Everything that is not stream-json (the
// kernel, init, an agent that prints plain text) passes through untouched and
// at once.
type streamWriter struct {
	w      io.Writer
	pieces [][]byte
	buf    []byte
	state  int // of the line being read
}

const (
	lineStart  = iota // not known yet
	linePlain         // is no JSON object: passes through
	lineStream        // is one: held until it is complete
	lineTooBig        // of the stream, and too long: dropped to its end
)

func newStreamWriter(w io.Writer, secrets []string) *streamWriter {
	return &streamWriter{w: w, pieces: secretPieces(secrets)}
}

func (s *streamWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		chunk, ended := p, false
		if i := bytes.IndexByte(p, '\n'); i >= 0 {
			chunk, ended = p[:i+1], true
		}
		p = p[len(chunk):]
		if err := s.take(chunk, ended); err != nil {
			return 0, err
		}
	}
	return n, nil
}

// take adds a piece of the current line; ended says it is the last one.
func (s *streamWriter) take(chunk []byte, ended bool) error {
	switch s.state {
	case linePlain:
		if ended {
			s.state = lineStart
		}
		_, err := s.w.Write(chunk)
		return err
	case lineTooBig:
		if ended {
			s.state = lineStart
		}
		return nil
	}
	s.buf = append(s.buf, chunk...)
	if s.state == lineStart {
		switch {
		case bytes.HasPrefix(s.buf, []byte(jsonStart)):
			s.state = lineStream
		case ended || !strings.HasPrefix(jsonStart, string(s.buf)):
			if !ended {
				s.state = linePlain
			}
			return s.flush(s.buf)
		default:
			return nil // too short to tell
		}
	}
	if len(s.buf) > maxStreamLine && !streamHint.Match(s.buf) {
		// Too long to look at, and nothing in it says it is of the stream:
		// it is the answer of an agent that prints plain text.
		s.state = linePlain
		if ended {
			s.state = lineStart
		}
		return s.flush(s.buf)
	}
	if len(s.buf) > maxStreamLine {
		s.state = lineTooBig
		if ended {
			s.state = lineStart
		}
		return s.flush([]byte(`{"type":"system","subtype":"hcc_line_too_long"}` + "\n"))
	}
	if !ended {
		return nil
	}
	s.state = lineStart
	return s.flush(tidyStreamLine(s.buf, s.pieces))
}

func (s *streamWriter) flush(b []byte) error {
	var err error
	if len(b) > 0 {
		_, err = s.w.Write(b)
	}
	if cap(s.buf) > 64<<10 {
		s.buf = nil // one large line must not keep its memory for the job
	}
	s.buf = s.buf[:0]
	return err
}

// Close writes what is left of the last line.
func (s *streamWriter) Close() error {
	if len(s.buf) == 0 {
		return nil
	}
	if s.state == lineStream {
		return s.flush(tidyStreamLine(s.buf, s.pieces))
	}
	return s.flush(s.buf)
}

// tidyStreamLine is one line masked and cut, or nil when it says nothing. A
// line that is no JSON after all comes back as it was; the console's own mask
// still reads it.
func tidyStreamLine(line []byte, pieces [][]byte) []byte {
	if _, ok := ParseThinking(line); ok {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.UseNumber()
	var msg map[string]any
	if err := dec.Decode(&msg); err != nil || dec.More() {
		return line
	}
	if !isStream(msg) {
		return maskedJSON(line, msg, pieces)
	}
	kind, _ := msg["type"].(string)
	message, _ := msg["message"].(map[string]any)
	switch {
	case kind == "assistant" || kind == "user":
		parts, _ := message["content"].([]any)
		kept := make([]any, 0, len(parts))
		for _, part := range parts {
			c, ok := part.(map[string]any)
			if !ok || c["type"] == "thinking" || c["type"] == "redacted_thinking" {
				continue
			}
			// What the agent says is what a person came to read: whole.
			kept = append(kept, tidyValue(c, pieces, c["type"] != "text"))
		}
		if len(kept) == 0 {
			return nil
		}
		return streamLine(kind, map[string]any{"message": map[string]any{"content": kept}})
	case kind == "result":
		out := map[string]any{}
		for _, k := range []string{"subtype", "is_error", "num_turns", "duration_ms", "result"} {
			if v, ok := msg[k]; ok {
				out[k] = tidyValue(v, pieces, false)
			}
		}
		return streamLine(kind, out)
	default:
		delete(msg, "type")
		return streamLine(kind, tidyValue(msg, pieces, true).(map[string]any))
	}
}

// maskedJSON is a line that holds some other JSON: byte for byte as it came,
// unless one of its strings held a secret the bytes do not show.
func maskedJSON(line []byte, msg map[string]any, pieces [][]byte) []byte {
	before, err := json.Marshal(msg)
	if err != nil {
		return line // decoded JSON always encodes
	}
	after, err := json.Marshal(tidyValue(msg, pieces, false))
	if err != nil || bytes.Equal(before, after) {
		return line
	}
	return append(after, '\n')
}

// isStream tells Claude Code's lines from an answer that happens to be JSON,
// which an agent of an older image may print and which stays as it is.
func isStream(msg map[string]any) bool {
	kind, _ := msg["type"].(string)
	switch kind {
	case "assistant", "user":
		m, _ := msg["message"].(map[string]any)
		_, ok := m["content"]
		return ok
	case "result", "system":
		_, ok := msg["subtype"].(string)
		return ok
	case "":
		return false
	}
	_, ok := msg["session_id"].(string) // every other line carries it
	return ok
}

// streamLine writes the type first: that is how a reader tells such a line
// from the rest of the console.
func streamLine(kind string, fields map[string]any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(kind); err != nil {
		return nil // a string always encodes
	}
	head := `{"type":` + strings.TrimSpace(b.String())
	b.Reset()
	if err := enc.Encode(fields); err != nil {
		return nil // decoded JSON always encodes
	}
	body := strings.TrimSpace(b.String())
	if body == "{}" {
		return []byte(head + "}\n")
	}
	return []byte(head + "," + body[1:] + "\n")
}

// tidyValue masks every string in v and, with cut, shortens the long ones.
func tidyValue(v any, pieces [][]byte, cut bool) any {
	switch t := v.(type) {
	case string:
		s := string(maskWith(pieces, []byte(t)))
		if cut {
			s = cutText(s)
		}
		return s
	case []any:
		for i := range t {
			t[i] = tidyValue(t[i], pieces, cut)
		}
		return t
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			out[string(maskWith(pieces, []byte(k)))] = tidyValue(x, pieces, cut)
		}
		return out
	default:
		return v
	}
}
