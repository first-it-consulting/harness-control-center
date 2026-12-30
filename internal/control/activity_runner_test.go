package control

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
)

// A runner that cannot be reached is one line down and one line up, not one
// line per call; a runner that answers with an error of its own is a line
// for that call; a successful poll stays out of the default view; and the
// job id never appears - only the route pattern.
func TestRunnerCallEvents(t *testing.T) {
	ts := newTestServer(t)
	s := ts.s
	call := func(method, kind, route string, status int) {
		s.reportRunnerCall(runnerd.RunnerCall{
			Runner: "qa", Method: method, Route: route, Status: status, Kind: kind,
		})
	}
	call("POST", "", "/v1/jobs", 200)                    // a submitted run: a line
	call("GET", "unreachable", "/v1/info", 0)            // down: one line
	call("GET", "unreachable", "/v1/jobs", 0)            // still down: a poll, quiet
	call("GET", "timeout", "/v1/info", 0)                // still down: a poll, quiet
	call("GET", "canceled", "/v1/info", 0)               // the person left: no line, no edge
	call("POST", "unreachable", "/v1/jobs", 0)           // down, but a call on purpose: its own line
	call("GET", "", "/v1/info", 200)                     // reachable again: one line; the call is a poll
	call("POST", "refused", "/v1/jobs/{id}/cancel", 404) // answers with an error: a line
	call("GET", "", "/v1/jobs", 200)                     // a poll: hidden by default

	var down, up, calls int
	var refusedLine bool
	for _, e := range s.activity.Snapshot(0, false, 0) {
		switch e.Kind {
		case "runner-reach":
			if strings.Contains(e.Sentence, "does not answer") {
				down++
			} else {
				up++
			}
		case "runner-call":
			calls++
			b, err := json.Marshal(e)
			if err != nil {
				t.Fatal(err)
			}
			if fieldOf(e, "kind") == "refused" {
				refusedLine = true
			}
			if strings.Contains(string(b), "job-does-not-exist") {
				t.Errorf("a real id reached the log: %s", b)
			}
		}
	}
	if down != 1 {
		t.Errorf("down lines = %d, want 1", down)
	}
	if up != 1 {
		t.Errorf("up lines = %d, want 1", up)
	}
	if calls != 3 {
		t.Errorf("call lines = %d, want 3 (the submit, the failed POST, the 404)", calls)
	}
	if !refusedLine {
		t.Error("the 404 call is not recorded as refused")
	}
	// The poll is there for anyone who asks for everything, marked as a
	// poll, and it is not in the default view.
	var polls int
	for _, e := range s.activity.Snapshot(0, true, 0) {
		if e.Poll && e.Kind == "runner-call" {
			polls++
		}
	}
	if polls != 2 {
		t.Errorf("poll ring holds %d, want 2 (the two successful GETs)", polls)
	}
	if down != 1 || up != 1 {
		t.Errorf("a cancelled call must not move reachability: down=%d up=%d", down, up)
	}
	// A read an older runner does not know (501) is no event. One that fails
	// is, once a minute however often a page asks.
	s.reportRunnerCall(runnerd.RunnerCall{Runner: "qa", Method: "GET",
		Route: "/v1/approvals", Status: 501, Kind: "http-5xx"})
	for _, e := range s.activity.Snapshot(0, false, 0) {
		if strings.Contains(e.Sentence, "/v1/approvals") {
			t.Error("a read an older runner does not know was written into the default view")
		}
	}
	for range 30 {
		s.reportRunnerCall(runnerd.RunnerCall{Runner: "qa", Method: "GET", Route: "/v1/schedules", Status: 500, Kind: "http-5xx"})
	}
	n := 0
	for _, e := range s.activity.Snapshot(0, true, 0) {
		if e.Sentence == "Asked qa to read /v1/schedules: failed, it had an error." {
			n++
		}
	}
	if n != 1 {
		t.Errorf("a read that fails on every beat is there %d times, want 1", n)
	}
}

// A cancelled read is silent; a cancelled write says the outcome is unknown.
func TestCanceledWritesAreHonest(t *testing.T) {
	ts := newTestServer(t)
	s := ts.s
	s.reportRunnerCall(runnerd.RunnerCall{Runner: "qa", Method: "GET", Route: "/v1/jobs/{id}", Kind: "canceled"})
	for _, e := range s.activity.Snapshot(0, true, 0) {
		if e.Kind == "runner-call" {
			t.Errorf("a cancelled read wrote a line: %s", e.Sentence)
		}
	}
	s.reportRunnerCall(runnerd.RunnerCall{Runner: "qa", Method: "POST", Route: "/v1/jobs/{id}/cancel", Kind: "canceled"})
	var info bool
	for _, e := range s.activity.Snapshot(0, true, 0) {
		if e.Kind == "runner-call" && e.Level == "info" &&
			strings.Contains(e.Sentence, "cancelled before it answered; it may still have done it") {
			info = true
		}
	}
	if !info {
		t.Error("the cancelled write is not recorded")
	}
}
