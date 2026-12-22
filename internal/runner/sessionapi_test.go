package runner

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
)

const sessionDoc = `  model: {name: m, endpoint: 'https://api.anthropic.com'}
  permissions: {network: {egress: [{host: api.anthropic.com}]}}
  session: {idleTimeout: 5m}
`

const resultLine = `{"type":"result","subtype":"success"}` + "\n"

// captureEgress stands in for the egress proxy and keeps the local API the
// runner mounted for the job, which is what the guest talks to.
type captureEgress struct {
	mu    sync.Mutex
	local http.Handler
}

func (c *captureEgress) factory(ej EgressJob) (sandbox.Proxy, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.local = ej.Local
	return nopProxy{}, nil
}

func (c *captureEgress) handler(t *testing.T) http.Handler {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.local == nil {
		t.Fatal("the runner mounted no local API for this job")
	}
	return c.local
}

// sessionRunner builds a runner whose jobs stay running (the fake provider
// blocks) and whose guest API can be driven over HTTP. idle overrides the
// harness's idle timeout for the idle-end test; 0 keeps the harness's.
func sessionRunner(t *testing.T, idle time.Duration) (*Runner, *captureEgress, *fakeProvider) {
	t.Helper()
	p := newFakeProvider()
	p.block = true
	eg := &captureEgress{}
	r, err := New(Config{Provider: p, Images: []string{"base", "claude-code"}, MaxConcurrent: 4,
		Egress: eg.factory, sessionIdle: idle})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		close(p.release)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	return r, eg, p
}

// postEvents posts stream lines the way the guest relay does; every test
// posts to the same address the relay uses.
func postEvents(t *testing.T, h http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/hcc/v1/session/events", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// getInbox long-polls the inbox the way the guest relay does.
func getInbox(t *testing.T, h http.Handler) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/hcc/v1/session/inbox?wait=1", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// startSession submits a session harness and waits until it runs.
func startSession(t *testing.T, r *Runner) string {
	t.Helper()
	id, err := r.Submit(harness(t, sessionDoc))
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	waitState(t, r, id, StateRunning)
	return id
}

// jobOf reaches the runner's internal job, to check what the API must not
// leak into the public Job snapshot (the idle timer).
func jobOf(t *testing.T, r *Runner, id string) *job {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	j := r.jobs[id]
	if j == nil {
		t.Fatalf("job %s is gone", id)
	}
	return j
}

func findEvent(evs []SessionEvent, kind, author, text string) bool {
	for _, e := range evs {
		if e.Kind == kind && e.Author == author && e.Text == text {
			return true
		}
	}
	return false
}

func TestSessionTaskTellsTheGuest(t *testing.T) {
	r, _, p := sessionRunner(t, 0)
	startSession(t, r)
	specs := p.startedSpecs()
	if len(specs) == 0 {
		t.Fatal("the provider never saw a spec")
	}
	var task struct {
		Session bool `json:"session"`
	}
	if err := json.Unmarshal(specs[0].Task, &task); err != nil {
		t.Fatalf("task JSON: %v", err)
	}
	if !task.Session {
		t.Errorf("task JSON has no session flag, so init would run the agent unattended: %s", specs[0].Task)
	}
}

func TestSessionTurnAndMessage(t *testing.T) {
	r, eg, _ := sessionRunner(t, 0)
	id := startSession(t, r)
	h := eg.handler(t)

	if rec := postEvents(t, h, resultLine); rec.Code != http.StatusNoContent {
		t.Fatalf("POST events = %d, want 204 (%s)", rec.Code, rec.Body.String())
	}
	waitState(t, r, id, StateWaiting)

	if err := r.SendMessage(id, "user", "hi"); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	evs, err := r.SessionEvents(id, 0)
	if err != nil {
		t.Fatalf("SessionEvents: %v", err)
	}
	if !findEvent(evs, EventMessage, "user", "hi") {
		t.Errorf("the message is not in the events: %+v", evs)
	}

	rec := getInbox(t, h)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET inbox = %d (%s), want 200", rec.Code, rec.Body.String())
	}
	var out struct {
		Messages []string `json:"messages"`
		End      bool     `json:"end"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("inbox body %q: %v", rec.Body.String(), err)
	}
	if out.End || len(out.Messages) != 1 || out.Messages[0] != "hi" {
		t.Errorf("inbox = %+v, want the one message", out)
	}
	waitState(t, r, id, StateRunning)

	// The same message must not be delivered twice.
	if rec := getInbox(t, h); rec.Code != http.StatusNoContent {
		t.Errorf("second inbox = %d (%s), want 204 (nothing left to deliver)", rec.Code, rec.Body.String())
	}
}

// Review focus 5: a message written while the agent is mid-turn is queued,
// not dropped, and the inbox gives both in order.
func TestSessionMessageWhileRunning(t *testing.T) {
	r, eg, _ := sessionRunner(t, 0)
	id := startSession(t, r)
	h := eg.handler(t)

	for _, msg := range []string{"first", "second"} {
		if err := r.SendMessage(id, "user", msg); err != nil {
			t.Fatalf("SendMessage(%q): %v", msg, err)
		}
	}
	rec := getInbox(t, h)
	var out struct {
		Messages []string `json:"messages"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("inbox body %q: %v", rec.Body.String(), err)
	}
	if len(out.Messages) != 2 || out.Messages[0] != "first" || out.Messages[1] != "second" {
		t.Errorf("inbox = %v, want first then second", out.Messages)
	}
}

func TestSessionIdleEnds(t *testing.T) {
	r, eg, _ := sessionRunner(t, 50*time.Millisecond)
	id := startSession(t, r)
	h := eg.handler(t)

	postEvents(t, h, resultLine)
	waitState(t, r, id, StateWaiting)

	deadline := time.Now().Add(2 * time.Second)
	for {
		rec := getInbox(t, h)
		if rec.Code == http.StatusOK && strings.Contains(rec.Body.String(), `"end":true`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the idle timeout never ended the session (last inbox %d %s)", rec.Code, rec.Body.String())
		}
	}
	// The job itself still ends the normal way: the relay closes the
	// agent's stdin and init reports the result.
	if j, ok := r.Get(id); !ok || j.State != StateWaiting {
		t.Errorf("job state = %+v, want still waiting until the guest finishes", j)
	}
}

func TestSessionEndSession(t *testing.T) {
	r, eg, _ := sessionRunner(t, time.Hour)
	id := startSession(t, r)
	h := eg.handler(t)

	postEvents(t, h, resultLine)
	waitState(t, r, id, StateWaiting)
	if err := r.EndSession(id); err != nil {
		t.Fatalf("EndSession: %v", err)
	}
	rec := getInbox(t, h)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"end":true`) {
		t.Errorf("inbox after EndSession = %d %q, want {\"end\":true}", rec.Code, rec.Body.String())
	}
}

// TestStatusCountsWaitingSessions pins the waiting count: a session that
// waits for a person holds its slot, and the status has to say how many of
// the running jobs are those, so the UI can explain a full runner instead
// of leaving a person looking for a run that is not there.
func TestStatusCountsWaitingSessions(t *testing.T) {
	r, eg, _ := sessionRunner(t, time.Hour)
	a := startSession(t, r)
	postEvents(t, eg.handler(t), resultLine)
	waitState(t, r, a, StateWaiting)
	if got := r.Status(); got.Waiting != 1 || got.Running != 1 {
		t.Errorf("status with one open session: waiting %d running %d, want 1 and 1", got.Waiting, got.Running)
	}
	b := startSession(t, r)
	postEvents(t, eg.handler(t), resultLine)
	waitState(t, r, b, StateWaiting)
	if got := r.Status(); got.Waiting != 2 || got.Running != 2 {
		t.Errorf("status with two open sessions: waiting %d running %d, want 2 and 2", got.Waiting, got.Running)
	}
}

// Review focus 4: cancelling a waiting session stops its idle timer and
// leaves nothing behind.
func TestSessionCancelWhileWaiting(t *testing.T) {
	r, eg, _ := sessionRunner(t, time.Hour)
	id := startSession(t, r)
	h := eg.handler(t)

	postEvents(t, h, resultLine)
	waitState(t, r, id, StateWaiting)
	if j := jobOf(t, r, id); j.idleTimer == nil {
		t.Fatal("a waiting session must have an idle timer")
	}

	before := runtime.NumGoroutine()
	if err := r.Cancel(id); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	waitState(t, r, id, StateCancelled)
	// The timer must be gone, not merely still armed: an armed timer that
	// nobody stopped would fire an hour later and end a job that is already
	// over. Stop() would answer true for it, so ask for the field.
	if j := jobOf(t, r, id); j.idleTimer != nil {
		t.Error("a cancelled session still has an idle timer")
	}
	// Give a leaked goroutine a chance to show up.
	time.Sleep(50 * time.Millisecond)
	if after := runtime.NumGoroutine(); after > before {
		t.Errorf("goroutines went from %d to %d", before, after)
	}
	// A cancelled session takes no messages.
	if err := r.SendMessage(id, "user", "too late"); !errors.Is(err, ErrNotLive) {
		t.Errorf("SendMessage to a cancelled job = %v, want ErrNotLive", err)
	}
}

// Review focus 3: clear errors, not a silent drop.
func TestSessionErrors(t *testing.T) {
	r, _, _ := sessionRunner(t, 0)
	plain, err := r.Submit(harness(t, "  permissions: {network: {egress: [{host: gitlab.com}]}}\n"))
	if err != nil {
		t.Fatalf("Submit a plain harness: %v", err)
	}
	if err := r.SendMessage(plain, "user", "hi"); !errors.Is(err, ErrNotSession) {
		t.Errorf("SendMessage to a non-session job = %v, want ErrNotSession", err)
	}
	if _, err := r.SessionEvents(plain, 0); !errors.Is(err, ErrNotSession) {
		t.Errorf("SessionEvents of a non-session job = %v, want ErrNotSession", err)
	}
	if err := r.EndSession(plain); !errors.Is(err, ErrNotSession) {
		t.Errorf("EndSession of a non-session job = %v, want ErrNotSession", err)
	}
	if err := r.SendMessage("job-unknown", "user", "hi"); err == nil {
		t.Error("SendMessage to an unknown job = nil, want an error")
	}

	sid := startSession(t, r)
	if err := r.SendMessage(sid, "user", strings.Repeat("x", MaxMessageBytes+1)); err == nil ||
		!strings.Contains(err.Error(), "16 KiB") {
		t.Errorf("an over-long message = %v, want an error naming the 16 KiB limit", err)
	}
}

// An empty message would wake the agent for nothing and leave a blank line
// in the conversation, so it is refused rather than delivered.
func TestSessionEmptyMessage(t *testing.T) {
	r, _, _ := sessionRunner(t, 0)
	id := startSession(t, r)
	for _, msg := range []string{"", "   ", "\n\t "} {
		if err := r.SendMessage(id, "user", msg); err == nil || err.Error() != "runner: the message is empty" {
			t.Errorf("SendMessage(%q) = %v, want the message to be refused as empty", msg, err)
		}
	}
	evs, err := r.SessionEvents(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 0 {
		t.Errorf("a refused message was still stored: %+v", evs)
	}
}

func TestSessionEventsTooLarge(t *testing.T) {
	r, eg, _ := sessionRunner(t, 0)
	startSession(t, r)
	h := eg.handler(t)
	if rec := postEvents(t, h, strings.Repeat("x", 2<<20)); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("POST 2 MiB = %d, want 413", rec.Code)
	}
}

// A turn the runtime reports as thinking carries the estimate on the job, so
// the page's working row can show a busy model instead of a silent one. The
// estimate is a figure on the job, never a conversation event; a later
// estimate moves the figure but keeps the turn's clock; the turn end clears
// it so the next turn starts fresh.
func TestSessionThinkingRidesOnTheJob(t *testing.T) {
	r, eg, _ := sessionRunner(t, 0)
	id := startSession(t, r)
	h := eg.handler(t)

	postEvents(t, h, `{"type":"system","subtype":"thinking_tokens","estimated_tokens":42}`+"\n")
	snap, ok := r.Get(id)
	if !ok {
		t.Fatal("the job is gone")
	}
	if snap.Thinking == nil || snap.Thinking.Tokens != 42 {
		t.Fatalf("thinking = %+v, want tokens 42", snap.Thinking)
	}
	if snap.Thinking.Since.IsZero() || snap.Thinking.At.IsZero() {
		t.Errorf("thinking has no clock: %+v", snap.Thinking)
	}
	// It is not a conversation event and not counted unread.
	evs, err := r.SessionEvents(id, 0)
	if err != nil {
		t.Fatalf("SessionEvents: %v", err)
	}
	for _, e := range evs {
		if strings.Contains(e.Text, "unread") || e.Text == "42" {
			t.Errorf("a thinking line leaked into the conversation: %+v", e)
		}
	}

	since := snap.Thinking.Since
	postEvents(t, h, `{"type":"system","subtype":"thinking_tokens","estimated_tokens":99}`+"\n")
	snap, _ = r.Get(id)
	if snap.Thinking.Tokens != 99 || !snap.Thinking.Since.Equal(since) {
		t.Errorf("thinking after a second estimate = %+v, want 99 and the same since", snap.Thinking)
	}

	postEvents(t, h, resultLine)
	waitState(t, r, id, StateWaiting)
	if snap, _ = r.Get(id); snap.Thinking != nil {
		t.Errorf("thinking survived the turn end: %+v", snap.Thinking)
	}
}

// A harness that did not opt in gets no session API at all.
func TestNoSessionNoAPI(t *testing.T) {
	p := newFakeProvider()
	p.block = true
	eg := &captureEgress{}
	r, err := New(Config{Provider: p, Images: []string{"base", "claude-code"}, MaxConcurrent: 2, Egress: eg.factory})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		close(p.release)
		_ = r.Shutdown(context.Background())
	})
	// Subagents give this job a local API, so the mux exists but must not
	// answer a session path.
	id, err := r.Submit(harness(t, "  permissions: {network: {egress: [{host: gitlab.com}]}, subagents: {max: 1}}\n"))
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	waitState(t, r, id, StateRunning)
	h := eg.handler(t)
	if rec := getInbox(t, h); rec.Code != http.StatusNotFound {
		t.Errorf("GET /hcc/v1/session/inbox for a plain job = %d, want 404", rec.Code)
	}
	if rec := postEvents(t, h, resultLine); rec.Code != http.StatusNotFound {
		t.Errorf("POST /hcc/v1/session/events for a plain job = %d, want 404", rec.Code)
	}
}

// A line the parser cannot read is skipped and counted, never lost in
// silence and never fatal for the session.
func TestSessionBadLinesAreCounted(t *testing.T) {
	r, eg, _ := sessionRunner(t, 0)
	id := startSession(t, r)
	h := eg.handler(t)
	if rec := postEvents(t, h, "not json\n"+resultLine); rec.Code != http.StatusNoContent {
		t.Fatalf("POST events = %d (%s), want 204", rec.Code, rec.Body.String())
	}
	evs, err := r.SessionEvents(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !findEvent(evs, EventNotice, AuthorSystem, "1 unread line from the agent") {
		t.Errorf("the unread line was not reported: %+v", evs)
	}
	if !findEvent(evs, EventTurnEnd, AuthorSystem, "success") {
		t.Errorf("the good line after the bad one was dropped: %+v", evs)
	}
}

// Events can arrive after the job is already over - the relay flushes its
// last batch while the guest shuts down. They are still worth recording,
// but they must not arm a timer for a job that will never wait again.
func TestSessionLateEventsDoNotArmIdle(t *testing.T) {
	r, sess, _ := sessionRunner(t, time.Hour)
	id := startSession(t, r)
	h := sess.handler(t)

	if err := r.Cancel(id); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	waitState(t, r, id, StateCancelled)
	if rec := postEvents(t, h, resultLine); rec.Code != http.StatusNoContent {
		t.Fatalf("POST events = %d, want 204", rec.Code)
	}
	if j := jobOf(t, r, id); j.idleTimer != nil {
		t.Error("events that arrived after the job ended armed an idle timer")
	}
}

// The Sessions page lists every session with the time it last said
// anything. Reading that must not cost a fetch of every conversation, so
// the job carries it.
func TestSessionLastEventOnTheJob(t *testing.T) {
	r, sess, _ := sessionRunner(t, 0)
	id := startSession(t, r)
	if j, ok := r.Get(id); !ok || !j.LastEvent.IsZero() {
		t.Errorf("a session that said nothing has a last event: %+v", j)
	}

	postEvents(t, sess.handler(t), resultLine)
	afterOutput, ok := r.Get(id)
	if !ok || afterOutput.LastEvent.IsZero() {
		t.Fatal("output did not set the session's last event time")
	}
	if err := r.SendMessage(id, "user", "hi"); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	afterMessage, ok := r.Get(id)
	if !ok || afterMessage.LastEvent.Before(afterOutput.LastEvent) {
		t.Errorf("a message did not move the last event time: %v then %v", afterOutput.LastEvent, afterMessage.LastEvent)
	}

	// A job without a session has no conversation to date.
	plain, err := r.Submit(harness(t, "  permissions: {network: {egress: [{host: gitlab.com}]}}\n"))
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if j, ok := r.Get(plain); !ok || !j.LastEvent.IsZero() {
		t.Errorf("a plain job carries a last event time: %+v", j)
	}
}

// A client that dropped the connection mid-batch is not a batch that is
// too large; only MaxBytesReader may say "too big".
func TestSessionEventsReadErrorIsNotTooLarge(t *testing.T) {
	r, eg, _ := sessionRunner(t, 0)
	startSession(t, r)
	req := httptest.NewRequest(http.MethodPost, "/hcc/v1/session/events", iotest.TimeoutReader(strings.NewReader(`{"type":"assistant"}`)))
	req.ContentLength = -1
	rec := httptest.NewRecorder()
	eg.handler(t).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("read failure: %d %s, want 400", rec.Code, rec.Body)
	}
}

// The long-poll wait is the guest's dial: bad input takes the default,
// the bounds hold, and nothing below a second pretends to be a wait.
func TestInboxWaitBounds(t *testing.T) {
	for _, tc := range []struct {
		q    string
		want time.Duration
	}{
		{"", defInboxWait}, {"0", defInboxWait}, {"-3", defInboxWait}, {"abc", defInboxWait},
		{"1", time.Second}, {"25", 25 * time.Second}, {"120", maxInboxWait},
	} {
		if got := inboxWait(tc.q); got != tc.want {
			t.Errorf("inboxWait(%q) = %v, want %v", tc.q, got, tc.want)
		}
	}
}
