package runnerd

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
)

// A session needs a model, a model needs the egress proxy, so the test
// daemon has one. The job itself blocks (memoryMiB 256), the way the other
// tests keep a job running.
const sessionHarnessDoc = blockingHarnessDoc + `  model: {name: m, endpoint: 'https://api.anthropic.com'}
  permissions: {network: {egress: [{host: api.anthropic.com}]}}
  session: {idleTimeout: 5m}
`

const plainNetHarnessDoc = blockingHarnessDoc + `  permissions: {network: {egress: [{host: example.com}]}}
`

func startSessionDaemon(t *testing.T) *Client {
	t.Helper()
	dir := shortTempDir(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	r, err := runner.New(runner.Config{
		Provider: testProvider{}, Images: []string{"base", "claude-code"}, MaxConcurrent: 4,
		Egress: func(runner.EgressJob) (sandbox.Proxy, error) { return nopProxy{}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "r.sock")
	l, err := Listen(sock, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- NewServer(r, filepath.Join(dir, "state"), log).Serve(ctx, l) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	return NewUnixClient(sock)
}

func waitRunning(t *testing.T, c *Client, id string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		j, err := c.Get(context.Background(), id)
		if err != nil {
			t.Fatalf("Get(%s): %v", id, err)
		}
		if j.State == runner.StateRunning {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("job %s never started running", id)
}

func statusOf(t *testing.T, err error) int {
	t.Helper()
	var ae *APIError
	if !errors.As(err, &ae) {
		t.Fatalf("error %v is not an APIError", err)
	}
	return ae.Status
}

func TestSessionRoutesRoundTrip(t *testing.T) {
	c := startSessionDaemon(t)
	ctx := context.Background()
	id, err := c.Submit(ctx, []byte(sessionHarnessDoc))
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	waitRunning(t, c, id)

	// Nothing said yet: an empty list, not an error.
	evs, err := c.Session(ctx, id, 0)
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	if len(evs) != 0 {
		t.Errorf("a fresh session has events: %+v", evs)
	}

	if err := c.SendMessage(ctx, id, "hi there"); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	evs, err = c.Session(ctx, id, 0)
	if err != nil {
		t.Fatalf("Session after a message: %v", err)
	}
	if len(evs) != 1 || evs[0].Kind != "message" || evs[0].Author != "user" || evs[0].Text != "hi there" {
		t.Fatalf("events = %+v, want the one message from user", evs)
	}
	// The sequence number is what a viewer continues from.
	if again, err := c.Session(ctx, id, evs[0].Seq); err != nil || len(again) != 0 {
		t.Errorf("Session(after=%d) = %+v, %v, want nothing new", evs[0].Seq, again, err)
	}

	if err := c.EndSession(ctx, id); err != nil {
		t.Fatalf("EndSession: %v", err)
	}
}

func TestSessionRouteErrors(t *testing.T) {
	c := startSessionDaemon(t)
	ctx := context.Background()

	// Unknown job.
	if _, err := c.Session(ctx, "job-nope", 0); err == nil || statusOf(t, err) != http.StatusNotFound {
		t.Errorf("Session of an unknown job = %v, want 404", err)
	}
	// Bad id.
	if _, err := c.Session(ctx, "../etc", 0); err == nil {
		t.Error("Session accepted an invalid id")
	}

	// A job that is not a session.
	plain, err := c.Submit(ctx, []byte(plainNetHarnessDoc))
	if err != nil {
		t.Fatalf("Submit a plain harness: %v", err)
	}
	waitRunning(t, c, plain)
	if _, err := c.Session(ctx, plain, 0); err == nil || statusOf(t, err) != http.StatusNotFound {
		t.Errorf("Session of a plain job = %v, want 404", err)
	}
	if err := c.SendMessage(ctx, plain, "hi"); err == nil || statusOf(t, err) != http.StatusNotFound {
		t.Errorf("SendMessage to a plain job = %v, want 404", err)
	}
	if err := c.EndSession(ctx, plain); err == nil || statusOf(t, err) != http.StatusNotFound {
		t.Errorf("EndSession of a plain job = %v, want 404", err)
	}

	// A live session: too-long message, then an ended job.
	sid, err := c.Submit(ctx, []byte(sessionHarnessDoc))
	if err != nil {
		t.Fatalf("Submit a session harness: %v", err)
	}
	waitRunning(t, c, sid)
	if err := c.SendMessage(ctx, sid, strings.Repeat("x", 17<<10)); err == nil ||
		statusOf(t, err) != http.StatusBadRequest || !strings.Contains(err.Error(), "16 KiB") {
		t.Errorf("an over-long message = %v, want 400 naming the 16 KiB limit", err)
	}
	if err := c.Cancel(ctx, sid); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		j, err := c.Get(ctx, sid)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if j.State.Terminal() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the cancelled session never ended")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := c.SendMessage(ctx, sid, "too late"); err == nil || statusOf(t, err) != http.StatusConflict {
		t.Errorf("SendMessage to an ended job = %v, want 409", err)
	}
	if err := c.EndSession(ctx, sid); err == nil || statusOf(t, err) != http.StatusConflict {
		t.Errorf("EndSession of an ended job = %v, want 409", err)
	}
	// Its conversation is still readable after it ended.
	if _, err := c.Session(ctx, sid, 0); err != nil {
		t.Errorf("Session of an ended job = %v, want its events", err)
	}
}

// Ending a session takes nothing: whatever a client sends goes unread.
// Reading up to 1 MiB of it just to throw it away imposed a limit nobody
// asked for, and answered 413 for a body that was never wanted.
func TestEndSessionIgnoresTheBody(t *testing.T) {
	dir := shortTempDir(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	r, err := runner.New(runner.Config{
		Provider: testProvider{}, Images: []string{"base", "claude-code"}, MaxConcurrent: 4,
		Egress: func(runner.EgressJob) (sandbox.Proxy, error) { return nopProxy{}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "r.sock")
	l, err := Listen(sock, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- NewServer(r, filepath.Join(dir, "state"), log).Serve(ctx, l) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	c := NewUnixClient(sock)
	id, err := c.Submit(ctx, []byte(sessionHarnessDoc))
	if err != nil {
		t.Fatal(err)
	}
	waitRunning(t, c, id)
	raw := newClient(func(ctx context.Context) (net.Conn, error) {
		var dd net.Dialer
		return dd.DialContext(ctx, "unix", sock)
	})
	body := io.MultiReader(strings.NewReader(strings.Repeat("a", 2<<20)))
	if err := raw.do(ctx, http.MethodPost, routeJobEnd, "/v1/jobs/"+id+"/end", body, nil); err != nil {
		t.Fatalf("end with a 2 MiB body: %v", err)
	}
}
