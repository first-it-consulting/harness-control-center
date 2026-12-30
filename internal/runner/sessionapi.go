package runner

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A live session's conversation reaches the guest through the egress
// proxy, the way the subagent and MCP APIs do (ADR-0011, ADR-0022): no new
// device or port into the VM, the proxy stays the VM's only way out, and
// the same works on Firecracker and on vz.
//
//	POST /hcc/v1/session/events  the guest pushes Claude Code's output lines
//	GET  /hcc/v1/session/inbox   the guest pulls messages (long poll)
const (
	maxSessionBody = 1 << 20 // one batch of stream lines
	maxInboxWait   = 60 * time.Second
	defInboxWait   = 25 * time.Second
)

var (
	// ErrNotSession means the job was not started from a session harness.
	ErrNotSession = errors.New("runner: the job is not a live session")
	// ErrNotLive means the job has ended, so nothing can be sent to it.
	ErrNotLive = errors.New("runner: the job has ended")
)

type sessionAPI struct {
	r *Runner
	j *job // set under r.mu before the guest exists
}

func (a *sessionAPI) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if a.job() == nil {
		apiError(w, http.StatusServiceUnavailable, errors.New("the job is not ready"))
		return
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /hcc/v1/session/events", a.events)
	mux.HandleFunc("GET /hcc/v1/session/inbox", a.inbox)
	mux.ServeHTTP(w, req)
}

func (a *sessionAPI) job() *job {
	a.r.mu.Lock()
	defer a.r.mu.Unlock()
	return a.j
}

// events takes newline-separated stream-json lines. A line the parser
// cannot read is counted and reported once as a notice: the session must
// survive an agent that prints something unexpected, but losing output in
// silence is not acceptable either.
func (a *sessionAPI) events(w http.ResponseWriter, req *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxSessionBody))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			apiError(w, http.StatusRequestEntityTooLarge, errors.New("session: batch too large (at most 1 MiB)"))
			return
		}
		// Everything else - a client that dropped mid-batch first - is a
		// broken request, not a big one.
		apiError(w, http.StatusBadRequest, errors.New("session: could not read the batch"))
		return
	}
	var (
		evs      []SessionEvent
		bad      int
		think    int
		thinking bool
	)
	for _, line := range bytes.Split(body, []byte("\n")) {
		if line = bytes.TrimSpace(line); len(line) == 0 {
			continue
		}
		got, err := ParseClaudeLine(line)
		if err != nil {
			bad++
			continue
		}
		evs = append(evs, got...)
		// The reasoning estimate rides along: it is a figure for the page's
		// working row, not a conversation event, so it never joins evs.
		if n, ok := ParseThinking(line); ok {
			think = n
			thinking = true
		}
	}
	a.r.recordSessionEvents(a.j.ID, evs, bad)
	if thinking {
		a.r.recordThinking(a.j.ID, think)
	}
	w.WriteHeader(http.StatusNoContent)
}

// inbox hands the guest the messages people wrote, and tells it when the
// session should end. It waits up to ?wait seconds for something to appear
// so the guest does not have to poll hot.
func (a *sessionAPI) inbox(w http.ResponseWriter, req *http.Request) {
	j := a.j
	wait := inboxWait(req.URL.Query().Get("wait"))
	deadline := time.Now().Add(wait)
	for {
		msgs, end := a.r.takeInbox(j.ID)
		switch {
		case end:
			writeJSON(w, http.StatusOK, map[string]bool{"end": true})
			return
		case len(msgs) > 0:
			writeJSON(w, http.StatusOK, map[string][]string{"messages": msgs})
			return
		}
		left := time.Until(deadline)
		if left <= 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		select {
		case <-j.notify:
		case <-j.ctx.Done(): // the job is ending; stop holding the request
			w.WriteHeader(http.StatusNoContent)
			return
		case <-time.After(left):
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
}

func inboxWait(s string) time.Duration {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return defInboxWait
	}
	if time.Duration(n)*time.Second > maxInboxWait {
		return maxInboxWait
	}
	return time.Duration(n) * time.Second
}

// recordSessionEvents stores what the agent produced and, at the end of a
// turn, moves the job to waiting and starts its idle timer.
func (r *Runner) recordSessionEvents(id string, evs []SessionEvent, bad int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j := r.jobs[id]
	if j == nil || j.session == nil {
		return
	}
	if bad > 0 {
		word := "line"
		if bad != 1 {
			word = "lines"
		}
		if last := j.session.append(SessionEvent{Kind: EventNotice, Author: AuthorSystem,
			Text: strconv.Itoa(bad) + " unread " + word + " from the agent"}); !last.IsZero() {
			j.LastEvent = last
		}
	}
	turnEnd := false
	for _, e := range evs {
		if e.Kind == EventTurnEnd {
			turnEnd = true
		}
	}
	if last := j.session.append(evs...); !last.IsZero() {
		j.LastEvent = last
	}
	if turnEnd {
		// The turn's reasoning is over with the turn: the next turn starts
		// its own estimate, and the page must not wear a stale one.
		j.Thinking = nil
		r.transitionLocked(j, StateWaiting, "its turn is over, waiting for a message")
		// Only a job that is really waiting has something to time out:
		// events can arrive after it ended (the relay flushes its last
		// batch during shutdown), and the transition above is then a
		// no-op.
		if j.State == StateWaiting {
			r.armIdleLocked(j)
		}
	}
}

// recordThinking notes the reasoning estimate a running turn reported, so
// the page's working row can show a model that is thinking instead of a
// conversation that says nothing. The first estimate of a turn also starts
// its clock: two minutes of thinking without a word is when the page begins
// to warn that the model may be stuck in its reasoning.
func (r *Runner) recordThinking(id string, tokens int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j := r.jobs[id]
	if j == nil || j.session == nil {
		return
	}
	now := time.Now()
	if j.Thinking == nil {
		j.Thinking = &Thinking{Tokens: tokens, At: now, Since: now}
		return
	}
	j.Thinking.Tokens = tokens
	j.Thinking.At = now
}

// armIdleLocked starts (or restarts) the timer that ends a session nobody
// writes to. Ending means the guest is told to close the agent's stdin:
// init then collects results and the job ends as it always has.
func (r *Runner) armIdleLocked(j *job) {
	r.stopIdleLocked(j)
	idle := r.cfg.sessionIdle
	if idle <= 0 && j.harness != nil && j.harness.Spec.Session != nil {
		idle = j.harness.Spec.Session.IdleTimeout.Duration
	}
	if idle <= 0 {
		return
	}
	id := j.ID
	j.idleTimer = time.AfterFunc(idle, func() { r.endSession(id) })
}

func (r *Runner) stopIdleLocked(j *job) {
	if j.idleTimer != nil {
		j.idleTimer.Stop()
		j.idleTimer = nil
	}
}

// takeInbox returns the messages waiting for the guest, or says the session
// should end. Delivering anything wakes the job: it is working again.
func (r *Runner) takeInbox(id string) (msgs []string, end bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j := r.jobs[id]
	if j == nil || j.session == nil {
		return nil, true
	}
	if j.sessEnd {
		return nil, true
	}
	if len(j.inbox) == 0 {
		return nil, false
	}
	msgs, j.inbox = j.inbox, nil
	r.stopIdleLocked(j)
	r.transitionLocked(j, StateRunning, "a message arrived")
	return msgs, false
}

// endSession marks a session as ending and wakes whoever is long-polling.
func (r *Runner) endSession(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j := r.jobs[id]
	if j == nil || j.session == nil {
		return
	}
	j.sessEnd = true
	r.stopIdleLocked(j)
	notifySession(j)
}

func notifySession(j *job) {
	if j.notify == nil {
		return
	}
	select {
	case j.notify <- struct{}{}:
	default: // a signal is already pending; one is enough
	}
}

// SessionEvents returns the session's events after the given sequence
// number. It also works after the job ended: the conversation is what
// people came back to read.
func (r *Runner) SessionEvents(id string, after int64) ([]SessionEvent, error) {
	r.mu.Lock()
	j := r.jobs[id]
	if j == nil {
		r.mu.Unlock()
		return nil, ErrNotFound
	}
	log, stored := j.session, j.stored
	r.mu.Unlock()
	switch {
	case log != nil:
		return log.since(after), nil
	case !stored:
		return nil, ErrNotSession
	}
	// Read without the runner's lock: this one is on the disk.
	evs, err := readStoredSession(r.cfg.SessionStore, id)
	if err != nil {
		return nil, fmt.Errorf("runner: the stored conversation cannot be read: %w", err)
	}
	return slices.DeleteFunc(evs, func(e SessionEvent) bool { return e.Seq <= after }), nil
}

// SendMessage records a message from a person (or, later, a supervisor) and
// queues it for the guest. It is stored whether or not the agent is
// mid-turn: a message written during a turn is delivered at the next inbox
// poll rather than dropped.
func (r *Runner) SendMessage(id, author, text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("runner: the message is empty")
	}
	if len(text) > MaxMessageBytes {
		return errors.New("runner: the message is longer than 16 KiB")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	j := r.jobs[id]
	if j == nil {
		return ErrNotFound
	}
	if j.session == nil && !j.stored {
		return ErrNotSession
	}
	if j.State.Terminal() {
		return ErrNotLive
	}
	j.LastEvent = j.session.append(SessionEvent{Kind: EventMessage, Author: author, Text: text})
	j.inbox = append(j.inbox, text)
	notifySession(j)
	return nil
}

// EndSession ends a live session: the guest is told at its next inbox poll,
// closes the agent, and the job finishes with its results.
func (r *Runner) EndSession(id string) error {
	r.mu.Lock()
	j := r.jobs[id]
	switch {
	case j == nil:
		r.mu.Unlock()
		return ErrNotFound
	case j.session == nil && !j.stored:
		r.mu.Unlock()
		return ErrNotSession
	case j.State.Terminal():
		r.mu.Unlock()
		return ErrNotLive
	}
	r.mu.Unlock()
	r.endSession(id)
	return nil
}
