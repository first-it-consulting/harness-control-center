package runner

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
)

var (
	sum353 = "sha512-" + "A" + strings.Repeat("B", 85) + "=="
	sum354 = "sha512-" + "C" + strings.Repeat("D", 85) + "=="
	sum310 = "sha512-" + "E" + strings.Repeat("F", 85) + "=="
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

	if err := r.StartHarnessUpdate("claude-code", "2.1.353", sum353, false); err != nil {
		t.Fatalf("starting the update: %v", err)
	}
	if st := r.Status().HarnessUpdates["claude-code"]; st.State != "building" {
		t.Fatalf("the image wears %q while the builder runs, not building", st.State)
	}
	if err := r.StartHarnessUpdate("claude-code", "2.1.354", sum354, false); err == nil {
		t.Fatal("a second update while one is building is not refused")
	}
	if err := r.StartHarnessUpdate("nope", "2.1.353", sum353, false); err == nil {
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
	if err := r.StartHarnessUpdate("claude-code", "2.1.310", sum310, true); err != nil {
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
	if err := r.StartHarnessUpdate("claude-code", "2.1.353", sum353, false); !errors.Is(err, ErrNoHarnessBuilder) {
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
	if err := r.HoldImage("nope"); !errors.Is(err, ErrUnknownImage) {
		t.Fatalf("an unknown image is held: %v", err)
	}
	r.mu.Lock()
	r.jobs["j1"] = &job{Job: Job{ID: "j1", State: StateRunning}, spec: sandbox.Spec{Image: "claude-code"}}
	r.queue = append(r.queue, &job{Job: Job{ID: "j2", State: StateQueued}, spec: sandbox.Spec{Image: "claude-code"}})
	r.mu.Unlock()

	if h := r.ImageHoldState("claude-code"); h.Held || h.Jobs != 1 {
		t.Fatalf("the image wears %+v before the hold", h)
	}
	if err := r.HoldImage("claude-code"); err != nil {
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
		if err := r.StartHarnessUpdate("claude-code", "2.1.353", bad, false); err == nil {
			t.Fatalf("integrity %q reached the builder", bad)
		}
	}
	for _, bad := range []string{"2.1.353; rm -rf /", "$(curl evil.example)", "2.1.353\n"} {
		if err := r.StartHarnessUpdate("claude-code", bad, sum353, false); err == nil {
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

	if err := r.StartHarnessUpdate("claude-code", "2.1.353", sum353, false); err != nil {
		t.Fatal(err)
	}
	gate <- updateResult{entries: []HarnessVersion{{Name: "claude-code", Version: "2.1.353"}}}
	if st := readState(t, events, "waiting"); !strings.Contains(st.Detail, "waits for 1 running jobs") {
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
