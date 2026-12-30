package runner

import (
	"encoding/json"
	"strings"
)

// streamResult is the line that ends Claude Code's stream-json: the answer,
// or why there is none.
type streamResult struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	Result  string `json:"result"`
}

// turnLimitSubtype is the result of a run Claude Code stopped at --max-turns.
const turnLimitSubtype = "error_max_turns"

// parseStreamResult reads a result line; ok is false for any other line.
func parseStreamResult(line string) (streamResult, bool) {
	var r streamResult
	if !strings.HasPrefix(line, jsonStart) || json.Unmarshal([]byte(line), &r) != nil {
		return streamResult{}, false
	}
	return r, r.Type == "result" && r.Subtype != ""
}

// ReadableConsole is a console with the agent's stream-json written as a
// person reads it: its words as they are, each tool it used on a line of its
// own with the answer below. A console without stream-json (an older image)
// comes back unchanged. The text is still the agent's: whoever shows it on a
// terminal passes it through safetext.
func ReadableConsole(console string) string {
	if !strings.Contains(console, streamPrefix+"assistant") && !strings.Contains(console, `"subtype":"`) {
		return console
	}
	var b strings.Builder
	last := ""
	for _, raw := range strings.SplitAfter(console, "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, jsonStart) {
			b.WriteString(raw)
			continue
		}
		var msg map[string]any
		if json.Unmarshal([]byte(line), &msg) != nil || !isStream(msg) {
			b.WriteString(raw)
			continue
		}
		evs, err := ParseClaudeLine([]byte(line))
		if err != nil {
			b.WriteString(raw)
			continue
		}
		for _, e := range evs {
			switch e.Kind {
			case EventText:
				last = e.Text
				b.WriteString(strings.TrimRight(e.Text, "\n") + "\n")
			case EventTool:
				b.WriteString("> " + e.Text + "\n")
			case EventToolResult:
				for _, l := range strings.Split(strings.TrimRight(e.Text, "\n"), "\n") {
					b.WriteString("  " + l + "\n")
				}
			}
		}
		// The result repeats the last words; it speaks only when it says
		// something of its own, such as an error of the model server.
		if r, ok := parseStreamResult(line); ok && r.Result != "" && strings.TrimSpace(r.Result) != strings.TrimSpace(last) {
			b.WriteString(strings.TrimRight(r.Result, "\n") + "\n")
		}
	}
	return b.String()
}
