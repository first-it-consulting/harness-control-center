package control

import (
	"net/http"
	"strconv"

	"github.com/first-it-consulting/harness-control-center/internal/activity"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
)

// reportRunnerCall turns one Control Center -> runner call into activity
// events (ADR-0034). Transport failures are edge-triggered: the first
// failure that cannot reach a runner is one line, and further ones while it
// stays down are quiet; the first call that gets through again is one line.
// A runner that answers with an error of its own (4xx/5xx) is reachable, so
// that call is a line of its own instead. A successful call that changes
// something is a line too; what only reads is routine and never in the file. Only the route pattern and the closed error kind are kept, never
// the runner's message.
func (s *Server) reportRunnerCall(c runnerd.RunnerCall) {
	if s.activity == nil || c.Runner == "" {
		return
	}
	kind := activity.ErrKind(c.Kind)
	if c.Kind == "canceled" {
		// The person left the page; the call was cancelled. That is no
		// outage and no reachability edge. A cancelled read says nothing;
		// a cancelled write has an unknown outcome - the runner may still
		// have done it - and that is one calm line.
		if m := activity.Method(c.Method); m != "GET" && m != "HEAD" {
			s.record(activity.CancelWriteEvent(c.Runner, m, activity.Route(c.Route)))
		}
		return
	}
	switch c.Kind {
	case "unreachable", "timeout":
		s.mu.Lock()
		wasUp, known := s.reach[c.Runner]
		s.reach[c.Runner] = false
		s.mu.Unlock()
		if !known || wasUp {
			s.record(activity.ReachEvent(c.Runner, false, kind))
		}
		// While a runner is down only polls stay quiet: a call somebody
		// made on purpose - a submit, a kill - gets its own line even
		// when it fails.
		if !activity.Routine(activity.Method(c.Method), activity.Route(c.Route)) {
			s.activity.Add(activity.RunnerCallEvent(c.Runner, activity.Method(c.Method),
				activity.Route(c.Route), 0, c.Dur, kind, false))
		}
		return
	case "":
		s.mu.Lock()
		wasUp, known := s.reach[c.Runner]
		s.reach[c.Runner] = true
		s.mu.Unlock()
		if known && !wasUp {
			s.record(activity.ReachEvent(c.Runner, true, ""))
			// Answers again: open the activity stream now, not on the
			// backoff timer.
			s.activityRunners.wake(c.Runner)
		}
		if c.Method == "POST" && c.Route == "/v1/jobs" && c.Status < 400 {
			// A run started through this Control Center: its "Started a
			// run:" line is already on the log, so the runner's own start
			// line stays quiet for a moment.
			s.activityRunners.noteSubmit(c.Runner)
		}
		routine := activity.Routine(activity.Method(c.Method), activity.Route(c.Route))
		s.activity.Add(activity.RunnerCallEvent(c.Runner, activity.Method(c.Method),
			activity.Route(c.Route), c.Status, c.Dur, "", routine))
	default:
		// The runner answered with an error: it is reachable, and this
		// call is the event. A read that it refuses on every beat of a
		// page is one line a minute.
		s.mu.Lock()
		wasUp, known := s.reach[c.Runner]
		s.reach[c.Runner] = true
		s.mu.Unlock()
		if known && !wasUp {
			s.record(activity.ReachEvent(c.Runner, true, ""))
		}
		reads := activity.Routine(activity.Method(c.Method), activity.Route(c.Route))
		// An older runner does not know every door: no news, on any beat.
		old := reads && (c.Status == http.StatusNotFound || c.Status == http.StatusNotImplemented)
		if reads && !old && !s.anon.first(c.Runner+" "+c.Method+" "+c.Route+" "+strconv.Itoa(c.Status)) {
			return
		}
		s.activity.Add(activity.RunnerCallEvent(c.Runner, activity.Method(c.Method),
			activity.Route(c.Route), c.Status, c.Dur, kind, old))
	}
}
