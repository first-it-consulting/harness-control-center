package runner

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// streamPrefix starts every stream-json line on the console: streamWriter
// puts the type first. Claude Code does not always (2.1.353 begins its result
// line with "duration_api_ms"), so what comes from the agent is told by its
// fields, see isStream.
const streamPrefix = `{"type":"`

// jsonStart is what a line has to begin with to be held and looked at.
const jsonStart = `{"`

// maxStreamLine bounds one line of JSON held in memory. A longer one (a tool
// that answered with a large file) is replaced by a note: what cannot be read
// whole cannot be masked either.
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
	lineTooBig        // is one, and too long: dropped to its end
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
// line that is not of the stream after all is only masked.
func tidyStreamLine(line []byte, pieces [][]byte) []byte {
	if _, ok := ParseThinking(line); ok {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.UseNumber()
	var msg map[string]any
	if err := dec.Decode(&msg); err != nil || dec.More() || !isStream(msg) {
		return maskLiterals(line, pieces)
	}
	kind, _ := msg["type"].(string)
	message, _ := msg["message"].(map[string]any)
	switch kind {
	case "assistant", "user":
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
	case "result":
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

// literalRe finds the strings of JSON, also of JSON that is broken, doubled or
// followed by something else.
var literalRe = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)

// maskLiterals masks a line that is not of the stream string by string, each
// as it reads and not as it is spelled ("pa\u0022ss" is pa"ss). Every other
// byte stays as it came. A string whose escapes make no sense is masked whole.
func maskLiterals(line []byte, pieces [][]byte) []byte {
	if len(pieces) == 0 {
		return line
	}
	out := literalRe.ReplaceAllFunc(line, func(lit []byte) []byte {
		if !bytes.ContainsRune(lit, '\\') {
			return lit // the console's mask reads it as it is
		}
		var s string
		if json.Unmarshal(lit, &s) != nil {
			return []byte(`"` + Masked + `"`)
		}
		masked := string(maskWith(pieces, []byte(s)))
		if masked == s {
			return lit
		}
		return []byte(`"` + jsonEscaped(masked) + `"`)
	})
	// Quotes that do not pair (an agent ended in the middle of a line) hide a
	// string from the search above. Read the line once more as if it were all
	// one string, and leave it out if a secret turns up.
	out = maskWith(pieces, out)
	if plain := unescape(out); !bytes.Equal(maskWith(pieces, plain), plain) {
		return []byte("[hcc: this line held a secret and is left out]\n")
	}
	return out
}

// hex4 reads the four digits after \u.
func hex4(b []byte) (rune, bool) {
	if len(b) < 4 {
		return 0, false
	}
	var two [2]byte
	if _, err := hex.Decode(two[:], b[:4]); err != nil {
		return 0, false
	}
	return rune(two[0])<<8 | rune(two[1]), true
}

// unescape undoes JSON's escapes wherever they stand, inside a string or not.
func unescape(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		if b[i] != '\\' || i+1 == len(b) {
			out = append(out, b[i])
			continue
		}
		i++
		switch c := b[i]; c {
		case 'n':
			out = append(out, '\n')
		case 't':
			out = append(out, '\t')
		case 'r':
			out = append(out, '\r')
		case 'b':
			out = append(out, '\b')
		case 'f':
			out = append(out, '\f')
		case 'u':
			r, ok := hex4(b[i+1:])
			if !ok {
				out = append(out, '\\', 'u')
				continue
			}
			i += 4
			// The two halves of a character beyond the first 65536.
			if utf16.IsSurrogate(r) && bytes.HasPrefix(b[i+1:], []byte(`\u`)) {
				low, ok := hex4(b[i+3:])
				if pair := utf16.DecodeRune(r, low); ok && pair != utf8.RuneError {
					r = pair
					i += 6
				}
			}
			out = utf8.AppendRune(out, r)
		default:
			out = append(out, c)
		}
	}
	return out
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
