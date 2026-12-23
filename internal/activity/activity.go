// Package activity is the Control Center's activity stream (ADR-0034): a
// bounded, owner-only log of what hcc is doing, built from structured events
// rather than a copy of debug logging.
//
// The whole point is that a secret can never ride along. An Event carries only
// the fields below; there is no free map a producer can stuff a body, a header,
// a query string or a token into. Producers build events through the typed
// constructors here, which take a fixed set of arguments. Nothing a remote side
// wrote (a runner's error text, a device's name) is stored as free text - a
// runner failure becomes a status code and an error kind, a sign-in becomes an
// outcome - so a value that happens to look like a secret cannot enter the
// stream, the file or the page. internal/safetext neutralises the one piece of
// remote text we do keep (a runner's name), and the redaction test feeds known
// secret values through every producer and fails if any of them appears.
package activity

import (
	"strconv"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/safetext"
)

// Level is how loud an event is. The page colours a row by it.
type Level string

// The levels an event can carry; the page colours a row by it.
const (
	Info  Level = "info"
	Warn  Level = "warn"
	Error Level = "error"
)

// ErrKind is the closed set of ways a call to a runner can fail. The raw error
// text is never kept (it can carry a secret); only this kind and the status
// code are.
type ErrKind string

// The closed set of ways a call to a runner can fail.
const (
	Unreachable ErrKind = "unreachable" // the ssh/stdio connection could not be made
	Timeout     ErrKind = "timeout"     // the call ran out of its deadline
	Refused     ErrKind = "refused"     // the runner answered with an error of its own
	HTTP5xx     ErrKind = "http-5xx"    // the runner's HTTP layer returned 5xx
)

// Route is a route PATTERN (e.g. "GET /api/runners/{runner}" on the Control
// Center side, "/v1/jobs/{id}" on the runner side), never a concrete path. It
// is its own type so a raw path - which would carry ids and names, and could
// carry a secret - cannot be passed to a constructor by accident.
type Route string

// Method folds an incoming HTTP method to a closed set. A client can send any
// word as a method, so anything unexpected becomes "OTHER" rather than free
// text that could hold a secret.
func Method(m string) string {
	switch m {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS":
		return m
	default:
		return "OTHER"
	}
}

// Setting is the closed set of Control Center settings whose change is worth a
// line. It is a type, not free text, so a settings event can never carry a
// value the owner typed.
type Setting string

// The settings whose change the activity log records.
const (
	SettingPassword       Setting = "the password"
	SettingPreferences    Setting = "the display preferences"
	SettingProviders      Setting = "the model providers"
	SettingPolicies       Setting = "the policies"
	SettingRemote         Setting = "remote access"
	SettingAccount        Setting = "the account"
	SettingRunnerSettings Setting = "a runner's settings"
)

// Field is one named value shown when a row is opened. Producers never add a
// field with a caller-chosen name holding arbitrary text; the constructors use a
// fixed set (method, route, status, ms, who, kind).
type Field struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Event is one line of the stream. Its JSON tags are the allowlist: only these
// fields are ever serialised to the file or the API, so a body, header, cookie
// or token has nowhere to go.
type Event struct {
	Seq      uint64    `json:"seq"`
	Time     time.Time `json:"time"`
	Source   string    `json:"source"` // "control" or "runner:<name>"
	Kind     string    `json:"kind"`   // request | runner-call | runner-reach | signin | pairing | settings
	Level    Level     `json:"level"`
	Runner   string    `json:"runner,omitempty"`
	Job      string    `json:"job,omitempty"`
	Agent    string    `json:"agent,omitempty"`
	Sentence string    `json:"sentence"`
	Fields   []Field   `json:"fields,omitempty"`
	// Poll marks a successful periodic poll: hidden by default, kept in its own
	// small ring, and never written to the file.
	Poll bool `json:"poll,omitempty"`
}

// SourceControl is the Control Center's own source label.
const SourceControl = "control"

// RunnerSource labels an event that came about a runner. The name is remote
// text, so it is run through safetext (a runner name is a user-supplied string).
func RunnerSource(name string) string { return "runner:" + safetext.LogField(name) }

// The routes the web UI re-fetches on a repeating timer (its every()/setInterval
// loads). A successful poll of one of these is noise: tagged poll, hidden by
// default, and kept out of the file so it cannot push real events out or fill the
// disk. The list mirrors the timers in internal/control/web (pinned by
// TestCCPollRoutesAreTheTimers and TestNoUnclassifiedGETRoute): a new timer route
// must be added here or those tests fail.
var ccPollRoutes = map[string]bool{
	"GET /api/activity":                  true,
	"GET /api/jobs":                      true, // dashboard, runs, job page
	"GET /api/runners":                   true, // dashboard, runs, tools, runners list (?status=false is the same route)
	"GET /api/runners/{runner}":          true, // runners list per-runner refresh, runner detail
	"GET /api/runners/{runner}/settings": true, // runner detail
	"GET /api/schedules":                 true, // dashboard, schedules page
	"GET /api/approvals":                 true, // dashboard
	"GET /api/agents":                    true, // the sidebar's agent poll
	"GET /api/local":                     true, // runners list
	"GET /api/runner-version":            true, // runners list (the update hint)
	// The job page follows one job's record, conversation and console.
	"GET /api/runners/{runner}/jobs/{id}":         true,
	"GET /api/runners/{runner}/jobs/{id}/session": true,
	"GET /api/runners/{runner}/jobs/{id}/console": true,
}

var runnerPollRoutes = map[string]bool{
	"GET /v1/info": true, "GET /v1/jobs": true, "GET /v1/approvals": true,
	"GET /v1/jobs/{id}": true, "GET /v1/jobs/{id}/session": true,
}

// IsCCPoll reports whether a Control Center route PATTERN is a periodic poll.
// The pattern already carries the method (r.Pattern is e.g. "GET /api/jobs").
func IsCCPoll(route Route) bool { return ccPollRoutes[string(route)] }

// IsRunnerPoll reports whether a method + runner route is a periodic poll.
// The method matters: GET /v1/jobs is the dashboard's poll, POST /v1/jobs
// is a submitted run and always a real event.
func IsRunnerPoll(method string, route Route) bool {
	return runnerPollRoutes[method+" "+string(route)]
}

// RequestEvent is one Control Center API request: method (already folded by
// Method), the route PATTERN (never the raw path), status, duration and who made
// it. poll says whether this is a successful periodic poll.
func RequestEvent(method string, route Route, status int, dur time.Duration, who string, poll bool) Event {
	ms := dur.Milliseconds()
	sent := "CC: " + method + " " + string(route) + ", " + strconv.Itoa(status) + " in " + strconv.FormatInt(ms, 10) + " ms"
	lvl := Info
	if status >= 500 {
		lvl = Error
	} else if status >= 400 {
		lvl = Warn
	}
	return Event{
		Source:   SourceControl,
		Kind:     "request",
		Level:    lvl,
		Sentence: sent,
		Fields: []Field{
			{"method", method}, {"route", string(route)}, {"status", strconv.Itoa(status)},
			{"ms", strconv.FormatInt(ms, 10)}, {"who", safetext.LogField(who)},
		},
		Poll: poll,
	}
}

// RunnerCallEvent is one call the Control Center made to a runner. On success it
// says the route, status and duration; a failure carries only the status and the
// error kind, never the runner's error text.
func RunnerCallEvent(runner, method string, route Route, status int, dur time.Duration, kind ErrKind, poll bool) Event {
	name := safetext.LogField(runner)
	ms := dur.Milliseconds()
	sent := "CC → runner " + name + ": " + method + " " + string(route) + ", " + strconv.Itoa(status) + " in " + strconv.FormatInt(ms, 10) + " ms"
	lvl := Info
	fields := []Field{{"runner", name}, {"route", string(route)}, {"method", method}, {"status", strconv.Itoa(status)}, {"ms", strconv.FormatInt(ms, 10)}}
	if kind != "" {
		lvl = Error
		sent = "CC → runner " + name + ": " + method + " " + string(route) + " failed (" + string(kind) + ")"
		fields = append(fields, Field{"kind", string(kind)})
	}
	return Event{Source: RunnerSource(runner), Kind: "runner-call", Level: lvl, Runner: name, Sentence: sent, Fields: fields, Poll: poll}
}

// ReachEvent marks a runner becoming unreachable or reachable again. It is
// edge-triggered (one line on each transition), so a runner that stays down does
// not repeat every few seconds.
func ReachEvent(runner string, up bool, kind ErrKind) Event {
	name := safetext.LogField(runner)
	if up {
		return Event{Source: RunnerSource(runner), Kind: "runner-reach", Level: Info, Runner: name,
			Sentence: "Runner " + name + " is reachable again.", Fields: []Field{{"runner", name}, {"kind", "reached"}}}
	}
	sent := "Runner " + name + " could not be reached"
	if kind != "" {
		sent += " (" + string(kind) + ")"
	}
	return Event{Source: RunnerSource(runner), Kind: "runner-reach", Level: Error, Runner: name,
		Sentence: sent, Fields: []Field{{"runner", name}, {"kind", string(kind)}}}
}

// SignInEvent records a sign-in attempt by outcome only. The name or password
// typed is never stored.
func SignInEvent(success bool) Event {
	if success {
		return Event{Source: SourceControl, Kind: "signin", Level: Info, Sentence: "Someone signed in."}
	}
	return Event{Source: SourceControl, Kind: "signin", Level: Warn, Sentence: "A sign-in failed (wrong password)."}
}

// PairingEvent records that a device was paired or unpaired; name is safetext'd.
func PairingEvent(name string, paired bool) Event {
	n := safetext.LogField(name)
	verb := "unpaired from"
	if paired {
		verb = "paired to"
	}
	return Event{Source: SourceControl, Kind: "pairing", Level: Info,
		Sentence: "A device was " + verb + " this Control Center.", Fields: []Field{{"device", n}}}
}

// MCPEvent records that the MCP server ran or refused a tool call. who is
// "mcp". outcome is a closed set - "ran", "failed", "unknown"; only a tool
// name from our own table is stored, and for "unknown" (a name the client
// invented) nothing of that name is kept. Arguments are never recorded (they
// can hold a secret).
func MCPEvent(tool, outcome string) Event {
	// A tool name from our own table is "server.tool", but neutralise
	// anyway. For "unknown" the name came from the MCP client - free text -
	// and is never stored.
	if outcome == "unknown" {
		return Event{Source: SourceControl, Kind: "mcp", Level: Warn,
			Sentence: "MCP refused a call to an unknown tool.",
			Fields:   []Field{{"who", "mcp"}}}
	}
	t := safetext.LogField(tool)
	lvl := Info
	sent := "MCP ran tool " + t + "."
	if outcome == "failed" {
		lvl = Warn
		sent = "MCP tool " + t + " failed."
	}
	return Event{Source: SourceControl, Kind: "mcp", Level: lvl, Sentence: sent,
		Fields: []Field{{"who", "mcp"}, {"tool", t}}}
}

// AnonCut reports that an address was cut off from writing activity lines:
// its suppressed requests are counted, and the address stays quiet for an
// hour (the Control Center's anonLimiter). The ip is a netip-printed
// address, never header text.
func AnonCut(n int, ip string) Event {
	return Event{Source: SourceControl, Kind: "request", Level: Warn,
		Sentence: "Over " + strconv.Itoa(n) + " requests from " + safetext.LogField(ip) +
			" in a minute without a sign-in, they are only counted for the next hour.",
		Fields: []Field{
			{"who", "not signed in"}, {"ip", safetext.LogField(ip)}, {"count", strconv.Itoa(n)},
		}}
}

// AnonSummary reports anonymous requests that were not given their own
// line, so a flood cannot wash the log (the Control Center's anonLimiter).
// n is the count; with an ip it names one source, without it it is the
// minute's total. The ip is a netip-printed address, never header text.
func AnonSummary(n int, ip string) Event {
	sent := strconv.Itoa(n) + " requests from nobody signed in were not logged this minute."
	fields := []Field{{"who", "not signed in"}, {"count", strconv.Itoa(n)}}
	if ip != "" {
		sent = strconv.Itoa(n) + " requests from " + ip + " were not logged this minute."
		fields = append(fields, Field{"ip", safetext.LogField(ip)})
	}
	return Event{Source: SourceControl, Kind: "request", Level: Warn,
		Sentence: sent, Fields: fields}
}

// SettingsEvent records that the owner changed a Control Center setting. `what`
// is a closed Setting, so no value the owner typed can enter the line.
func SettingsEvent(what Setting) Event {
	w := string(what)
	return Event{Source: SourceControl, Kind: "settings", Level: Info,
		Sentence: "Settings changed: " + w + ".", Fields: []Field{{"what", w}}}
}
