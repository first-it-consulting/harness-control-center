package control

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/activity"
)

const phase3Job = "job-0123456789abcdef"

func phase3Server(t *testing.T) (*Server, *activity.Stream, *runnerEvents) {
	t.Helper()
	st := stream(t)
	re := &runnerEvents{rings: map[string][]activity.Event{}}
	return &Server{activity: st, activityRunners: re}, st, re
}

func phase3ControlEvent(st *activity.Stream, ev activity.Event) {
	st.Add(ev)
}

func phase3RunnerEvent(st *activity.Stream, re *runnerEvents, name string, ev activity.Event) {
	st.StampOnly(func(seq uint64) {
		ev.Seq = seq
		re.mu.Lock()
		re.rings[name] = ringPush(re.rings[name], ev)
		re.mu.Unlock()
	})
}

func phase3Feed(t *testing.T, s *Server, query url.Values) (int, []activity.Event, bool) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/activity?"+query.Encode(), nil)
	rec := httptest.NewRecorder()
	s.activityFeed(rec, req)
	var body struct {
		Events  []activity.Event `json:"events"`
		Missing bool             `json:"missing"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode activity response: %v", err)
	}
	return rec.Code, body.Events, body.Missing
}

func TestActivityFeedRunFilterIncludesBothSourcesBeforeLimit(t *testing.T) {
	s, st, re := phase3Server(t)
	at := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	phase3ControlEvent(st, activity.Event{Time: at, Source: "control", Kind: "request", Job: phase3Job, Runner: "mac", Sentence: "control center match"})
	phase3ControlEvent(st, activity.Event{Time: at, Source: "control", Kind: "request", Job: "job-1111111111111111", Runner: "mac", Sentence: "other job"})
	phase3RunnerEvent(st, re, "mac", activity.Event{Time: at, Source: "runner:mac", Kind: "job-state", Job: phase3Job, Runner: "mac", Sentence: "runner match"})
	phase3RunnerEvent(st, re, "other", activity.Event{Time: at, Source: "runner:other", Kind: "job-state", Job: phase3Job, Runner: "other", Sentence: "other runner"})

	code, events, _ := phase3Feed(t, s, url.Values{
		"job": {phase3Job}, "runner": {"mac"}, "limit": {"2"},
	})
	if code != http.StatusOK {
		t.Fatalf("activity feed: %d", code)
	}
	if len(events) != 2 {
		t.Fatalf("got %d events, want the two matching events: %+v", len(events), events)
	}
	if events[0].Sentence != "control center match" || events[1].Sentence != "runner match" {
		t.Errorf("filter was applied after the limit or omitted a source: %+v", events)
	}
}

func TestActivityFeedRunFilterValidatesGrammar(t *testing.T) {
	s, _, _ := phase3Server(t)
	for _, query := range []url.Values{
		{"job": {"not-a-job"}, "runner": {"mac"}},
		{"job": {phase3Job}, "runner": {"NOT-A-RUNNER"}},
		{"job": {phase3Job}},
	} {
		code, _, _ := phase3Feed(t, s, query)
		if code != http.StatusBadRequest {
			t.Errorf("query %v: got %d, want 400", query, code)
		}
	}
}

func TestActivityFeedRunRetentionWithEvents(t *testing.T) {
	for _, runner := range []bool{false, true} {
		t.Run(map[bool]string{false: "control", true: "runner"}[runner], func(t *testing.T) {
			s, st, re := phase3Server(t)
			at := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
			ev := activity.Event{Time: at, Source: "control", Kind: "request", Job: phase3Job, Runner: "mac", Sentence: "retained run event"}
			if runner {
				ev.Source = "runner:mac"
				ev.Kind = "job-state"
				phase3RunnerEvent(st, re, "mac", ev)
			} else {
				phase3FillControl(st, at)
				phase3ControlEvent(st, ev)
			}
			code, events, missing := phase3Feed(t, s, url.Values{
				"job": {phase3Job}, "runner": {"mac"}, "start": {"2026-12-22T00:00:00Z"},
			})
			if code != http.StatusOK {
				t.Fatalf("activity feed: %d", code)
			}
			if len(events) != 1 {
				t.Fatalf("got %d events, want the retained event: %+v", len(events), events)
			}
			if !missing {
				t.Error("a non-empty run with a newer retention boundary did not report earlier activity as missing")
			}
			// A later empty poll must retain the same known boundary signal;
			// the browser still holds the event from the first answer.
			code, events, missing = phase3Feed(t, s, url.Values{
				"job": {phase3Job}, "runner": {"mac"}, "start": {"2026-12-22T00:00:00Z"},
				"after": {strconv.FormatUint(events[0].Seq, 10)},
			})
			if code != http.StatusOK || len(events) != 0 {
				t.Fatalf("incremental feed: code=%d events=%+v", code, events)
			}
			if !missing {
				t.Error("an incremental empty answer lost the known partial-retention signal")
			}
		})
	}
}

func TestActivityFeedRunRetentionOnlyWhenKnown(t *testing.T) {
	at := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name    string
		runner  bool
		start   string
		missing bool
	}{
		{name: "control ring older than run", start: "2026-12-22T00:00:00Z", missing: true},
		{name: "control ring that dropped nothing", start: "2026-12-22T00:00:00Z", missing: false},
		{name: "control ring younger than run", start: "2026-12-24T00:00:00Z", missing: false},
		{name: "runner ring older than run", runner: true, start: "2026-12-22T00:00:00Z", missing: true},
		{name: "empty ring is not evidence", start: "2026-12-22T00:00:00Z", missing: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, st, re := phase3Server(t)
			if test.name != "empty ring is not evidence" {
				if test.runner {
					phase3RunnerEvent(st, re, "mac", activity.Event{Time: at, Source: "runner:mac", Kind: "job-state", Job: "job-1111111111111111", Runner: "mac"})
				} else {
					if test.name != "control ring that dropped nothing" {
						phase3FillControl(st, at)
					}
					phase3ControlEvent(st, activity.Event{Time: at, Source: "control", Kind: "request", Job: "job-1111111111111111", Runner: "mac"})
				}
			}
			code, events, missing := phase3Feed(t, s, url.Values{
				"job": {phase3Job}, "runner": {"mac"}, "start": {test.start},
			})
			if code != http.StatusOK {
				t.Fatalf("activity feed: %d", code)
			}
			if len(events) != 0 {
				t.Fatalf("the unrelated event matched the run: %+v", events)
			}
			if missing != test.missing {
				t.Errorf("missing = %v, want %v", missing, test.missing)
			}
		})
	}
}

// phase3FillControl fills the Control Center's ring, so older events left it.
func phase3FillControl(st *activity.Stream, at time.Time) {
	for range activity.RealRingCap {
		phase3ControlEvent(st, activity.Event{Time: at, Source: "control", Kind: "request"})
	}
}

// Whether something is lost is what the ring dropped, not who its oldest
// event belongs to.
func TestActivityFeedRunRetentionKnowsWhatWasDropped(t *testing.T) {
	start := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	own := activity.Event{Time: start.Add(5 * time.Second), Source: "runner:mac", Kind: "job-state", Job: phase3Job, Runner: "mac"}
	other := own
	other.Job, other.Time = "job-1111111111111111", start.Add(time.Second)
	for name, test := range map[string]struct {
		events  []activity.Event
		repeat  int
		missing bool
	}{
		"another run's event is the oldest": {[]activity.Event{other, own}, 1, false},
		"a busy run wrapped the ring":       {[]activity.Event{own}, runRingCap + 5, true},
	} {
		t.Run(name, func(t *testing.T) {
			s, st, re := phase3Server(t)
			for range test.repeat {
				for _, ev := range test.events {
					phase3RunnerEvent(st, re, "mac", ev)
				}
			}
			_, _, missing := phase3Feed(t, s, url.Values{"job": {phase3Job}, "runner": {"mac"}, "start": {start.Format(time.RFC3339)}})
			if missing != test.missing {
				t.Errorf("missing = %v, want %v", missing, test.missing)
			}
		})
	}
}

// The first run on a new runner: the ring begins with the run itself, a
// moment after its start, and nothing of it is gone.
func TestActivityFeedFirstRunOfARunnerIsWhole(t *testing.T) {
	s, st, re := phase3Server(t)
	at := time.Date(2026, 12, 23, 12, 0, 6, 0, time.UTC)
	phase3RunnerEvent(st, re, "mac", activity.Event{Time: at, Source: "runner:mac", Kind: "job-state", Job: phase3Job, Runner: "mac"})
	code, events, missing := phase3Feed(t, s, url.Values{
		"job": {phase3Job}, "runner": {"mac"}, "start": {"2026-12-23T12:00:00Z"},
	})
	if code != http.StatusOK || len(events) != 1 {
		t.Fatalf("activity feed: code=%d events=%+v", code, events)
	}
	if missing {
		t.Error("the first run on a runner is said to have lost activity")
	}
}
