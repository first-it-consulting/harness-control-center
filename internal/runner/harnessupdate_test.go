package runner

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
)

var (
	sum353 = "sha512-" + "A" + strings.Repeat("B", 85) + "=="
	sum354 = "sha512-" + "C" + strings.Repeat("D", 85) + "=="
	sum310 = "sha512-" + "E" + strings.Repeat("F", 85) + "=="
	sum352 = "sha512-" + "G" + strings.Repeat("H", 85) + "=="
)

// updateResult is what a fake HarnessBuilder hands back when it finishes.
type updateResult struct {
	entries []HarnessVersion
	err     error
}

// The update state machine: while the builder runs the image wears
// "building", a success lands "ready" and the manifest the new image
// carries, a failure lands "failed" with the reason, and a second update
// while one is building is refused.
func TestHarnessUpdateState(t *testing.T) {
	gate := make(chan updateResult, 4)
	events := make(chan HarnessUpdate, 8)
	var calls []string
	r, err := New(Config{
		HarnessUpdateEvents: events,
		Provider:            &fakeProvider{},
		Images:              []string{"base", "claude-code"},
		Harnesses: map[string][]HarnessVersion{
			"claude-code": {{Name: "claude-code", Version: "2.1.310"}},
		},
		HarnessBuilder: func(image, version, integrity string, rollback bool) ([]HarnessVersion, string, error) {
			calls = append(calls, image+" "+version+" "+integrity+" rollback="+boolStr(rollback))
			res := <-gate
			return res.entries, "staging", res.err
		},
		HarnessSwap: func(string, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})

	if err := r.StartHarnessUpdate("claude-code", "2.1.353", sum353, "", false); err != nil {
		t.Fatalf("starting the update: %v", err)
	}
	if st := r.Status().HarnessUpdates["claude-code"]; st.State != "building" {
		t.Fatalf("the image wears %q while the builder runs, not building", st.State)
	}
	if err := r.StartHarnessUpdate("claude-code", "2.1.354", sum354, "", false); err == nil {
		t.Fatal("a second update while one is building is not refused")
	}
	if err := r.StartHarnessUpdate("nope", "2.1.353", sum353, "", false); err == nil {
		t.Fatal("an unknown image is not refused")
	}

	gate <- updateResult{entries: []HarnessVersion{{Name: "claude-code", Version: "2.1.353"}}}
	readState(t, events, "ready")
	st := r.Status().HarnessUpdates["claude-code"]
	if st.Detail != "2.1.353" {
		t.Fatalf("the ready state says %q, not the version", st.Detail)
	}
	if v := r.runtimeVersion(harness(t, "")); v == nil || v.Version != "2.1.353" {
		t.Fatalf("the job still sees %v, the old manifest", v)
	}

	// A rollback that fails wears failed, and its reason is visible.
	if err := r.StartHarnessUpdate("claude-code", "2.1.310", sum310, "", true); err != nil {
		t.Fatalf("starting the rollback: %v", err)
	}
	gate <- updateResult{err: errors.New("no previous image")}
	readState(t, events, "failed")
	if st := r.Status().HarnessUpdates["claude-code"]; st.Detail == "" {
		t.Fatal("the failed state wears no reason")
	}
	if len(calls) != 2 || calls[0] != "claude-code 2.1.353 "+sum353+" rollback=false" || calls[1] != "claude-code 2.1.310 "+sum310+" rollback=true" {
		t.Fatalf("the builder was called with %v", calls)
	}
}

// A failed update keeps the cache count its build reached: how much was
// already fetched is what decides whether a retry is worth it, and the
// failed line is where that decision is made.
func TestHarnessUpdateFailedKeepsCacheCount(t *testing.T) {
	gate := make(chan updateResult, 4)
	// phase is the cache line a build records, and the test decides when:
	// a build that records on arrival writes its line before the test has
	// read the state the update it just started wears, and then the new
	// build's own count is indistinguishable from the old one's and the
	// test races itself.
	phase := make(chan string, 4)
	events := make(chan HarnessUpdate, 8)
	var r *Runner
	var err error
	r, err = New(Config{
		HarnessUpdateEvents: events,
		Provider:            &fakeProvider{},
		Images:              []string{"claude-code"},
		HarnessBuilder: func(image, _, _ string, _ bool) ([]HarnessVersion, string, error) {
			r.RecordUpdatePhase(image, <-phase)
			res := <-gate
			return res.entries, "staging", res.err
		},
		HarnessSwap: func(string, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})

	if err := r.StartHarnessUpdate("claude-code", "2.1.353", sum353, "", false); err != nil {
		t.Fatalf("starting the update: %v", err)
	}
	phase <- "cache: 6 of 9 packages already downloaded"
	gate <- updateResult{err: errors.New("docker is not running; start Docker Desktop and try again")}
	readState(t, events, "failed")
	st := r.Status().HarnessUpdates["claude-code"]
	if st.Cached != "cache: 6 of 9 packages already downloaded" {
		t.Fatalf("the failed state wears %q, not the build's cache count", st.Cached)
	}
	if st.Detail == "" {
		t.Fatal("the failed state wears no reason")
	}

	// The next update starts clean: a count from a build that is over is
	// not this build's progress. Its build is still waiting for the cache
	// line, so what the runner reports now is the state the update began
	// with, and a count here can only be one carried over.
	if err := r.StartHarnessUpdate("claude-code", "2.1.354", sum354, "", false); err != nil {
		t.Fatalf("starting the next update: %v", err)
	}
	if st := r.Status().HarnessUpdates["claude-code"]; st.Cached != "" {
		t.Fatalf("a new update inherits the old cache count %q", st.Cached)
	}
	phase <- "cache: 2 of 9 packages already downloaded"
	gate <- updateResult{entries: []HarnessVersion{{Name: "claude-code", Version: "2.1.354"}}}
	readState(t, events, "ready")
}

// A runner without a builder refuses the update: only runners that can
// update over their API (vz today) carry one.
func TestHarnessUpdateWithoutBuilder(t *testing.T) {
	r, err := New(Config{Provider: &fakeProvider{}, Images: []string{"claude-code"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	if err := r.StartHarnessUpdate("claude-code", "2.1.353", sum353, "", false); !errors.Is(err, ErrNoHarnessBuilder) {
		t.Fatalf("the error is %v, not ErrNoHarnessBuilder", err)
	}
}

// The hold an update driven over ssh puts on an image: new jobs for it
// queue while it is on, the runner says how many jobs still boot from it,
// and the hold comes off again. An image the runner does not carry is
// refused, so a hold is never silently a no-op.
func TestHarnessImageHold(t *testing.T) {
	r, err := New(Config{Provider: &fakeProvider{}, Images: []string{"claude-code"}, MaxConcurrent: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	if err := r.HoldImage("nope", 0); !errors.Is(err, ErrUnknownImage) {
		t.Fatalf("an unknown image is held: %v", err)
	}
	r.mu.Lock()
	r.jobs["j1"] = &job{Job: Job{ID: "j1", State: StateRunning}, spec: sandbox.Spec{Image: "claude-code"}}
	r.queue = append(r.queue, &job{Job: Job{ID: "j2", State: StateQueued}, spec: sandbox.Spec{Image: "claude-code"}})
	r.mu.Unlock()

	if h := r.ImageHoldState("claude-code"); h.Held || h.Jobs != 1 {
		t.Fatalf("the image wears %+v before the hold", h)
	}
	if err := r.HoldImage("claude-code", 0); err != nil {
		t.Fatal(err)
	}
	if h := r.ImageHoldState("claude-code"); !h.Held || h.Jobs != 1 {
		t.Fatalf("the held image wears %+v", h)
	}
	// A job for the image queues while it is held, as across a swap.
	r.dispatch()
	r.mu.Lock()
	held := len(r.queue)
	r.mu.Unlock()
	if held != 1 {
		t.Fatalf("the job was not held: %d queued", held)
	}
	// The fake job is not a runnable job: the hold is what this proves.
	r.mu.Lock()
	r.queue = nil
	r.mu.Unlock()
	r.ReleaseImage("claude-code")
	if h := r.ImageHoldState("claude-code"); h.Held || h.Jobs != 1 {
		t.Fatalf("the image still wears %+v after the release", h)
	}
}

// waitState reads states off the runner's events channel until one wears
// want: the test never polls a clock or a deadline.
func readState(t *testing.T, events chan HarnessUpdate, want string) HarnessUpdate {
	t.Helper()
	for {
		st := <-events
		if st.State == want {
			return st
		}
	}
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// The integrity is validated as strictly as the version: free text, a
// sha256 or a bare base64 blob never reaches the builder.
func TestHarnessUpdateRejectsBadIntegrity(t *testing.T) {
	r, err := New(Config{Provider: &fakeProvider{}, Images: []string{"claude-code"}, HarnessBuilder: func(string, string, string, bool) ([]HarnessVersion, string, error) {
		return nil, "staging", nil
	}, HarnessSwap: func(string, string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	for _, bad := range []string{"", "sha256-abc", "sha512-short==", "sha512-" + strings.Repeat("A", 86) + "=", "sha512-" + strings.Repeat("A", 84) + "==; rm -rf /"} {
		if err := r.StartHarnessUpdate("claude-code", "2.1.353", bad, "", false); err == nil {
			t.Fatalf("integrity %q reached the builder", bad)
		}
	}
	for _, bad := range []string{"2.1.353; rm -rf /", "$(curl evil.example)", "2.1.353\n"} {
		if err := r.StartHarnessUpdate("claude-code", bad, sum353, "", false); err == nil {
			t.Fatalf("version %q reached the builder", bad)
		}
	}
}

// The swap waits for the jobs that boot from the image, and a new job for
// it is held (queued) across the few ms of the swap.
func TestHarnessUpdateWaitsAndHolds(t *testing.T) {
	gate := make(chan updateResult, 2)
	events := make(chan HarnessUpdate, 8)
	swapGate := make(chan struct{})
	swapEntered := make(chan struct{}, 1)
	r, err := New(Config{
		Provider:            &fakeProvider{},
		Images:              []string{"claude-code"},
		HarnessUpdateEvents: events,
		HarnessBuilder: func(string, string, string, bool) ([]HarnessVersion, string, error) {
			res := <-gate
			return res.entries, "staging", res.err
		},
		HarnessSwap: func(string, string) error {
			swapEntered <- struct{}{}
			<-swapGate
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	r.mu.Lock()
	r.jobs["j1"] = &job{Job: Job{ID: "j1", State: StateRunning}, spec: sandbox.Spec{Image: "claude-code"}}
	r.mu.Unlock()

	if err := r.StartHarnessUpdate("claude-code", "2.1.353", sum353, "", false); err != nil {
		t.Fatal(err)
	}
	gate <- updateResult{entries: []HarnessVersion{{Name: "claude-code", Version: "2.1.353"}}}
	if st := readState(t, events, "waiting"); !strings.Contains(st.Detail, "waits for 1 job") {
		t.Fatalf("the waiting state says %q", st.Detail)
	}

	// The job ends: the swap starts and holds the door while it runs.
	r.mu.Lock()
	delete(r.jobs, "j1")
	r.mu.Unlock()
	<-swapEntered
	r.mu.Lock()
	r.queue = append(r.queue, &job{Job: Job{ID: "j2", State: StateQueued}, spec: sandbox.Spec{Image: "claude-code"}})
	r.mu.Unlock()
	r.dispatch()
	r.mu.Lock()
	held := len(r.queue)
	r.mu.Unlock()
	if held != 1 {
		t.Fatalf("the job was not held across the swap: %d queued", held)
	}
	// The held job is dropped before the swap ends: the fake job is not a
	// runnable job, and the hold itself is what this test proves.
	r.mu.Lock()
	r.queue = nil
	r.mu.Unlock()
	close(swapGate)
	readState(t, events, "ready")
}

// logBuffer is a slog sink a test reads while the runner writes to it.
type logBuffer struct {
	mu       sync.Mutex
	b        strings.Builder
	watchers map[chan string]struct{}
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n, err := l.b.Write(p)
	for ch := range l.watchers {
		select {
		case ch <- string(p):
		default: // a watcher that is not reading has fallen behind
		}
	}
	return n, err
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// watch subscribes to the lines written from now on and hands back the
// channel and the function that unsubscribes. A test waiting for a line has
// to subscribe before the event, or the line goes by unread.
func (l *logBuffer) watch() (<-chan string, func()) {
	ch := make(chan string, 64)
	l.mu.Lock()
	if l.watchers == nil {
		l.watchers = make(map[chan string]struct{})
	}
	l.watchers[ch] = struct{}{}
	l.mu.Unlock()
	return ch, func() {
		l.mu.Lock()
		delete(l.watchers, ch)
		l.mu.Unlock()
	}
}

// awaitLine reads the watched lines until one carries want, or the deadline
// passes, and hands back that line. Waiting for the line itself is what keeps
// a test from racing the goroutine that writes it: a hold, say, reads as gone
// the instant its lease runs out, which is before the scheduler has woken to
// say so.
func awaitLine(t *testing.T, l *logBuffer, watch <-chan string, want string, within time.Duration) string {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case line := <-watch:
			if strings.Contains(line, want) {
				return line
			}
		case <-deadline:
			t.Fatalf("the runner never said %q; the log holds:\n%s", want, l.String())
		}
	}
}

// Every finished update leaves an entry in the runner's event log: who
// started it, when, from which version to which, and the result. An update
// that is still running has no entry yet - the log is of what happened.
// An image built before manifests existed carries no version: the update
// log says "unknown" rather than an arrow with nothing before it.
func TestHarnessUpdateFromUnknownImage(t *testing.T) {
	gate := make(chan updateResult, 4)
	events := make(chan HarnessUpdate, 8)
	r, err := New(Config{
		HarnessUpdateEvents: events,
		Provider:            &fakeProvider{},
		Images:              []string{"claude-code"},
		Harnesses: map[string][]HarnessVersion{
			"claude-code": {{Name: "claude-code"}},
		},
		HarnessBuilder: func(string, string, string, bool) ([]HarnessVersion, string, error) {
			res := <-gate
			return res.entries, "staging", res.err
		},
		HarnessSwap: func(string, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})

	if err := r.StartHarnessUpdate("claude-code", "2.1.353", sum353, "", false); err != nil {
		t.Fatal(err)
	}
	gate <- updateResult{entries: []HarnessVersion{{Name: "claude-code", Version: "2.1.353"}}}
	readState(t, events, "ready")

	got := r.Status().HarnessUpdateEvents
	if len(got) != 1 {
		t.Fatalf("the log holds %d entries, want 1: %v", len(got), got)
	}
	if got[0].From != "unknown" || got[0].To != "2.1.353" {
		t.Fatalf("the entry is %+v, want unknown → 2.1.353", got[0])
	}
}

func TestHarnessUpdateEventLog(t *testing.T) {
	gate := make(chan updateResult, 4)
	events := make(chan HarnessUpdate, 8)
	r, err := New(Config{
		HarnessUpdateEvents: events,
		Provider:            &fakeProvider{},
		Images:              []string{"claude-code"},
		Harnesses: map[string][]HarnessVersion{
			"claude-code": {{Name: "claude-code", Version: "2.1.310"}},
		},
		HarnessBuilder: func(string, string, string, bool) ([]HarnessVersion, string, error) {
			res := <-gate
			return res.entries, "staging", res.err
		},
		HarnessSwap: func(string, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})

	if err := r.StartHarnessUpdate("claude-code", "2.1.353", sum353, "ada", false); err != nil {
		t.Fatal(err)
	}
	// Nothing is logged while it runs.
	if got := r.Status().HarnessUpdateEvents; len(got) != 0 {
		t.Fatalf("the log holds %v while the update runs", got)
	}
	gate <- updateResult{entries: []HarnessVersion{{Name: "claude-code", Version: "2.1.353"}}}
	readState(t, events, "ready")

	got := r.Status().HarnessUpdateEvents
	if len(got) != 1 {
		t.Fatalf("the log holds %d entries, want 1: %v", len(got), got)
	}
	e := got[0]
	if e.By != "ada" || e.Image != "claude-code" || e.From != "2.1.310" || e.To != "2.1.353" || e.State != "ready" {
		t.Fatalf("the entry is %+v, want ada / claude-code / 2.1.310 → 2.1.353 / ready", e)
	}
	if e.At.IsZero() {
		t.Fatal("the entry says when nothing")
	}
	if e.Reason != "" {
		t.Fatalf("a ready update carries the reason %q", e.Reason)
	}

	// A failed update is logged too, with the reason it failed for.
	if err := r.StartHarnessUpdate("claude-code", "2.1.310", sum310, "codex", true); err != nil {
		t.Fatal(err)
	}
	gate <- updateResult{err: errors.New("checksum mismatch")}
	readState(t, events, "failed")
	got = r.Status().HarnessUpdateEvents
	if len(got) != 2 {
		t.Fatalf("the log holds %d entries, want 2: %v", len(got), got)
	}
	e = got[1]
	if e.By != "codex" || e.From != "2.1.353" || e.To != "2.1.310" || e.State != "failed" || !e.Rollback {
		t.Fatalf("the entry is %+v", e)
	}
	if !strings.Contains(e.Reason, "checksum mismatch") {
		t.Fatalf("the failed entry wears %q, not the reason", e.Reason)
	}
}

// A rollback's event names the version it restores, not the version the
// request carried: the log says 2.1.353 → 2.1.352, not 2.1.353 → 2.1.353.
func TestHarnessUpdateRollbackEventNamesRestored(t *testing.T) {
	gate := make(chan updateResult, 1)
	events := make(chan HarnessUpdate, 8)
	r, err := New(Config{
		HarnessUpdateEvents: events,
		Provider:            &fakeProvider{},
		Images:              []string{"claude-code"},
		Harnesses: map[string][]HarnessVersion{
			"claude-code": {{Name: "claude-code", Version: "2.1.353"}},
		},
		HarnessPrev: func(string) (string, bool) { return "2.1.352", true },
		HarnessBuilder: func(string, string, string, bool) ([]HarnessVersion, string, error) {
			res := <-gate
			return res.entries, "staging", res.err
		},
		HarnessSwap: func(string, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	if err := r.StartHarnessUpdate("claude-code", "2.1.353", sum353, "ada", true); err != nil {
		t.Fatal(err)
	}
	gate <- updateResult{entries: []HarnessVersion{{Name: "claude-code", Version: "2.1.352"}}}
	readState(t, events, "ready")
	got := r.Status().HarnessUpdateEvents
	if len(got) != 1 {
		t.Fatalf("the log holds %d entries, want 1: %v", len(got), got)
	}
	e := got[0]
	if e.From != "2.1.353" || e.To != "2.1.352" || e.State != "ready" || !e.Rollback {
		t.Fatalf("the entry is %+v, want 2.1.353 → 2.1.352 / ready / rollback", e)
	}
}

// A session that waits for a message still boots from the image, so the
// swap waits for it too; the detail says so, in the singular where there is
// one job, and names the sessions a person must end.
func TestJobsUsingImageCountsWaiting(t *testing.T) {
	r, err := New(Config{Provider: &fakeProvider{}, Images: []string{"claude-code"}})
	if err != nil {
		t.Fatal(err)
	}
	r.jobs["j1"] = &job{Job: Job{ID: "j1", State: StateWaiting}, spec: sandbox.Spec{Image: "claude-code"}}
	r.jobs["j2"] = &job{Job: Job{ID: "j2", State: StateRunning}, spec: sandbox.Spec{Image: "claude-code"}}
	if n := r.jobsUsingImage("claude-code"); n != 2 {
		t.Fatalf("a waiting and a running session count %d, want 2", n)
	}
	if w := r.waitingSessions("claude-code"); w != 1 {
		t.Fatalf("waitingSessions is %d, want 1", w)
	}
}

func TestUpdateWaitDetail(t *testing.T) {
	cases := []struct {
		total, waiting int
		want           string
	}{
		{1, 1, "waits for 1 job (1 session waiting for you)"},
		{2, 0, "waits for 2 jobs"},
		{3, 1, "waits for 3 jobs (1 session waiting for you)"},
		{1, 0, "waits for 1 job"},
	}
	for _, c := range cases {
		if got := updateWaitDetail(c.total, c.waiting); got != c.want {
			t.Fatalf("updateWaitDetail(%d,%d) = %q, want %q", c.total, c.waiting, got, c.want)
		}
	}
}

// The version a job runs with is read when its VM boots, not when it was
// submitted: a job held across a swap starts on the version the swap left.
func TestJobRuntimeVersionStampedAtProvisioning(t *testing.T) {
	r, err := New(Config{Provider: newFakeProvider(), Images: []string{"claude-code"}, MaxConcurrent: 1,
		Harnesses: map[string][]HarnessVersion{"claude-code": {{Name: "claude-code", Version: "2.1.352"}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	if err := r.HoldImage("claude-code", time.Minute); err != nil {
		t.Fatal(err)
	}
	id, err := r.Submit(harness(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	// The update swaps while the job is held: the manifest moves on.
	r.harnessMu.Lock()
	r.cfg.Harnesses["claude-code"] = []HarnessVersion{{Name: "claude-code", Version: "2.1.353"}}
	r.harnessMu.Unlock()
	r.ReleaseImage("claude-code")
	j := waitState(t, r, id, StateSucceeded)
	if j.RuntimeVersion == nil || j.RuntimeVersion.Version != "2.1.353" {
		t.Fatalf("the job records %+v, want 2.1.353 (the version at provisioning)", j.RuntimeVersion)
	}
}

// A hold is a lease: it ends on its own when it runs out, the jobs it held
// start again, and the runner says so. A Control Center that died mid-update
// must not queue an image's jobs for ever.
func TestImageHoldLeaseExpires(t *testing.T) {
	log := &logBuffer{}
	r, err := New(Config{Provider: &fakeProvider{}, Images: []string{"claude-code"}, MaxConcurrent: 2,
		Log: slog.New(slog.NewTextHandler(log, nil))})
	if err != nil {
		t.Fatal(err)
	}
	// Subscribed before the hold goes on: the lease is short, and a line
	// written before the subscription is a line never read.
	watch, unwatch := log.watch()
	defer unwatch()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	r.mu.Lock()
	r.jobs["j1"] = &job{Job: Job{ID: "j1", State: StateRunning}, spec: sandbox.Spec{Image: "claude-code"}}
	r.queue = append(r.queue, &job{Job: Job{ID: "j2", State: StateQueued}, spec: sandbox.Spec{Image: "claude-code"}})
	r.mu.Unlock()

	if err := r.HoldImage("claude-code", 20*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	// The status shows the held image and how long the lease lasts, so a
	// job queued behind it can say why it waits.
	st := r.Status()
	h, ok := st.ImageHolds["claude-code"]
	if !ok || !h.Held || h.Since.IsZero() || !h.Until.After(h.Since) {
		t.Fatalf("the status wears %+v for the held image", st.ImageHolds)
	}
	r.dispatch()
	r.mu.Lock()
	held := len(r.queue)
	r.mu.Unlock()
	if held != 1 {
		t.Fatalf("the job was not held: %d queued", held)
	}
	// The fake job is not a runnable job, and the lease ends while this
	// test looks away: the queue goes before the expiry can dispatch it.
	// That dispatch holds the image is what TestHarnessImageHold proves.
	r.mu.Lock()
	r.queue = nil
	r.mu.Unlock()

	// The scheduler wakes at the lease's end and says so; the test waits for
	// that line rather than for the hold to read as gone, which happens a
	// moment earlier and says nothing about the sweeper.
	awaitLine(t, log, watch, "image hold on claude-code expired; jobs start again", 5*time.Second)
	if h := r.ImageHoldState("claude-code"); h.Held {
		t.Fatalf("the lease did not end itself: %+v", h)
	}
}

// rawHandler keeps the values a runner logs exactly as it hands them. The
// handlers the project ships (text and JSON) escape a control character
// themselves, so a test that reads their output cannot tell a runner that
// neutralised its value from one that leaned on the handler; this one does
// not escape, and so sees what the runner passed.
type rawHandler struct {
	mu    sync.Mutex
	attrs []slog.Attr
	done  chan struct{}
}

func (h *rawHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *rawHandler) Handle(_ context.Context, rec slog.Record) error {
	h.mu.Lock()
	rec.Attrs(func(a slog.Attr) bool {
		h.attrs = append(h.attrs, a)
		return true
	})
	h.mu.Unlock()
	select {
	case h.done <- struct{}{}:
	default:
	}
	return nil
}

func (h *rawHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *rawHandler) WithGroup(string) slog.Handler      { return h }

func (h *rawHandler) value(name string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, a := range h.attrs {
		if a.Key == name {
			return a.Value.String(), true
		}
	}
	return "", false
}

// A build failure logs the script's own tail, and the script's output can
// carry what the request carried. A newline in it would end the log entry
// early and forge the next one, and an escape would drive a terminal that
// reads the log, so the runner neutralises both values itself.
func TestHarnessUpdateBuildFailureLogsOneLine(t *testing.T) {
	h := &rawHandler{done: make(chan struct{}, 8)}
	r, err := New(Config{Provider: &fakeProvider{}, Images: []string{"claude-code"},
		Log: slog.New(h),
		HarnessBuilder: func(string, string, string, bool) ([]HarnessVersion, string, error) {
			return nil, "", &UpdateBuildError{
				Mapped: "the image build failed\nand a forged line",
				Raw:    "curl: (22) the package could not be downloaded\x1b[2J\nsecond line",
			}
		},
		HarnessSwap: func(string, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})

	if err := r.StartHarnessUpdate("claude-code", "2.1.353", sum353, "", false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the runner never logged the build failure")
	}
	for _, name := range []string{"reason", "output"} {
		got, ok := h.value(name)
		if !ok {
			t.Fatalf("the log carries no %q field", name)
		}
		if strings.ContainsAny(got, "\n\r") || strings.Contains(got, "\x1b") {
			t.Fatalf("the %q field carries a raw control character: %q", name, got)
		}
	}
	// Neutralised, not dropped: the text is still there to read.
	out, _ := h.value("output")
	for _, want := range []string{"curl:", "second line"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the output lost %q: %q", want, out)
		}
	}
}

// The image name is the runner's own configuration, so a name carrying a
// newline means a misconfigured runner rather than an attack - and the log
// wraps it anyway, so neither a bad config nor a forged name can end the
// entry early. The name is in the runner's list here, which is the only way
// past the check that refuses an unknown image.
func TestHarnessUpdateLogsAnImageWithoutItsNewline(t *testing.T) {
	h := &rawHandler{done: make(chan struct{}, 8)}
	name := "claude-code\nforged"
	r, err := New(Config{Provider: &fakeProvider{}, Images: []string{name},
		Log: slog.New(h),
		HarnessBuilder: func(string, string, string, bool) ([]HarnessVersion, string, error) {
			return nil, "", &UpdateBuildError{Mapped: "the image build failed", Raw: "curl: (22)"}
		},
		HarnessSwap: func(string, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	if err := r.StartHarnessUpdate(name, "2.1.353", sum353, "", false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the runner never logged the build failure")
	}
	got, ok := h.value("image")
	if !ok {
		t.Fatal("the log carries no image field")
	}
	if strings.ContainsAny(got, "\n\r") {
		t.Fatalf("the image field carries a raw newline: %q", got)
	}
	if got != "claude-codeforged" {
		t.Fatalf("the image field is %q, not the name without its newline", got)
	}
}

// Renewing a hold moves its end and keeps the time it went on, so "held
// since" survives the renewals an update's wait makes.
func TestImageHoldLeaseRenews(t *testing.T) {
	r, err := New(Config{Provider: &fakeProvider{}, Images: []string{"claude-code"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	if err := r.HoldImage("claude-code", time.Hour); err != nil {
		t.Fatal(err)
	}
	first := r.ImageHoldState("claude-code")
	time.Sleep(5 * time.Millisecond)
	if err := r.HoldImage("claude-code", time.Hour); err != nil {
		t.Fatal(err)
	}
	second := r.ImageHoldState("claude-code")
	if !second.Since.Equal(first.Since) {
		t.Fatalf("the renewal moved the start: %v then %v", first.Since, second.Since)
	}
	if !second.Until.After(first.Until) {
		t.Fatalf("the renewal did not move the end: %v then %v", first.Until, second.Until)
	}
	// A hold nobody may stretch past the maximum: the lease runs at most
	// MaxImageHoldTTL from now, however long the ask was and however long
	// the image has been held.
	if err := r.HoldImage("claude-code", 24*time.Hour); err != nil {
		t.Fatal(err)
	}
	h := r.ImageHoldState("claude-code")
	if got := time.Until(h.Until); got > MaxImageHoldTTL {
		t.Fatalf("the lease runs %s past now, past the maximum", got)
	}
}

// The wait for the running jobs must not outlive the image's hold: the
// lease is renewed on every poll, so an update that waits past its first
// lease still swaps under a hold, and the swap itself sees the hold on.
func TestHarnessUpdateRenewsHoldWhileWaiting(t *testing.T) {
	clock := &fakeClock{}
	clock.set("2026-12-21 10:00")
	events := make(chan HarnessUpdate, 16)
	var r *Runner
	var swapHeld bool
	r, err := New(Config{
		Now:                 clock.Now,
		HarnessUpdateEvents: events,
		Provider:            &fakeProvider{},
		Images:              []string{"claude-code"},
		HarnessBuilder: func(string, string, string, bool) ([]HarnessVersion, string, error) {
			return []HarnessVersion{{Name: "claude-code", Version: "2.1.353"}}, "staging", nil
		},
		HarnessSwap: func(string, string) error {
			swapHeld = r.ImageHoldState("claude-code").Held
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	r.mu.Lock()
	r.jobs["j1"] = &job{Job: Job{ID: "j1", State: StateRunning}, spec: sandbox.Spec{Image: "claude-code"}}
	r.mu.Unlock()

	if err := r.StartHarnessUpdate("claude-code", "2.1.353", sum353, "", false); err != nil {
		t.Fatal(err)
	}
	readState(t, events, "waiting")
	// The wait runs past the first lease: the clock moves beyond
	// DefaultImageHoldTTL while the job is still up.
	clock.set("2026-12-21 10:20")
	time.Sleep(3 * updatePoll)
	if h := r.ImageHoldState("claude-code"); !h.Held {
		t.Fatalf("the hold lapsed while the update waited: %+v", h)
	}
	// The swap happens under the renewed hold, not after it lapsed.
	r.mu.Lock()
	delete(r.jobs, "j1")
	r.mu.Unlock()
	readState(t, events, "ready")
	if !swapHeld {
		t.Fatal("the swap ran with the image un-held")
	}
}

// A restart clears the holds: they are the runner's own and live in memory,
// so a runner that came back queues nobody behind an update it knows
// nothing about.
func TestImageHoldDoesNotSurviveARestart(t *testing.T) {
	cfg := Config{Provider: &fakeProvider{}, Images: []string{"claude-code"}}
	r, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.HoldImage("claude-code", 0); err != nil {
		t.Fatal(err)
	}
	if !r.ImageHoldState("claude-code").Held {
		t.Fatal("the image is not held before the restart")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	after, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = after.Shutdown(ctx)
	})
	if h := after.ImageHoldState("claude-code"); h.Held {
		t.Fatalf("the restart kept the hold: %+v", h)
	}
	if got := after.Status().ImageHolds; len(got) != 0 {
		t.Fatalf("the restart kept the holds: %v", got)
	}
}

// The runner reports which images have a previous image to roll back to
// and the version that one carries, so the menu can offer "Roll back to
// X" and nothing else. A runner with no hook reports none.
func TestHarnessPrevReported(t *testing.T) {
	r, err := New(Config{Provider: &fakeProvider{}, Images: []string{"base", "claude-code"},
		HarnessPrev: func(image string) (string, bool) {
			if image == "claude-code" {
				return "2.1.352", true
			}
			return "", false
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	got := r.Status().HarnessPrev
	if len(got) != 1 || got["claude-code"] != "2.1.352" {
		t.Fatalf("the status reports %+v for the previous images", got)
	}
	plain, err := New(Config{Provider: &fakeProvider{}, Images: []string{"claude-code"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = plain.Shutdown(ctx)
	})
	if got := plain.Status().HarnessPrev; len(got) != 0 {
		t.Fatalf("a runner without the hook reports %+v", got)
	}
}

// The event log survives a restart: it is kept beside the runner's state,
// append-only, so a runner that came back still says who moved the image.
func TestHarnessUpdateEventsSurviveARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "update-events.jsonl")
	events := make(chan HarnessUpdate, 4)
	mk := func() *Runner {
		r, err := New(Config{Provider: &fakeProvider{}, Images: []string{"claude-code"},
			HarnessUpdateEvents: events, UpdateEventsFile: path,
			HarnessBuilder: func(string, string, string, bool) ([]HarnessVersion, string, error) {
				return nil, "", errors.New("boom")
			},
			HarnessSwap: func(string, string) error { return nil }})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := mk()
	if err := r.StartHarnessUpdate("claude-code", "2.1.352", sum352, "codex", false); err != nil {
		t.Fatal(err)
	}
	readState(t, events, "failed")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	after := mk()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = after.Shutdown(ctx)
	})
	got := after.Status().HarnessUpdateEvents
	if len(got) != 1 || got[0].By != "codex" || got[0].To != "2.1.352" || got[0].State != "failed" {
		t.Fatalf("the restart lost the log: %+v", got)
	}
	// The architecture the runner reports is the host's unless said.
	if got := after.Status().Arch; got == "" {
		t.Fatal("the runner reports no architecture")
	}
	plain, err := New(Config{Provider: &fakeProvider{}, Images: []string{"claude-code"}, Arch: "amd64"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = plain.Shutdown(ctx)
	})
	if got := plain.Status().Arch; got != "amd64" {
		t.Fatalf("the runner reports %q, not the said architecture", got)
	}
}

// The kept images a runner lists and deletes come from its provider's disk
// callbacks: a runner without them refuses, like the update door.
func TestKeptImagesWithoutCallbacks(t *testing.T) {
	r, err := New(Config{Provider: &fakeProvider{}, Images: []string{"claude-code"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	if _, err := r.KeptImages("claude-code"); !errors.Is(err, ErrNoHarnessBuilder) {
		t.Fatalf("listing kept images answered %v, not ErrNoHarnessBuilder", err)
	}
	if _, err := r.DeleteKeptImage("claude-code", "2.1.353", "owner"); !errors.Is(err, ErrNoHarnessBuilder) {
		t.Fatalf("deleting a kept image answered %v, not ErrNoHarnessBuilder", err)
	}
}

// A delete goes to the provider's disk and into the update log: the log says
// which version went and how much space the delete freed, in the words a
// person reads.
func TestKeptImagesAndDelete(t *testing.T) {
	r, err := New(Config{
		Provider: &fakeProvider{},
		Images:   []string{"claude-code"},
		HarnessKept: func(image string) ([]KeptImage, error) {
			if image != "claude-code" {
				return nil, errors.New("the list asked for " + image)
			}
			return []KeptImage{{Version: "2.1.355", Current: true}, {Version: "2.1.353"}}, nil
		},
		HarnessDeleteKept: func(image, version string) (int64, error) {
			if image != "claude-code" || version != "2.1.353" {
				return 0, errors.New("the delete named " + image + " " + version)
			}
			return 1_200_000_000, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})

	kept, err := r.KeptImages("claude-code")
	if err != nil {
		t.Fatal(err)
	}
	if len(kept) != 2 || !kept[0].Current || kept[1].Version != "2.1.353" {
		t.Fatalf("the kept list is wrong: %+v", kept)
	}
	freed, err := r.DeleteKeptImage("claude-code", "2.1.353", "owner")
	if err != nil {
		t.Fatal(err)
	}
	if freed != 1_200_000_000 {
		t.Fatalf("the delete freed %d bytes", freed)
	}
	events := r.harnessUpdateEvents()
	if len(events) != 1 {
		t.Fatalf("the update log holds %d events, want 1", len(events))
	}
	e := events[0]
	if e.State != "deleted" || e.To != "2.1.353" || e.By != "owner" || e.Reason != "freed 1.2 GB" {
		t.Fatalf("the log line is wrong: %+v", e)
	}
}

// A build rotates the previous image, so a delete under a build in flight
// pulls the directory out from under the swap: it is refused while one runs.
func TestDeleteKeptImageRefusesWhileBuilding(t *testing.T) {
	gate := make(chan updateResult, 1)
	started := make(chan struct{})
	r, err := New(Config{
		Provider: &fakeProvider{},
		Images:   []string{"claude-code"},
		HarnessBuilder: func(string, string, string, bool) ([]HarnessVersion, string, error) {
			close(started)
			res := <-gate
			return res.entries, "staging", res.err
		},
		HarnessSwap:       func(string, string) error { return nil },
		HarnessDeleteKept: func(string, string) (int64, error) { return 1, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	if err := r.StartHarnessUpdate("claude-code", "2.1.353", sum353, "", false); err != nil {
		t.Fatal(err)
	}
	<-started
	if _, err := r.DeleteKeptImage("claude-code", "2.1.353", "owner"); !errors.Is(err, ErrAlreadyBuilding) {
		t.Fatalf("the delete while a build runs answered %v, not ErrAlreadyBuilding", err)
	}
	gate <- updateResult{}
	for i := 0; i < 100 && r.harnessUpdates()["claude-code"].State == HarnessUpdateBuilding; i++ {
		time.Sleep(20 * time.Millisecond)
	}
}

// The delete removes the image directory while a build rotates the previous
// one into place, so the two must not overlap: a delete reserves the image
// for as long as it runs, and an update that starts under it is refused.
// Run under -race, with the delete still inside the provider when the update
// is asked for.
func TestDeleteKeptImageReservesTheImage(t *testing.T) {
	inside := make(chan struct{})
	release := make(chan struct{})
	r, err := New(Config{
		Provider: &fakeProvider{},
		Images:   []string{"claude-code"},
		HarnessBuilder: func(string, string, string, bool) ([]HarnessVersion, string, error) {
			return []HarnessVersion{{Name: "claude-code", Version: "2.1.355"}}, "staging", nil
		},
		HarnessSwap: func(string, string) error { return nil },
		HarnessDeleteKept: func(string, string) (int64, error) {
			close(inside)
			<-release
			return 1, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})

	done := make(chan error, 1)
	go func() {
		_, err := r.DeleteKeptImage("claude-code", "2.1.353", "owner")
		done <- err
	}()
	<-inside // the delete is removing the image now

	if err := r.StartHarnessUpdate("claude-code", "2.1.355", sum354, "", false); !errors.Is(err, ErrAlreadyDeleting) {
		t.Fatalf("an update started under a delete answered %v, not ErrAlreadyDeleting", err)
	}
	if _, err := r.DeleteKeptImage("claude-code", "2.1.353", "owner"); !errors.Is(err, ErrAlreadyDeleting) {
		t.Fatalf("a second delete answered %v, not ErrAlreadyDeleting", err)
	}

	close(release)
	if err := <-done; err != nil {
		t.Fatalf("the delete itself failed: %v", err)
	}
	// Once it is over the reservation is gone and an update starts again.
	if err := r.StartHarnessUpdate("claude-code", "2.1.355", sum354, "", false); err != nil {
		t.Fatalf("an update after the delete answered %v", err)
	}
	for i := 0; i < 100 && r.harnessUpdates()["claude-code"].State == HarnessUpdateBuilding; i++ {
		time.Sleep(20 * time.Millisecond)
	}
}

// A job boots from the image, so deleting it under a running job pulls the
// directory out from under the VM: the delete is refused while a job uses the
// image, and while its lease is still running.
func TestDeleteKeptImageRefusesWhileTheImageIsInUse(t *testing.T) {
	r, err := New(Config{
		Provider:          &fakeProvider{},
		Images:            []string{"claude-code"},
		HarnessDeleteKept: func(string, string) (int64, error) { return 1, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})

	r.jobs["j1"] = &job{Job: Job{ID: "j1", State: StateRunning}, spec: sandbox.Spec{Image: "claude-code"}}
	if _, err := r.DeleteKeptImage("claude-code", "2.1.353", "owner"); !errors.Is(err, ErrImageInUse) {
		t.Fatalf("the delete under a running job answered %v, not ErrImageInUse", err)
	}
	delete(r.jobs, "j1")

	if err := r.HoldImage("claude-code", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := r.DeleteKeptImage("claude-code", "2.1.353", "owner"); !errors.Is(err, ErrImageInUse) {
		t.Fatalf("the delete under a lease answered %v, not ErrImageInUse", err)
	}
	r.ReleaseImage("claude-code")
	if _, err := r.DeleteKeptImage("claude-code", "2.1.353", "owner"); err != nil {
		t.Fatalf("the delete with the image free answered %v", err)
	}
}
