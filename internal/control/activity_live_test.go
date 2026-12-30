package control

import (
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// The test the fake streams could not be: a real runner.Runner behind
// the real runnerd server on a socket, the real watcher on it, one job
// through its states with real egress decisions, all while the stream
// is open - and then the list the page would show, read as a person
// would. The fake-runner tests feed lines they wrote themselves; this
// one reads what the runner actually sends.

type liveProvider struct{}

func (liveProvider) Name() string { return "test" }

func (liveProvider) Run(ctx context.Context, _ sandbox.Spec, console io.Writer) (sandbox.Result, error) {
	_, _ = io.WriteString(console, "guest says hello\n")
	<-ctx.Done() // the job runs until it is killed
	return sandbox.Result{Outcome: sandbox.OutcomeKilled}, nil
}

type liveProxy struct{}

func (liveProxy) Serve(ctx context.Context, l net.Listener) error { <-ctx.Done(); return l.Close() }

const liveHarnessDoc = `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: act-live}
spec:
  runtime: claude-code
  prompt: hi
  sandbox: {memoryMiB: 256}
  permissions:
    network:
      egress:
        - host: api.example.org
`

func TestActivityWatcherRealRunner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix sockets")
	}
	// Short path: the socket needs to fit sun_path.
	dir, err := os.MkdirTemp("/tmp", "hccw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	state := filepath.Join(dir, "state")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	var mu sync.Mutex
	var ej *runner.EgressJob
	r, err := runner.New(runner.Config{
		Provider:      liveProvider{},
		Images:        []string{"claude-code"},
		MaxConcurrent: 2,
		Console:       runnerd.ConsoleFunc(state, log),
		Results:       runnerd.ResultsFunc(state),
		Store:         runnerd.NewFileStore(state, log),
		SessionStore:  runnerd.NewFileStore(state, log),
		ScheduleStore: runnerd.NewFileStore(state, log),
		LastContact:   runnerd.NewFileStore(state, log).LoadContact(),
		SaveContact:   runnerd.NewFileStore(state, log).SaveContact,
		Egress: func(got runner.EgressJob) (sandbox.Proxy, error) {
			mu.Lock()
			e := got
			ej = &e
			mu.Unlock()
			return liveProxy{}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "r.sock")
	l, err := runnerd.Listen(sock, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	srv := runnerd.NewServer(r, state, log)
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve(ctx, l) }()
	t.Cleanup(func() {
		cancel()
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutCancel()
		_ = r.Shutdown(shutCtx)
		if err := <-serveDone; err != nil {
			t.Errorf("runnerd Serve: %v", err)
		}
	})

	ts := newTestServer(t)
	addRunnerConfig(t, ts, sock)

	h, err := spec.Parse([]byte(liveHarnessDoc))
	if err != nil {
		t.Fatal(err)
	}
	id, err := r.Submit(h)
	if err != nil {
		t.Fatal(err)
	}
	// The job is running once the egress factory has been called.
	deadline := time.Now().Add(15 * time.Second)
	for {
		mu.Lock()
		have := ej != nil
		mu.Unlock()
		if have || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	if ej == nil {
		mu.Unlock()
		t.Fatal("the job never reached its egress proxy")
	}
	jobActivity := ej.Activity
	mu.Unlock()
	// Wait for the job to run before the decisions, as it would in a
	// real minute of work.
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if j, ok := r.Get(id); ok && j.State == runner.StateRunning {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if j, ok := r.Get(id); !ok || j.State != runner.StateRunning {
		t.Fatal("the job never ran")
	}
	// Real decisions, from the runner's own wiring - each twice, so the
	// job's end has fold totals to write.
	jobActivity("evil.example.org", 443, false, "allowlist")
	jobActivity("evil.example.org", 443, false, "allowlist")
	jobActivity("api.example.org", 443, true, "")
	jobActivity("api.example.org", 443, true, "")

	r.KillAll() // queued/provisioning/running all end; the running one is cancelled

	// What a person should be able to read while the stream stayed open.
	want := []string{
		"act-live started on st.",
		"act-live on st was refused evil.example.org:443: not on the agent's list.",
		"act-live on st may reach api.example.org:443.",
		"act-live on st was refused evil.example.org:443: not on the agent's list. once.",
		"act-live was cancelled on st.",
	}
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		got := strings.Join(runnerEventsOf(ts), "\n")
		missing := 0
		for _, w := range want {
			if !strings.Contains(got, w) {
				missing++
			}
		}
		if missing == 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	got := runnerEventsOf(ts)
	all := strings.Join(got, "\n")
	for _, w := range want {
		if !strings.Contains(all, w) {
			t.Errorf("live list misses %q, has:\n%s", w, all)
		}
	}
	// The allowed total at the job's end is routine: it exists, marked
	// poll, and not in the default view.
	pollHas := false
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, e := range ts.s.activityRunners.snapshot(0, true, ts.s.activity.NewestSeq(), 0) {
			if strings.Contains(e.Sentence, "act-live on st reached api.example.org:443 one more time.") {
				pollHas = true
				if !e.Poll {
					t.Error("the total is not marked routine")
				}
			}
			if strings.Contains(e.Sentence, "may reach api.example.org:443. 1") {
				t.Errorf("the total reads like a decision: %q", e.Sentence)
			}
		}
		if pollHas {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !pollHas {
		t.Error("the allowed total never arrived in the poll view")
	}
	if strings.Contains(all, "more time") {
		t.Errorf("a routine total washed into the default view:\n%s", all)
	}
	if strings.Contains(all, "missed") {
		t.Errorf("a false gap on a stream that stayed open:\n%s", all)
	}
	if strings.Contains(all, "job-") {
		t.Errorf("a job id speaks where the agent's name should:\n%s", all)
	}
	// The end of the job: the totals roll first, so "finished" (here
	// "cancelled") is the last word a person reads about the run.
	lines := strings.Split(all, "\n")
	lastAct := -1
	for i, l := range lines {
		if strings.Contains(l, "act-live") && !strings.Contains(l, "act-live was cancelled") {
			lastAct = i
		}
		if strings.Contains(l, "act-live was cancelled on st.") && lastAct >= 0 && lastAct > i {
			t.Errorf("the job's last word is not its end:\n%s", all)
		}
	}
	// The cursor kept up with every event the runner wrote.
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if ts.s.activityRunners.cursorSeq("st") >= r.ActivityNewest() {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if c, n := ts.s.activityRunners.cursorSeq("st"), r.ActivityNewest(); c < n {
		t.Errorf("cursor %d behind the runner's newest %d", c, n)
	}
	if d := ts.s.activityRunners.dropped()["st"]; d > 0 {
		t.Errorf("%d lines of a real runner were unreadable", d)
	}
}
