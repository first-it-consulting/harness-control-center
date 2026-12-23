package control

import (
	"github.com/first-it-consulting/harness-control-center/internal/activity"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
)

// reportRunnerCall turns one Control Center -> runner call into activity
// events (ADR-0034). Transport failures are edge-triggered: the first
// failure that cannot reach a runner is one line, and further ones while it
// stays down are quiet; the first call that gets through again is one line.
// A runner that answers with an error of its own (4xx/5xx) is reachable, so
// that call is a line of its own instead. A successful call is a line too -
// except the periodic poll routes, which land in the poll ring and never in
// the file. Only the route pattern and the closed error kind are kept, never
// the runner's message.
func (s *Server) reportRunnerCall(c runnerd.RunnerCall) {
	if s.activity == nil || c.Runner == "" {
		return
	}
	kind := activity.ErrKind(c.Kind)
	if c.Kind == "canceled" {
		// The person left the page; the call was cancelled. That is no
		// outage and no event: a runner is untouched by it.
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
		if !activity.IsRunnerPoll(activity.Method(c.Method), activity.Route(c.Route)) {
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
		}
		poll := activity.IsRunnerPoll(activity.Method(c.Method), activity.Route(c.Route))
		s.activity.Add(activity.RunnerCallEvent(c.Runner, activity.Method(c.Method),
			activity.Route(c.Route), c.Status, c.Dur, "", poll))
	default:
		// The runner answered with an error: it is reachable, and this
		// call is the event. Poll routes keep their answers out of the
		// file too, so a runner that refuses a poll cannot flood.
		s.mu.Lock()
		wasUp, known := s.reach[c.Runner]
		s.reach[c.Runner] = true
		s.mu.Unlock()
		if known && !wasUp {
			s.record(activity.ReachEvent(c.Runner, true, ""))
		}
		poll := activity.IsRunnerPoll(activity.Method(c.Method), activity.Route(c.Route))
		s.activity.Add(activity.RunnerCallEvent(c.Runner, activity.Method(c.Method),
			activity.Route(c.Route), c.Status, c.Dur, kind, poll))
	}
}
