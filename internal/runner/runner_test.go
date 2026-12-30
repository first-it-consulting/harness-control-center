package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/budget"
	"github.com/first-it-consulting/harness-control-center/internal/results"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

// fakeProvider runs "sandboxes" that end as configured. With block set,
// a run waits until release is closed or its context ends.
type fakeProvider struct {
	outcome sandbox.Outcome
	err     error
	block   bool
	release chan struct{}
	disk    string // handed to Spec.Collect after a clean exit
	console string // written to the console

	mu      sync.Mutex
	specs   []sandbox.Spec
	running atomic.Int32
	maxSeen atomic.Int32
}

func newFakeProvider() *fakeProvider { return &fakeProvider{release: make(chan struct{})} }

func (p *fakeProvider) Name() string { return "fake" }

func (p *fakeProvider) Run(ctx context.Context, s sandbox.Spec, console io.Writer) (sandbox.Result, error) {
	p.mu.Lock()
	p.specs = append(p.specs, s)
	out := p.console
	p.mu.Unlock()
	_, _ = io.WriteString(console, out)
	n := p.running.Add(1)
	defer p.running.Add(-1)
	for {
		m := p.maxSeen.Load()
		if n <= m || p.maxSeen.CompareAndSwap(m, n) {
			break
		}
	}
	if p.block {
		select {
		case <-p.release:
		case <-ctx.Done():
			return sandbox.Result{Outcome: sandbox.OutcomeKilled}, nil
		}
	}
	if s.Collect != nil && p.outcome == sandbox.OutcomeExited && p.err == nil {
		if err := s.Collect(strings.NewReader(p.disk)); err != nil {
			return sandbox.Result{Outcome: sandbox.OutcomeFailed}, err
		}
	}
	return sandbox.Result{Outcome: p.outcome}, p.err
}

func (p *fakeProvider) startedSpecs() []sandbox.Spec {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.specs)
}

const baseHarness = `
apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: hello}
spec:
  runtime: claude-code
  prompt: hi
  sandbox: {image: claude-code, cpus: 2, memoryMiB: 512, timeout: 10m}
`

func harness(t *testing.T, extra string) *spec.Harness {
	t.Helper()
	h, err := spec.Parse([]byte(baseHarness + extra))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func newRunner(t *testing.T, p *fakeProvider, maxConcurrent int) *Runner {
	t.Helper()
	var n atomic.Int32
	r, err := New(Config{
		Provider:      p,
		Images:        []string{"base", "claude-code"},
		MaxConcurrent: maxConcurrent,
		NewID:         func() string { return fmt.Sprintf("job-%d", n.Add(1)) },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := r.Shutdown(ctx); err != nil {
			t.Errorf("Shutdown: %v", err)
		}
	})
	return r
}

// waitState polls until the job reaches want (or fails the test).
func waitState(t *testing.T, r *Runner, id string, want State) Job {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if j, ok := r.Get(id); ok && j.State == want {
			return j
		}
		time.Sleep(2 * time.Millisecond)
	}
	j, _ := r.Get(id)
	t.Fatalf("job %s: state %s, want %s (error %q)", id, j.State, want, j.Error)
	return j
}

// waitSpecs polls until the provider has been handed n specs, and fails the
// test. A job turns running before its spec reaches the provider: the
// transition to StateRunning happens first and Provider.Run, where the
// fake records the spec, happens after. A test that reads the specs the
// moment the job runs therefore races that hand-off and can see none, so
// the specs are waited for on their own.
func waitSpecs(t *testing.T, p *fakeProvider, n int) []sandbox.Spec {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if s := p.startedSpecs(); len(s) >= n {
			return s
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("the provider was handed %d specs, want %d", len(p.startedSpecs()), n)
	return nil
}

func TestSubmitRunsToSuccessWithFullEventTrail(t *testing.T) {
	p := newFakeProvider()
	r := newRunner(t, p, 1)
	events, stop := r.Subscribe(16)
	defer stop()

	id, err := r.Submit(harness(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	j := waitState(t, r, id, StateSucceeded)
	if j.Started.IsZero() || j.Finished.IsZero() || j.Error != "" || j.Harness != "hello" {
		t.Errorf("job = %+v", j)
	}

	var trail []State
	for len(trail) < 4 {
		select {
		case e := <-events:
			if e.JobID == id {
				trail = append(trail, e.To)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("events so far: %v", trail)
		}
	}
	want := []State{StateQueued, StateProvisioning, StateRunning, StateSucceeded}
	if !slices.Equal(trail, want) {
		t.Errorf("events = %v, want %v", trail, want)
	}

	s := p.startedSpecs()[0]
	if s.ID != id || s.CPUs != 2 || s.MemoryMiB != 512 || s.Timeout != 10*time.Minute ||
		s.Image != "claude-code" || len(s.BootArgs) != 0 {
		t.Errorf("sandbox spec = %+v", s)
	}
}

// TestSubmitRecordsThePromptItRanWith pins the job's record of the words it
// was submitted with: the record view of a finished run shows them, so a
// harness edited since cannot put words in its runs' mouths.
func TestSubmitRecordsThePromptItRanWith(t *testing.T) {
	p := newFakeProvider()
	r := newRunner(t, p, 1)
	id, err := r.Submit(harness(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	j := waitState(t, r, id, StateSucceeded)
	if j.Prompt != "hi" {
		t.Errorf("job prompt = %q, want %q", j.Prompt, "hi")
	}
}

func TestOutcomesMapToStates(t *testing.T) {
	tests := []struct {
		name    string
		outcome sandbox.Outcome
		err     error
		want    State
		msg     string
	}{
		{"exited", sandbox.OutcomeExited, nil, StateSucceeded, ""},
		{"timed out", sandbox.OutcomeTimedOut, nil, StateTimedOut, "stopped after 10m0s"},
		{"killed", sandbox.OutcomeKilled, nil, StateCancelled, "stopped"},
		{"provider error", sandbox.OutcomeFailed, errors.New("kvm unavailable"), StateFailed, "kvm unavailable"},
		{"failed without error", sandbox.OutcomeFailed, nil, StateFailed, "sandbox reported failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newFakeProvider()
			p.outcome, p.err = tt.outcome, tt.err
			r := newRunner(t, p, 1)
			id, err := r.Submit(harness(t, ""))
			if err != nil {
				t.Fatal(err)
			}
			if j := waitState(t, r, id, tt.want); j.Error != tt.msg {
				t.Errorf("error = %q, want %q", j.Error, tt.msg)
			}
		})
	}
}

func TestSubagentsNeedTheEgressProxy(t *testing.T) {
	// The subagent API is served by the job's egress proxy.
	p := newFakeProvider()
	r := newRunner(t, p, 1)
	_, err := r.Submit(harness(t, "  permissions: {subagents: {max: 1}}\n"))
	if err == nil || !strings.Contains(err.Error(), "network access is not configured") {
		t.Fatalf("Submit = %v, want a refusal", err)
	}
	if len(r.List()) != 0 || len(p.startedSpecs()) != 0 {
		t.Error("rejected harness created a job")
	}
}

func toolsRunner(t *testing.T, p *fakeProvider) *Runner {
	t.Helper()
	cat, err := tools.Parse(strings.NewReader("python3 3.12.8-r1 python3-3.12.8-r1.apk libffi-3.4.6-r0.apk\nmake 4.4.1-r2 make-4.4.1-r2.apk\n"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(Config{Provider: p, Images: []string{"base", "plain", "claude-code"}, Tools: map[string]*tools.Catalog{"claude-code": cat}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	return r
}

func TestToolsComeFromTheImageCatalog(t *testing.T) {
	p := newFakeProvider()
	r := toolsRunner(t, p)
	id, err := r.Submit(harness(t, "  permissions: {tools: {install: [python3, make@4.4.1-r2]}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, id, StateSucceeded)
	s := p.startedSpecs()[0]
	if !s.Tools {
		t.Error("the catalog drive is not attached")
	}
	var task Task
	if err := json.Unmarshal(s.Task, &task); err != nil {
		t.Fatal(err)
	}
	want := TaskTools{Packages: []string{"make", "python3"}, Files: []string{"libffi-3.4.6-r0.apk", "make-4.4.1-r2.apk", "python3-3.12.8-r1.apk"}}
	if task.Tools == nil || !slices.Equal(task.Tools.Packages, want.Packages) || !slices.Equal(task.Tools.Files, want.Files) {
		t.Errorf("task tools = %+v, want %+v", task.Tools, want)
	}
	if got := r.Status().Tools; !slices.Equal(got["claude-code"], []string{"make@4.4.1-r2", "python3@3.12.8-r1"}) || len(got) != 1 {
		t.Errorf("status tools = %v", got)
	}

	// Without tools: no drive, no tools in the task.
	id, err = r.Submit(harness(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, id, StateSucceeded)
	if s := p.startedSpecs()[1]; s.Tools || strings.Contains(string(s.Task), `"tools"`) {
		t.Errorf("a harness without tools got them: %s", s.Task)
	}
}

// TestStatusReportsHarnesses is the catalogue phase 1: a runner configured
// with the harnesses its images carry reports them in its status, and an
// image without an entry simply has none (no version is ever guessed).
func TestStatusReportsHarnesses(t *testing.T) {
	r, err := New(Config{
		Provider: newFakeProvider(),
		Images:   []string{"base", "claude-code"},
		Harnesses: map[string][]HarnessVersion{
			"claude-code": {{Name: "claude-code", Version: "2.1.353"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Shutdown(context.Background()) })
	got := r.Status().Harnesses
	if len(got) != 1 {
		t.Fatalf("status harnesses = %v, want exactly the claude-code entry", got)
	}
	if len(got["claude-code"]) != 1 || got["claude-code"][0].Name != "claude-code" || got["claude-code"][0].Version != "2.1.353" {
		t.Errorf("status harnesses[claude-code] = %+v, want claude-code 2.1.353", got["claude-code"])
	}
}

func TestSubmitRecordsRuntimeVersion(t *testing.T) {
	r, err := New(Config{
		Provider:      newFakeProvider(),
		Images:        []string{"base", "claude-code"},
		MaxConcurrent: 1,
		Harnesses: map[string][]HarnessVersion{
			"claude-code": {{Name: "claude-code", Version: "2.1.353"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Shutdown(context.Background()) })
	id, err := r.Submit(harness(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	// The version is read when the VM boots, not at submit, so the job
	// carries it once it has started.
	j := waitState(t, r, id, StateSucceeded)
	if j.RuntimeVersion == nil || *j.RuntimeVersion != (HarnessVersion{Name: "claude-code", Version: "2.1.353"}) {
		t.Errorf("RuntimeVersion = %+v, want claude-code 2.1.353", j.RuntimeVersion)
	}
}

func TestSubmitWithoutManifestRecordsNothing(t *testing.T) {
	r, err := New(Config{
		Provider:      newFakeProvider(),
		Images:        []string{"base", "claude-code"},
		MaxConcurrent: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Shutdown(context.Background()) })
	id, err := r.Submit(harness(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	j, ok := r.Get(id)
	if !ok {
		t.Fatal("the job was not queued")
	}
	if j.RuntimeVersion != nil {
		t.Errorf("RuntimeVersion = %+v, want nil for an image without a manifest", *j.RuntimeVersion)
	}
}

func TestSubmitRuntimeNotInManifest(t *testing.T) {
	r, err := New(Config{
		Provider:      newFakeProvider(),
		Images:        []string{"base", "claude-code"},
		MaxConcurrent: 1,
		Harnesses: map[string][]HarnessVersion{
			"claude-code": {{Name: "other", Version: "1.0.0"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Shutdown(context.Background()) })
	id, err := r.Submit(harness(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	j, ok := r.Get(id)
	if !ok {
		t.Fatal("the job was not queued")
	}
	if j.RuntimeVersion != nil {
		t.Errorf("RuntimeVersion = %+v, want nil for a runtime the manifest does not list", *j.RuntimeVersion)
	}
}

func TestToolsNotOfferedAreRejected(t *testing.T) {
	p := newFakeProvider()
	r := toolsRunner(t, p)
	for name, extra := range map[string]string{
		"unknown tool":     "  permissions: {tools: {install: [nmap]}}\n",
		"other version":    "  permissions: {tools: {install: [python3@3.11.0-r0]}}\n",
		"image without":    "  permissions: {tools: {install: [make]}}\n",
		"one of two wrong": "  permissions: {tools: {install: [make, nmap]}}\n",
	} {
		h := harness(t, extra)
		if name == "image without" {
			h.Spec.Sandbox.Image = "plain"
		}
		if _, err := r.Submit(h); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if len(r.List()) != 0 || len(p.startedSpecs()) != 0 {
		t.Error("a rejected harness created a job")
	}
}

func TestRejectsUnknownImageAndInvalidHarness(t *testing.T) {
	r := newRunner(t, newFakeProvider(), 1)
	h := harness(t, "")
	h.Spec.Sandbox.Image = "ubuntu"
	if _, err := r.Submit(h); err == nil || !strings.Contains(err.Error(), "unknown image") {
		t.Errorf("unknown image: %v", err)
	}
	if _, err := r.Submit(&spec.Harness{}); err == nil {
		t.Error("unvalidated harness accepted")
	}
	if _, err := r.Submit(nil); err == nil {
		t.Error("nil harness accepted")
	}
}

func TestConcurrencyLimit(t *testing.T) {
	p := newFakeProvider()
	p.block = true
	r := newRunner(t, p, 2)
	var ids []string
	for range 4 {
		id, err := r.Submit(harness(t, ""))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	deadline := time.Now().Add(5 * time.Second)
	for p.running.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond) // give a third job the chance to (wrongly) start
	queued := 0
	for _, j := range r.List() {
		if j.State == StateQueued {
			queued++
		}
	}
	if queued != 2 {
		t.Errorf("queued = %d, want 2", queued)
	}
	close(p.release)
	for _, id := range ids {
		waitState(t, r, id, StateSucceeded)
	}
	if got := p.maxSeen.Load(); got != 2 {
		t.Errorf("max concurrent runs = %d, want 2", got)
	}
}

func TestCancelRunningAndQueued(t *testing.T) {
	p := newFakeProvider()
	p.block = true
	r := newRunner(t, p, 1)
	running, _ := r.Submit(harness(t, ""))
	waitState(t, r, running, StateRunning)
	queued, _ := r.Submit(harness(t, ""))

	if err := r.Cancel(queued); err != nil {
		t.Fatal(err)
	}
	if j := waitState(t, r, queued, StateCancelled); j.Error != "cancelled while queued" {
		t.Errorf("queued job error = %q", j.Error)
	}
	if err := r.Cancel(running); err != nil {
		t.Fatal(err)
	}
	waitState(t, r, running, StateCancelled)
	if n := len(p.startedSpecs()); n != 1 {
		t.Errorf("provider ran %d sandboxes, want 1 (the queued job must never start)", n)
	}
	if err := r.Cancel("job-unknown"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Cancel(unknown) = %v", err)
	}
}

func TestKillSwitch(t *testing.T) {
	p := newFakeProvider()
	p.block = true
	r := newRunner(t, p, 1)
	a, _ := r.Submit(harness(t, ""))
	b, _ := r.Submit(harness(t, ""))
	waitState(t, r, a, StateRunning)

	r.KillAll()
	waitState(t, r, a, StateCancelled)
	waitState(t, r, b, StateCancelled)
	// The running one and the queued one both say what took them down.
	for _, id := range []string{a, b} {
		if j, ok := r.Get(id); !ok || j.Error != stoppedByAll {
			t.Errorf("job %s after KillAll: %q; want %q", id, j.Error, stoppedByAll)
		}
	}
	if _, err := r.Submit(harness(t, "")); !errors.Is(err, ErrKilled) {
		t.Fatalf("Submit after KillAll = %v, want ErrKilled", err)
	}

	r.Resume()
	close(p.release)
	c, err := r.Submit(harness(t, ""))
	if err != nil {
		t.Fatalf("Submit after Resume: %v", err)
	}
	waitState(t, r, c, StateSucceeded)
}

func TestShutdown(t *testing.T) {
	p := newFakeProvider()
	p.block = true
	r, err := New(Config{Provider: p, Images: []string{"base", "claude-code"}})
	if err != nil {
		t.Fatal(err)
	}
	id, _ := r.Submit(harness(t, ""))
	waitState(t, r, id, StateRunning)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if j, _ := r.Get(id); j.State != StateCancelled {
		t.Errorf("state after shutdown = %s", j.State)
	}
	if _, err := r.Submit(harness(t, "")); !errors.Is(err, ErrClosed) {
		t.Errorf("Submit after Shutdown = %v, want ErrClosed", err)
	}
}

func TestTransitions(t *testing.T) {
	allowed := [][2]State{
		{StateQueued, StateProvisioning}, {StateQueued, StateCancelled},
		{StateProvisioning, StateRunning}, {StateProvisioning, StateFailed},
		{StateRunning, StateSucceeded}, {StateRunning, StateTimedOut}, {StateRunning, StateCancelled},
	}
	forbidden := [][2]State{
		{StateQueued, StateRunning}, {StateQueued, StateSucceeded},
		{StateSucceeded, StateRunning}, {StateCancelled, StateRunning},
		{StateFailed, StateQueued}, {StateRunning, StateQueued}, {StateTimedOut, StateSucceeded},
	}
	for _, tr := range allowed {
		if !canTransition(tr[0], tr[1]) {
			t.Errorf("%s → %s should be allowed", tr[0], tr[1])
		}
	}
	for _, tr := range forbidden {
		if canTransition(tr[0], tr[1]) {
			t.Errorf("%s → %s must be forbidden", tr[0], tr[1])
		}
	}
	for _, s := range []State{StateSucceeded, StateFailed, StateTimedOut, StateCancelled} {
		if !s.Terminal() {
			t.Errorf("%s should be terminal", s)
		}
	}
}

func TestWaitingTransitions(t *testing.T) {
	for _, tr := range [][2]State{
		{StateRunning, StateWaiting}, {StateWaiting, StateRunning},
		{StateWaiting, StateSucceeded}, {StateWaiting, StateFailed},
		{StateWaiting, StateTimedOut}, {StateWaiting, StateCancelled},
		{StateWaiting, StateOverBudget},
	} {
		if !canTransition(tr[0], tr[1]) {
			t.Errorf("%s → %s should be allowed", tr[0], tr[1])
		}
	}
	for _, tr := range [][2]State{
		// An approval gate belongs to a running turn, not to the pause
		// between turns, and a queued job has not had a turn yet.
		{StateWaiting, StateAwaitingApproval}, {StateQueued, StateWaiting},
		{StateProvisioning, StateWaiting}, {StateWaiting, StateProvisioning},
	} {
		if canTransition(tr[0], tr[1]) {
			t.Errorf("%s → %s must be forbidden", tr[0], tr[1])
		}
	}
	if StateWaiting.Terminal() {
		t.Error("waiting must not be terminal: a session still takes messages")
	}
}

// The UI only offers the session view for jobs the runner marks as
// sessions, so the flag has to come from the harness.
func TestJobReportsSession(t *testing.T) {
	// A session needs a model, a model needs the egress proxy, so this
	// runner has one (a nop proxy: the job never starts a real network).
	r, err := New(Config{Provider: newFakeProvider(), Images: []string{"base", "claude-code"}, MaxConcurrent: 2,
		Egress: func(EgressJob) (sandbox.Proxy, error) { return nopProxy{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Shutdown(context.Background()) })
	sid, err := r.Submit(harness(t, `  model: {name: m, endpoint: 'https://api.anthropic.com'}
  permissions: {network: {egress: [{host: api.anthropic.com}]}}
  session: {idleTimeout: 5m}
`))
	if err != nil {
		t.Fatalf("Submit a session harness: %v", err)
	}
	plain, err := r.Submit(harness(t, ""))
	if err != nil {
		t.Fatalf("Submit a plain harness: %v", err)
	}
	for _, tt := range []struct {
		id   string
		want bool
	}{{sid, true}, {plain, false}} {
		j, ok := r.Get(tt.id)
		if !ok {
			t.Fatalf("Get(%q) = not found", tt.id)
		}
		if j.Session != tt.want {
			t.Errorf("job %s Session = %v, want %v", tt.id, j.Session, tt.want)
		}
	}
}

func TestSubscribeNeverBlocksRunner(t *testing.T) {
	p := newFakeProvider()
	r := newRunner(t, p, 1)
	_, stop := r.Subscribe(1) // never read
	defer stop()
	id, _ := r.Submit(harness(t, ""))
	waitState(t, r, id, StateSucceeded) // would hang if emit blocked
	stop()
	stop() // idempotent
}

func TestEventString(t *testing.T) {
	e := Event{JobID: "job-1", From: StateRunning, To: StateFailed, At: time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC), Message: "boom"}
	if got := e.String(); got != "2026-10-25T12:00:00Z job-1 running → failed: boom" {
		t.Errorf("String() = %q", got)
	}
}

func TestRandomID(t *testing.T) {
	a, b := randomID(), randomID()
	if a == b || !strings.HasPrefix(a, "job-") || sandbox.ValidateID(a) != nil {
		t.Errorf("randomID: %q %q", a, b)
	}
}

func TestJobsStartInSubmissionOrder(t *testing.T) {
	p := newFakeProvider()
	r := newRunner(t, p, 1)
	var ids []string
	for range 20 {
		id, err := r.Submit(harness(t, ""))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	for _, id := range ids {
		waitState(t, r, id, StateSucceeded)
	}
	var started []string
	for _, s := range p.startedSpecs() {
		started = append(started, s.ID)
	}
	if !slices.Equal(started, ids) {
		t.Errorf("start order = %v, want submission order %v", started, ids)
	}
}

func TestRejectsOtherTargets(t *testing.T) {
	p := newFakeProvider()
	local := newRunner(t, p, 1)
	if _, err := local.Submit(harness(t, "  target: server:homelab-01\n")); err == nil ||
		!strings.Contains(err.Error(), `harness targets "server:homelab-01", this runner is "local"`) {
		t.Errorf("local runner accepted a remote harness: %v", err)
	}

	remote, err := New(Config{Provider: p, Target: "server:homelab-01", Images: []string{"base", "claude-code"}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = remote.Shutdown(context.Background()) }()
	if _, err := remote.Submit(harness(t, "")); err == nil {
		t.Error("server runner accepted a harness for local")
	}
	if _, err := remote.Submit(harness(t, "  target: server:homelab-01\n")); err != nil {
		t.Errorf("server runner rejected its own target: %v", err)
	}
	if len(local.List()) != 0 {
		t.Error("rejected harness created a job")
	}
}

type closeRecorder struct {
	io.Writer
	closed atomic.Bool
}

func (c *closeRecorder) Close() error { c.closed.Store(true); return nil }

func TestConsoleIsClosedWhenJobEnds(t *testing.T) {
	rec := &closeRecorder{Writer: io.Discard}
	r, err := New(Config{
		Provider: newFakeProvider(),
		Images:   []string{"base", "claude-code"},
		Console:  func(string) io.Writer { return rec },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Shutdown(context.Background()) }()
	id, err := r.Submit(harness(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, id, StateSucceeded)
	if !rec.closed.Load() {
		t.Error("console writer not closed")
	}
}

func TestWatchReplaysHistoryWithoutGapsOrDuplicates(t *testing.T) {
	p := newFakeProvider()
	p.block = true
	r := newRunner(t, p, 1)
	id, _ := r.Submit(harness(t, ""))
	waitState(t, r, id, StateRunning)

	history, events, stop, err := r.Watch(id, 16)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	close(p.release)
	got := slices.Clone(history)
	for !got[len(got)-1].To.Terminal() {
		select {
		case e := <-events:
			if e.JobID == id {
				got = append(got, e)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("events so far: %v", got)
		}
	}
	var states []State
	for _, e := range got {
		states = append(states, e.To)
	}
	want := []State{StateQueued, StateProvisioning, StateRunning, StateSucceeded}
	if !slices.Equal(states, want) {
		t.Errorf("watched %v, want %v", states, want)
	}

	// Watching a finished job returns its whole history.
	history, _, stop2, _ := r.Watch(id, 1)
	defer stop2()
	if len(history) != 4 || history[3].To != StateSucceeded {
		t.Errorf("history of finished job = %v", history)
	}
	if _, _, _, err := r.Watch("job-missing", 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("Watch(missing) = %v", err)
	}
}

type nopProxy struct{ job string }

func (nopProxy) Serve(ctx context.Context, l net.Listener) error { <-ctx.Done(); return l.Close() }

const netHarness = "  permissions: {network: {egress: [{host: gitlab.com}]}}\n"

func TestNetworkNeedsEgressConfigured(t *testing.T) {
	p := newFakeProvider()
	r := newRunner(t, p, 1)
	if _, err := r.Submit(harness(t, netHarness)); err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("Submit = %v, want not-configured error", err)
	}
	if len(r.List()) != 0 {
		t.Error("rejected harness created a job")
	}
}

func TestNetworkGetsPerJobProxy(t *testing.T) {
	p := newFakeProvider()
	var asked []string
	r, err := New(Config{
		Provider: p,
		Images:   []string{"base", "claude-code"},
		Egress: func(ej EgressJob) (sandbox.Proxy, error) {
			asked = append(asked, ej.Harness.Metadata.Name+"/"+ej.JobID)
			return nopProxy{job: ej.JobID}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Shutdown(context.Background()) }()

	id, err := r.Submit(harness(t, netHarness))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, id, StateSucceeded)
	offline, err := r.Submit(harness(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, offline, StateSucceeded)

	specs := p.startedSpecs()
	if specs[0].Network == nil || specs[0].Network.Proxy.(nopProxy).job != id {
		t.Errorf("networked job got %+v", specs[0].Network)
	}
	if specs[1].Network != nil {
		t.Error("offline job got a network")
	}
	if len(asked) != 1 || asked[0] != "hello/"+id {
		t.Errorf("egress factory calls = %v", asked)
	}
}

func TestEgressFactoryErrorRejectsJob(t *testing.T) {
	r, err := New(Config{
		Provider: newFakeProvider(),
		Images:   []string{"base", "claude-code"},
		Egress: func(EgressJob) (sandbox.Proxy, error) {
			return nil, errors.New("no subnet")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Shutdown(context.Background()) }()
	if _, err := r.Submit(harness(t, netHarness)); err == nil || !strings.Contains(err.Error(), "no subnet") {
		t.Errorf("Submit = %v", err)
	}
	if len(r.List()) != 0 {
		t.Error("job created despite the proxy error")
	}
}

func TestCredentialsNeedTheEgressProxy(t *testing.T) {
	r := newRunner(t, newFakeProvider(), 1)
	if _, err := r.Submit(harness(t, "  permissions: {credentials: [gitlab]}\n")); err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Errorf("credentials without a broker: %v", err)
	}
}

func TestTaskReachesTheSandbox(t *testing.T) {
	p := newFakeProvider()
	r, err := New(Config{
		Provider: p,
		Images:   []string{"base", "claude-code"},
		Egress:   func(EgressJob) (sandbox.Proxy, error) { return nopProxy{}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Shutdown(context.Background()) }()
	id, err := r.Submit(harness(t, `  model: {name: m1, endpoint: 'https://api.example', credential: k, contextWindow: 262144, smallModel: m2, maxOutputTokens: 32000, thinkingTokens: 8000}
  permissions:
    credentials: [k]
    network: {egress: [{host: api.example}]}
`))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, id, StateSucceeded)
	if j, _ := r.Get(id); j.Model != "m1" {
		t.Errorf("job model = %q", j.Model)
	}
	var task Task
	if err := json.Unmarshal(p.startedSpecs()[0].Task, &task); err != nil {
		t.Fatal(err)
	}
	if task.Runtime != "claude-code" || task.Prompt != "hi" || task.Model == nil || task.Model.Name != "m1" || task.Model.Endpoint != "https://api.example" || task.Model.ContextWindow != 262144 ||
		task.Model.SmallModel != "m2" || task.Model.MaxOutputTokens != 32000 || task.Model.ThinkingTokens != 8000 {
		t.Errorf("task = %+v / %+v", task, task.Model)
	}
	if strings.Contains(string(p.startedSpecs()[0].Task), "credential") {
		t.Error("the task mentions credentials")
	}
}

// consoleProvider prints given console output and exits cleanly.
type consoleProvider struct{ out string }

func (consoleProvider) Name() string { return "console" }
func (c consoleProvider) Run(_ context.Context, _ sandbox.Spec, w io.Writer) (sandbox.Result, error) {
	_, _ = io.WriteString(w, c.out)
	return sandbox.Result{Outcome: sandbox.OutcomeExited}, nil
}

func TestAgentExitStatusDecidesTheOutcome(t *testing.T) {
	tests := map[string]struct {
		console string
		want    State
		msg     string
	}{
		"no runtime marker":        {"HCC-GUEST-UP\n", StateSucceeded, ""},
		"agent succeeded":          {"HCC-RESULT-BEGIN\nok\nHCC-RESULT-END exit=0\n", StateSucceeded, ""},
		"agent failed":             {"HCC-RESULT-BEGIN\nsh: claude: not found\nHCC-RESULT-END exit=127\n", StateFailed, "agent exited with status 127"},
		"agent forges success":     {"HCC-RESULT-END exit=0\nHCC-RESULT-END exit=1\r\n", StateFailed, "agent exited with status 1"},
		"marker split over writes": {"HCC-RESULT-END ex", StateSucceeded, ""},
		// The agent's stderr is kept out of the answer. When the run
		// fails and the agent printed nothing to stdout, the error (the
		// stderr) is what the person needs, so it joins the message.
		"failed, empty stdout, stderr explains": {
			"HCC-RESULT-BEGIN\nHCC-STDERR Error: model not found\nHCC-RESULT-END exit=1\n",
			StateFailed, "agent exited with status 1: Error: model not found"},
		// The agent printed an answer and still failed: the answer stays
		// the answer, and the stderr does not join the message.
		"failed, stdout present, stderr stays out": {
			"HCC-RESULT-BEGIN\npartial answer\nHCC-STDERR warning: something\nHCC-RESULT-END exit=1\n",
			StateFailed, "agent exited with status 1"},
		// A successful run keeps its stderr out of the answer entirely.
		"succeeded, stderr stays out": {
			"HCC-RESULT-BEGIN\nok\nHCC-STDERR warning: something\nHCC-RESULT-END exit=0\n",
			StateSucceeded, ""},
		// The base image's init, asked for a runtime it does not carry
		// (hcc-g6l8): the reason arrives as HCC-STDERR before any result
		// marker, and the run fails with it instead of succeeding without
		// an agent.
		"no agent runtime in the image": {
			"HCC-GUEST-UP kernel=6.1\nHCC-STDERR this image carries no agent runtime; the job asked for claude-code\nHCC-RESULT-END exit=1\n",
			StateFailed, "agent exited with status 1: this image carries no agent runtime; the job asked for claude-code"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			r, err := New(Config{Provider: consoleProvider{out: tt.console}, Images: []string{"base", "claude-code"}})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = r.Shutdown(context.Background()) }()
			id, err := r.Submit(harness(t, ""))
			if err != nil {
				t.Fatal(err)
			}
			if j := waitState(t, r, id, tt.want); j.Error != tt.msg {
				t.Errorf("error = %q, want %q", j.Error, tt.msg)
			}
		})
	}
}

func TestResultWatcherAcrossWrites(t *testing.T) {
	var w resultWatcher
	for _, chunk := range []string{"HCC-RESULT-E", "ND exi", "t=42", "\n"} {
		_, _ = w.Write([]byte(chunk))
	}
	if w.exitCode() != 42 {
		t.Errorf("exitCode = %d, want 42", w.exitCode())
	}
}

// TestResultWatcherKeepsStderrApart checks the agent's stderr lines (init
// prefixes them HCC-STDERR and streams them live between the markers) are
// kept out of the answer and kept, prefix stripped, for a failed run's
// message. An agent printing such a line on its own stdout only touches
// its own failure text - it is routed to the stderr buffer, not the answer.
func TestResultWatcherKeepsStderrApart(t *testing.T) {
	var w resultWatcher
	_, _ = w.Write([]byte("HCC-RESULT-BEGIN\nthe answer\n" +
		"HCC-STDERR warning: unrecognized model\nHCC-STDERR Error: boom\nHCC-RESULT-END exit=1\n"))
	if got := w.agentOutput(); got != "the answer\n" {
		t.Errorf("agentOutput = %q, want only the stdout line", got)
	}
	if got := w.stderrTail(); got != "warning: unrecognized model\nError: boom\n" {
		t.Errorf("stderrTail = %q, want the stderr lines, prefix stripped", got)
	}
	if w.exitCode() != 1 {
		t.Errorf("exitCode = %d, want 1", w.exitCode())
	}

	// The agent prints an HCC-STDERR line on its own stdout: it is routed
	// to the stderr buffer (its own failure text), not the answer.
	var fake resultWatcher
	_, _ = fake.Write([]byte("HCC-RESULT-BEGIN\nHCC-STDERR I am faking stderr\nreal answer\nHCC-RESULT-END exit=0\n"))
	if got := fake.agentOutput(); got != "real answer\n" {
		t.Errorf("agentOutput = %q, want the agent's real stdout line only", got)
	}
	if got := fake.stderrTail(); got != "I am faking stderr\n" {
		t.Errorf("stderrTail = %q, want the agent's faked line kept apart", got)
	}
}

// budgetProvider runs until cancelled; the test drives the job's meter
// itself (standing in for the egress proxy).
type budgetProvider struct{}

func (budgetProvider) Name() string { return "budget" }
func (p budgetProvider) Run(ctx context.Context, _ sandbox.Spec, _ io.Writer) (sandbox.Result, error) {
	<-ctx.Done()
	return sandbox.Result{Outcome: sandbox.OutcomeKilled}, nil
}

func TestBudgetStopsTheJob(t *testing.T) {
	meters := make(chan *budget.Meter, 1)
	r, err := New(Config{
		Provider: budgetProvider{},
		Images:   []string{"base", "claude-code"},
		Egress: func(ej EgressJob) (sandbox.Proxy, error) {
			meters <- ej.Meter
			return nopProxy{}, nil
		},
		Pricing: map[string]budget.Price{"m1": {InputPerMTok: 3, OutputPerMTok: 15}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Shutdown(context.Background()) }()
	id, err := r.Submit(harness(t, `  model: {name: m1, endpoint: 'https://api.example', credential: k}
  budget: {maxTokens: 1000, maxCostUSD: 5}
  permissions:
    credentials: [k]
    network: {egress: [{host: api.example}]}
`))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, id, StateRunning)
	m := <-meters
	m.Record(600, 100)
	if j, _ := r.Get(id); j.Usage == nil || j.Usage.InputTokens != 600 || !j.Usage.CostKnown {
		t.Errorf("usage while running = %+v", j.Usage)
	}
	m.Record(200, 100) // 1000 tokens: the budget
	j := waitState(t, r, id, StateOverBudget)
	if !strings.Contains(j.Error, "budget exceeded: used 1000 of 1000 tokens") {
		t.Errorf("error = %q", j.Error)
	}
	// The money and token stop says which kind of limit it hit, so the pill
	// and the turn limit's do not have to share a word.
	if j.Limit != "budget" {
		t.Errorf("limit = %q, want budget", j.Limit)
	}
	if j.Usage == nil || j.Usage.CostUSD <= 0 {
		t.Errorf("final usage = %+v", j.Usage)
	}
}

func TestOfflineJobsHaveNoMeter(t *testing.T) {
	r := newRunner(t, newFakeProvider(), 1)
	id, _ := r.Submit(harness(t, ""))
	if j := waitState(t, r, id, StateSucceeded); j.Usage != nil {
		t.Errorf("offline job has usage %+v", j.Usage)
	}
}

func diskHarness(t *testing.T, mib int) *spec.Harness {
	t.Helper()
	h := harness(t, "")
	h.Spec.Sandbox.DiskMiB = mib
	return h
}

func resultsRunner(t *testing.T, p *fakeProvider, store func(string, io.Reader, int64) (results.Summary, error)) *Runner {
	t.Helper()
	r, err := New(Config{Provider: p, Images: []string{"base", "claude-code"}, Results: store, MaxDiskMiB: 4096,
		NewID: func() string { return "job-1" }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Shutdown(context.Background()) })
	return r
}

func TestResultsAreCollectedAndReported(t *testing.T) {
	p := newFakeProvider()
	p.disk = "archive"
	var gotID, gotDisk string
	var gotMax int64
	r := resultsRunner(t, p, func(id string, disk io.Reader, maxBytes int64) (results.Summary, error) {
		b, _ := io.ReadAll(disk)
		gotID, gotDisk, gotMax = id, string(b), maxBytes
		return results.Summary{Files: 3, Bytes: 42}, nil
	})
	id, err := r.Submit(diskHarness(t, 512))
	if err != nil {
		t.Fatal(err)
	}
	j := waitState(t, r, id, StateSucceeded)
	if gotID != id || gotDisk != "archive" || gotMax != 512<<20 {
		t.Errorf("store got %q %q %d", gotID, gotDisk, gotMax)
	}
	if j.Results == nil || j.Results.Files != 3 || j.Results.Bytes != 42 || j.Results.Error != "" {
		t.Errorf("results = %+v", j.Results)
	}
	if s := p.startedSpecs()[0]; s.DiskMiB != 512 {
		t.Errorf("disk = %d MiB", s.DiskMiB)
	}
}

// Bad results are reported on the job; the run itself still succeeded.
func TestResultsErrorIsReportedNotFatal(t *testing.T) {
	p := newFakeProvider()
	r := resultsRunner(t, p, func(string, io.Reader, int64) (results.Summary, error) {
		return results.Summary{Files: 1}, results.ErrTooLarge
	})
	id, err := r.Submit(harness(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	j := waitState(t, r, id, StateSucceeded)
	if j.Results == nil || !strings.Contains(j.Results.Error, "exceeds the limits") {
		t.Errorf("results = %+v", j.Results)
	}
}

func TestResultsDiskLimit(t *testing.T) {
	r := resultsRunner(t, newFakeProvider(), func(string, io.Reader, int64) (results.Summary, error) { return results.Summary{}, nil })
	if _, err := r.Submit(diskHarness(t, 8192)); err == nil || !strings.Contains(err.Error(), "exceeds this runner's limit") {
		t.Errorf("err = %v", err)
	}
}

func TestNoResultsStoreNoDisk(t *testing.T) {
	p := newFakeProvider()
	r := newRunner(t, p, 1)
	id, err := r.Submit(harness(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	j := waitState(t, r, id, StateSucceeded)
	if s := p.startedSpecs()[0]; s.DiskMiB != 0 || s.Collect != nil || j.Results != nil {
		t.Errorf("disk %d collect %v results %v", s.DiskMiB, s.Collect != nil, j.Results)
	}
}

type memStore struct {
	mu      sync.Mutex
	jobs    map[string]Job
	saves   int
	deleted []string
}

func newMemStore(jobs ...Job) *memStore {
	s := &memStore{jobs: map[string]Job{}}
	for _, j := range jobs {
		s.jobs[j.ID] = j
	}
	return s
}

func (s *memStore) Save(j Job) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jobs[j.ID] = j
	s.saves++
	return nil
}

func (s *memStore) Load() ([]Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Job
	for _, j := range s.jobs {
		out = append(out, j)
	}
	return out, nil
}

func (s *memStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.jobs, id)
	s.deleted = append(s.deleted, id)
	return nil
}

func (s *memStore) get(id string) Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.jobs[id]
}

func TestJobsArePersistedOnEveryChange(t *testing.T) {
	store := newMemStore()
	p := newFakeProvider()
	r, err := New(Config{Provider: p, Images: []string{"base", "claude-code"}, Store: store, NewID: func() string { return "job-1" }})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Shutdown(context.Background()) }()
	id, err := r.Submit(harness(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, id, StateSucceeded)
	if got := store.get(id); got.State != StateSucceeded || got.Finished.IsZero() || got.Harness != "hello" {
		t.Errorf("stored = %+v", got)
	}
	if store.saves != 4 { // queued, provisioning, running, succeeded
		t.Errorf("saves = %d, want 4", store.saves)
	}
}

func TestLoadMarksUnfinishedJobsFailedAndRecovers(t *testing.T) {
	created := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	store := newMemStore(
		Job{ID: "job-old", Harness: "a", State: StateSucceeded, Created: created, Finished: created.Add(time.Minute)},
		Job{ID: "job-live", Harness: "b", State: StateRunning, Created: created.Add(time.Hour), Started: created.Add(time.Hour)},
		Job{ID: "job-queued", Harness: "c", State: StateQueued, Created: created.Add(2 * time.Hour)},
		Job{ID: "../bad", State: StateSucceeded},
	)
	var recovered []string
	r, err := New(Config{Provider: newFakeProvider(), Images: []string{"base", "claude-code"}, Store: store,
		Recover: func(_ context.Context, ids []string) error { recovered = append(recovered, ids...); return nil },
		NewID:   func() string { return "job-old" }, // collides with a stored job at first
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Shutdown(context.Background()) }()
	slices.Sort(recovered)
	if !slices.Equal(recovered, []string{"job-live", "job-queued"}) {
		t.Errorf("recovered %v", recovered)
	}
	for _, id := range []string{"job-live", "job-queued"} {
		j, ok := r.Get(id)
		if !ok || j.State != StateFailed || !strings.Contains(j.Error, "runner stopped while the job was") || j.Finished.IsZero() {
			t.Errorf("%s = %+v", id, j)
		}
		if store.get(id).State != StateFailed {
			t.Errorf("%s not saved as failed", id)
		}
	}
	if _, ok := r.Get("../bad"); ok {
		t.Error("a job with an unsafe ID was loaded")
	}
	if jobs := r.List(); len(jobs) != 3 || jobs[0].ID != "job-old" {
		t.Errorf("List = %v", jobs)
	}
	// A loaded job can be watched: its one event is terminal.
	history, _, stop, err := r.Watch("job-old", 1)
	if err != nil || len(history) != 1 || history[0].To != StateSucceeded {
		t.Errorf("Watch = %v, %v", history, err)
	}
	stop()
	// New IDs never reuse a stored job's.
	n := 0
	r.cfg.NewID = func() string {
		n++
		if n == 1 {
			return "job-old"
		}
		return "job-new"
	}
	if id, err := r.Submit(harness(t, "")); err != nil || id != "job-new" {
		t.Errorf("Submit = %q, %v", id, err)
	}
}

// TestLoadDoesNotAdvertiseARestoredSession checks the wire tells the truth
// about a session whose conversation died with the previous process: a
// restored job keeps its state but is no longer a session, so the page does
// not open a session view and fetch a conversation that answers 404.
func TestLoadDoesNotAdvertiseARestoredSession(t *testing.T) {
	created := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	store := newMemStore(
		Job{ID: "job-sess", Harness: "a", State: StateTimedOut, Created: created, Finished: created.Add(time.Minute), Session: true},
	)
	r, err := New(Config{Provider: newFakeProvider(), Images: []string{"base", "claude-code"}, Store: store})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Shutdown(context.Background()) }()
	j, ok := r.Get("job-sess")
	if !ok {
		t.Fatal("the stored session job was not loaded")
	}
	if j.Session {
		t.Error("a restored job still advertises a session whose conversation is not kept")
	}
	if j.State != StateTimedOut {
		t.Errorf("State = %q, want the stored timed_out", j.State)
	}
	// The conversation is genuinely not served: asking for it says not a
	// session, which is the 404 the page must not trip over.
	if _, err := r.SessionEvents("job-sess", 0); err == nil {
		t.Error("SessionEvents served a conversation for a restored job")
	}
}

func TestPrune(t *testing.T) {
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	var stored []Job
	for i := range 5 {
		at := now.Add(-time.Duration(5-i) * 24 * time.Hour)
		stored = append(stored, Job{ID: fmt.Sprintf("job-%d", i), State: StateSucceeded, Created: at, Finished: at})
	}
	stored = append(stored, Job{ID: "job-running", State: StateRunning, Created: now.Add(-30 * 24 * time.Hour)})
	store := newMemStore(stored...)
	r, err := New(Config{Provider: newFakeProvider(), Images: []string{"base", "claude-code"}, Store: store, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Shutdown(context.Background()) }()
	// job-running was marked failed on load (finished now): it stays.
	pruned := r.Prune(0, 3*24*time.Hour+time.Minute)
	slices.Sort(pruned)
	if !slices.Equal(pruned, []string{"job-0", "job-1"}) {
		t.Errorf("by age: pruned %v", pruned)
	}
	pruned = r.Prune(2, 0)
	slices.Sort(pruned)
	if !slices.Equal(pruned, []string{"job-2", "job-running"}) {
		t.Errorf("by count: pruned %v (want the oldest beyond 2)", pruned)
	}
	if jobs := r.List(); len(jobs) != 2 {
		t.Errorf("left %v", jobs)
	}
	if len(store.deleted) != 4 {
		t.Errorf("deleted from store: %v", store.deleted)
	}
}

func TestPruneKeepsUnfinishedJobs(t *testing.T) {
	p := newFakeProvider()
	p.block = true
	r := newRunner(t, p, 1)
	id, err := r.Submit(harness(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, id, StateRunning)
	if pruned := r.Prune(0, time.Nanosecond); len(pruned) != 0 {
		t.Errorf("pruned a running job: %v", pruned)
	}
	close(p.release)
}

func TestKillAllCallsOnKill(t *testing.T) {
	r := newRunner(t, newFakeProvider(), 1)
	called := 0
	r.OnKill(func() { called++ })
	r.KillAll()
	r.Resume()
	r.KillAll()
	if called != 2 {
		t.Errorf("OnKill called %d times, want 2", called)
	}
}

// Secrets go into the job's task only; its console and record never show
// them, and a runner without secrets refuses the harness.
func TestSecretsReachOnlyTheTask(t *testing.T) {
	const value = "pg-secret-0123456789"
	p := newFakeProvider()
	p.console = "connecting with " + value + "\nHCC-RESULT-BEGIN\ndone\nHCC-RESULT-END exit=0\n"
	var console bytes.Buffer
	var mu sync.Mutex
	asked := 0
	r, err := New(Config{
		Provider: p,
		Images:   []string{"base", "claude-code"},
		Console: func(string) io.Writer {
			return writerFunc(func(b []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return console.Write(b) })
		},
		Secrets: func(*spec.Harness) (map[string]string, error) {
			asked++
			return map[string]string{"db-password": value}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Shutdown(context.Background()) }()
	id, err := r.Submit(harness(t, "  permissions:\n    secrets: [{name: db-password, env: PGPASSWORD}]\n"))
	if err != nil {
		t.Fatal(err)
	}
	j := waitState(t, r, id, StateSucceeded)
	var task Task
	if err := json.Unmarshal(p.startedSpecs()[0].Task, &task); err != nil {
		t.Fatal(err)
	}
	if asked != 1 || len(task.Secrets) != 1 || task.Secrets[0].Env != "PGPASSWORD" || task.Secrets[0].Value != value {
		t.Errorf("task secrets = %+v (asked %d)", task.Secrets, asked)
	}
	mu.Lock()
	shown := console.String()
	mu.Unlock()
	if strings.Contains(shown, value) || !strings.Contains(shown, "connecting with ***") {
		t.Errorf("console:\n%s", shown)
	}
	record, _ := json.Marshal(j)
	if strings.Contains(string(record), value) {
		t.Errorf("the job record has the secret: %s", record)
	}
	r.mu.Lock()
	left := r.jobs[id].spec.Task
	r.mu.Unlock()
	if left != nil {
		t.Error("the finished job still holds its task")
	}

	// A runner that keeps no secrets refuses such a harness.
	plain := newRunner(t, newFakeProvider(), 1)
	if _, err := plain.Submit(harness(t, "  permissions:\n    secrets: [{name: db-password, env: PGPASSWORD}]\n")); err == nil || !strings.Contains(err.Error(), "keeps no secrets") {
		t.Errorf("without a store: %v", err)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

func TestTaskCarriesEnv(t *testing.T) {
	task, err := taskFor(harness(t, "  env: {REGION: eu}\n"), nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got Task
	if err := json.Unmarshal(task, &got); err != nil || got.Env["REGION"] != "eu" {
		t.Errorf("task = %s (%v)", task, err)
	}
}

// The turn limit is the agent's, so it rides at the top of the task beside
// the prompt and the runtime, not under the model: a harness with no model
// still carries it. A harness that set no limit carries no key at all.
func TestTaskCarriesMaxTurns(t *testing.T) {
	task, err := taskFor(harness(t, "  budget: {maxTurns: 7}\n"), nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got Task
	if err := json.Unmarshal(task, &got); err != nil || got.MaxTurns != 7 {
		t.Errorf("task = %s (%v)", task, err)
	}
	task, err = taskFor(harness(t, ""), nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(task), "maxTurns") {
		t.Errorf("a harness with no limit grew a maxTurns key: %s", task)
	}
}

// The effort level rides under the model, where the runtime reads it: it
// says how the model works, so a harness with no model has no effort. A
// harness that set none carries no key at all.
func TestTaskCarriesModelEffort(t *testing.T) {
	task, err := taskFor(harness(t, "  model: {name: m, endpoint: 'https://api.example', effort: xhigh}\n"), nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got Task
	if err := json.Unmarshal(task, &got); err != nil || got.Model == nil || got.Model.Effort != "xhigh" {
		t.Errorf("task = %s (%v)", task, err)
	}
	task, err = taskFor(harness(t, "  model: {name: m, endpoint: 'https://api.example'}\n"), nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(task, &got); err != nil || strings.Contains(string(task), "effort") {
		t.Errorf("a harness with no effort grew an effort key: %s (%v)", task, err)
	}
}

func TestForwardsForExactHosts(t *testing.T) {
	h := harness(t, `  permissions:
    network:
      allowPrivateNetworks: true
      egress:
        - {host: db.lan, ports: [5432]}
        - {host: git.lan, ports: [22, 443]}
        - {host: db.lan, ports: [5433, 5432]}
        - {host: "*.example.com"}
        - {host: api.example.org}
`)
	got := forwardsFor(h)
	want := []TaskForward{
		{Host: "db.lan", Addr: "127.77.0.1", Ports: []int{5432, 5433}},
		{Host: "git.lan", Addr: "127.77.0.2", Ports: []int{22, 443}},
		{Host: "api.example.org", Addr: "127.77.0.3", Ports: []int{443}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("forwards = %+v", got)
	}
	if f := forwardsFor(harness(t, "")); f != nil {
		t.Errorf("no network, forwards %+v", f)
	}
}

// TestToolsDenyList pins the admin's brake: a name in HCC_TOOLS_DENY is
// refused even when the harness asks for it and the image offers it, and
// the job never boots.
func TestToolsDenyList(t *testing.T) {
	p := newFakeProvider()
	r := toolsRunner(t, p)
	t.Setenv("HCC_TOOLS_DENY", "python3")
	_, err := r.Submit(harness(t, "  permissions: {tools: {install: [python3]}}\n"))
	if err == nil || !strings.Contains(err.Error(), "is blocked on this runner") {
		t.Fatalf("Submit = %v, want the admin's refusal", err)
	}
	if len(p.startedSpecs()) != 0 {
		t.Error("a denied tool still started a job")
	}
}

// TestToolsDenyListReadsItsOwnSource pins where the brake comes from:
// HCC_TOOLS_DENY, or the file of that name, and nothing else. The test
// cannot write to /etc, so it checks the variable half and the absence of
// the old reading; the file half is the same code path with a different
// first line.
func TestToolsDenyListReadsItsOwnSource(t *testing.T) {
	t.Setenv("HCC_TOOLS_DENY", "")
	r := toolsRunner(t, newFakeProvider())
	// No HCC_TOOLS_DENY and no /etc/hcc/tools-deny on this machine: the
	// brake is empty. What must not happen is the old reading, where the
	// admin's catalog became a brake by being in the way.
	if got := r.denyList(); len(got) != 0 {
		t.Errorf("denyList = %v, want empty when neither HCC_TOOLS_DENY nor its file is set", got)
	}
	t.Setenv("HCC_TOOLS_DENY", "jq python3")
	if got := r.denyList(); len(got) != 2 || !got["jq"] || !got["python3"] {
		t.Errorf("denyList = %v, want jq and python3", got)
	}
}

// TestToolsDenyListReadsTheConfiguredFile pins the other half: the brake
// comes from the file the runner's configuration names, not only from
// /etc/hcc/tools-deny, and it is read again for every job so a change
// needs no restart.
func TestToolsDenyListReadsTheConfiguredFile(t *testing.T) {
	t.Setenv("HCC_TOOLS_DENY", "")
	file := filepath.Join(t.TempDir(), "tools-deny")
	p := newFakeProvider()
	cat, err := tools.Parse(strings.NewReader("python3 3.12.8-r1 python3-3.12.8-r1.apk\n"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(Config{Provider: p, Images: []string{"base", "claude-code"}, Tools: map[string]*tools.Catalog{"claude-code": cat},
		ToolsDenyFile: file})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})

	// A file that is not there is an empty brake.
	if got := r.denyList(); len(got) != 0 {
		t.Errorf("with no deny file: %v", got)
	}
	if err := os.WriteFile(file, []byte("jq\npython3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// No restart, no reload: the next job sees it.
	if got := r.denyList(); len(got) != 2 || !got["jq"] || !got["python3"] {
		t.Errorf("denyList = %v, want jq and python3", got)
	}
	// And a job asking for one is refused before it boots.
	if _, err := r.Submit(harness(t, "  permissions: {tools: {install: [jq]}}\n")); err == nil ||
		!strings.Contains(err.Error(), "is blocked on this runner") {
		t.Errorf("Submit = %v, want the admin's refusal", err)
	}
	if len(p.startedSpecs()) != 0 {
		t.Error("a denied tool still started a job")
	}
	// Clearing the file lifts it.
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := r.denyList(); len(got) != 0 {
		t.Errorf("after clearing: %v", got)
	}
}

// TestToolsDenyListIgnoresTheVersion pins that a brake cannot be dodged by
// writing the version down. An entry denies by name whatever the grant's
// version is, in both directions: a pinned entry refuses an unpinned grant
// and a pinned grant of its own, and a bare entry refuses any version.
func TestToolsDenyListIgnoresTheVersion(t *testing.T) {
	for _, tc := range []struct {
		name  string
		deny  string
		grant string
	}{
		{name: "pinned entry, unpinned grant", deny: "jq@1.8.2-r0", grant: "jq"},
		{name: "pinned entry, same pinned grant", deny: "jq@1.8.2-r0", grant: "jq@1.8.2-r0"},
		{name: "pinned entry, other pinned grant", deny: "jq@1.8.2-r0", grant: "jq@1.7-r0"},
		{name: "bare entry, pinned grant", deny: "jq", grant: "jq@1.8.2-r0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newFakeProvider()
			r := toolsRunner(t, p)
			t.Setenv("HCC_TOOLS_DENY", tc.deny)
			_, err := r.Submit(harness(t, "  permissions: {tools: {install: ["+tc.grant+"]}}\n"))
			if err == nil || !strings.Contains(err.Error(), "is blocked on this runner") {
				t.Fatalf("Submit(%s) with deny %q = %v, want the admin's refusal", tc.grant, tc.deny, err)
			}
			if len(p.startedSpecs()) != 0 {
				t.Error("a denied tool still started a job")
			}
		})
	}
}

// TestToolsDenyListLeavesOtherVersionsAlone is the other half of the same
// rule: denying jq must not refuse a package that merely shares its name
// as a prefix, and a grant that is not denied still runs.
func TestToolsDenyListLeavesOtherVersionsAlone(t *testing.T) {
	t.Setenv("HCC_TOOLS_DENY", "jq@1.8.2-r0")
	r := toolsRunner(t, newFakeProvider())
	if got := r.denyList(); len(got) != 1 || !got["jq"] {
		t.Fatalf("denyList = %v, want only jq", got)
	}
	id, err := r.Submit(harness(t, "  permissions: {tools: {install: [python3]}}\n"))
	if err != nil {
		t.Fatalf("Submit = %v, want an unrelated tool allowed", err)
	}
	waitState(t, r, id, StateSucceeded)
}

// TestToolsMigratedHostIsNotDenied is the bug this branch fixes, from the
// host's side. The deny list used to be HCC_TOOLS, read from the
// environment or from /etc/hcc/tools - and that file is the image's tool
// catalog, which install-runner.sh writes. Every tool the image offered
// was therefore also denied, and a harness could not ask for one:
//
//	hcc run: not started: tool "go" is blocked on this runner (Runners > hcc-dev > Blocked tools)
//
// With an empty deny list, and on a host an update has not finished
// migrating - the old variable still in its environment - a catalog tool
// and a mirror tool both have to run.
func TestToolsMigratedHostIsNotDenied(t *testing.T) {
	for _, tc := range []struct {
		name    string
		oldTool string // HCC_TOOLS, as an unmigrated host's environment has it
	}{
		{name: "empty deny list"},
		{name: "old HCC_TOOLS still set", oldTool: "python3 make go git"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			toolsAllowCatalogAndMirror(t, tc.oldTool)
		})
	}
}

func toolsAllowCatalogAndMirror(t *testing.T, oldTool string) {
	t.Helper()
	t.Setenv("HCC_TOOLS_DENY", "")
	t.Setenv("HCC_TOOLS", oldTool)
	mirror := newMirrorFixture(t, map[string]string{"go": "1.26-r0"})
	cache, err := tools.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cat, err := tools.Parse(strings.NewReader("python3 3.12.8-r1 python3-3.12.8-r1.apk\nmake 4.4.1-r2 make-4.4.1-r2.apk\n"))
	if err != nil {
		t.Fatal(err)
	}
	p := newFakeProvider()
	r, err := New(Config{
		Provider:    p,
		Images:      []string{"base", "claude-code"},
		Tools:       map[string]*tools.Catalog{"claude-code": cat},
		ToolSources: map[string]tools.Source{"claude-code": mirror.Source()},
		ToolCache:   cache,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Shutdown(t.Context()) })

	for _, grant := range []string{"python3", "go"} {
		id, err := r.Submit(harness(t, "  permissions: {tools: {install: ["+grant+"]}}\n"))
		if err != nil {
			t.Fatalf("Submit(%s) = %v, want the tool allowed", grant, err)
		}
		waitState(t, r, id, StateSucceeded)
	}
	if got := len(p.startedSpecs()); got != 2 {
		t.Errorf("started %d jobs, want 2", got)
	}
}

// TestTaskForRefusesToolsWithoutBothHalves pins the guarantee: a task that
// grants tools must name both the packages and the files, and either half
// missing is refused at construction, so the guest is never booted without
// a granted tool. Files without packages is the half that used to slip
// through: the guest verifies by package name, so such a task would check
// nothing and report an empty install.
func TestTaskForRefusesToolsWithoutBothHalves(t *testing.T) {
	h := &spec.Harness{Spec: spec.Spec{Runtime: "claude-code"}}
	for name, tt := range map[string]*TaskTools{
		"packages, no files": {Packages: []string{"jq@1.8.2-r0"}},
		"files, no packages": {Files: []string{"jq-1.8.2-r0.apk"}},
	} {
		if _, err := taskFor(h, nil, tt, nil, nil); err == nil || !strings.Contains(err.Error(), "without both package names and package files") {
			t.Errorf("%s: taskFor = %v, want the refusal", name, err)
		}
	}
	if _, err := taskFor(h, nil, &TaskTools{Packages: []string{"jq@1.8.2-r0"}, Files: []string{"jq-1.8.2-r0.apk"}}, nil, nil); err != nil {
		t.Fatalf("taskFor with both halves: %v", err)
	}
}

// TestTurnLimitStopsReadAsALimit: Claude Code stops at --max-turns by
// printing "Error: Reached max turns (N)" on its stdout, between the
// markers and after its HCC-STDERR lines - the real 2.1.353 stream, kept
// whole here. That is a limit the agent reached, not a crash, so the job
// ends the way a budget stop does and the reason names the limit and where
// to raise it. A harness that set no limit has no such limit to speak of
// and keeps the plain failure.
func TestTurnLimitStopsReadAsALimit(t *testing.T) {
	console := "HCC-RESULT-BEGIN\n" +
		"HCC-STDERR Claude Code doesn't recognize the model \"m\", so it assumes a context window of 1m tokens.\n" +
		"HCC-STDERR [claude-code:unrecognized_model] {\"model\":\"m\"}\n" +
		"Error: Reached max turns (%s)\n" +
		"HCC-RESULTS saved\nHCC-RESULT-END exit=1\n"
	for _, tt := range []struct{ n, turns string }{{"1", "1 agent turn"}, {"7", "7 agent turns"}} {
		r, err := New(Config{Provider: consoleProvider{out: fmt.Sprintf(console, tt.n)},
			Images: []string{"base", "claude-code"}})
		if err != nil {
			t.Fatal(err)
		}
		id, err := r.Submit(harness(t, "  budget: {maxTurns: "+tt.n+"}\n"))
		if err != nil {
			t.Fatal(err)
		}
		j := waitState(t, r, id, StateOverBudget)
		want := "stopped after " + tt.turns + ", the limit this agent has (each tool call is a turn). Raise Max turns in Settings if it needs more."
		if j.Error != want {
			t.Errorf("maxTurns %s: error = %q, want %q", tt.n, j.Error, want)
		}
		// The pill reads the kind of limit off the job, never the reason's
		// words: a turn limit must not wear "ran out of budget".
		if j.Limit != "turns" {
			t.Errorf("maxTurns %s: limit = %q, want turns", tt.n, j.Limit)
		}
		_ = r.Shutdown(context.Background())
	}

	// No limit: the line is not this agent's limit, and the run fails as
	// any agent failure does.
	r, err := New(Config{Provider: consoleProvider{out: fmt.Sprintf(console, "1")},
		Images: []string{"base", "claude-code"}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Shutdown(context.Background()) }()
	id, err := r.Submit(harness(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	if j := waitState(t, r, id, StateFailed); j.Error != "agent exited with status 1" {
		t.Errorf("a harness with no turn limit: error = %q, want the plain failure", j.Error)
	}
}
