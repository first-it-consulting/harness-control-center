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

// The routes the Control Center and its runners poll every few seconds. A
// successful poll of one of these is noise: it is tagged poll, hidden by default,
// and kept out of the file so it cannot push real events out or fill the disk.
var ccPollRoutes = map[string]bool{
	"GET /api/activity": true, "GET /api/jobs": true, "GET /api/runners": true,
	"GET /api/approvals": true, "GET /api/me": true, "GET /api/providers": true,
}

var runnerPollRoutes = map[string]bool{
	"/v1/info": true, "/v1/jobs": true, "/v1/approvals": true,
}

// IsCCPoll reports whether a Control Center route is a periodic poll.
func IsCCPoll(route string) bool { return ccPollRoutes[route] }

// IsRunnerPoll reports whether a runner route is a periodic poll.
func IsRunnerPoll(route string) bool { return runnerPollRoutes[route] }

// RequestEvent is one Control Center API request: method, the route PATTERN
// (never the raw path), status, duration and who made it. poll says whether this
// is a successful periodic poll.
func RequestEvent(method, route string, status int, dur time.Duration, who string, poll bool) Event {
	ms := dur.Milliseconds()
	sent := "CC: " + method + " " + route + ", " + strconv.Itoa(status) + " in " + strconv.FormatInt(ms, 10) + " ms"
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
			{"method", method}, {"route", route}, {"status", strconv.Itoa(status)},
			{"ms", strconv.FormatInt(ms, 10)}, {"who", safetext.LogField(who)},
		},
		Poll: poll,
	}
}

// RunnerCallEvent is one call the Control Center made to a runner. On success it
// says the route, status and duration; a failure carries only the status and the
// error kind, never the runner's error text.
func RunnerCallEvent(runner, route, method string, status int, dur time.Duration, kind ErrKind) Event {
	name := safetext.LogField(runner)
	ms := dur.Milliseconds()
	sent := "CC → runner " + name + ": " + method + " " + route + ", " + strconv.Itoa(status) + " in " + strconv.FormatInt(ms, 10) + " ms"
	lvl := Info
	fields := []Field{{"runner", name}, {"route", route}, {"method", method}, {"status", strconv.Itoa(status)}, {"ms", strconv.FormatInt(ms, 10)}}
	if kind != "" {
		lvl = Error
		sent = "CC → runner " + name + ": " + method + " " + route + " failed (" + string(kind) + ")"
		fields = append(fields, Field{"kind", string(kind)})
	}
	return Event{Source: RunnerSource(runner), Kind: "runner-call", Level: lvl, Runner: name, Sentence: sent, Fields: fields}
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

// SettingsEvent records that the owner changed Control Center settings.
func SettingsEvent(what string) Event {
	w := safetext.LogField(what)
	return Event{Source: SourceControl, Kind: "settings", Level: Info,
		Sentence: "Settings changed: " + w + ".", Fields: []Field{{"what", w}}}
}
