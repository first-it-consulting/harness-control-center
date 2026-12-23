package runnerd

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
)

// settle waits until the runner's event flow stops and returns the
// newest sequence number: submits transition asynchronously, the kill
// switch's cancellation of a queued job happens under its own lock.
func settle(t *testing.T, d *testDaemon) uint64 {
	t.Helper()
	prev := d.runner.ActivityNewest()
	for range 100 {
		time.Sleep(20 * time.Millisecond)
		n := d.runner.ActivityNewest()
		if n == prev && n > 0 {
			return n
		}
		prev = n
	}
	t.Fatal("the event flow never settled")
	return 0
}

// threeJobs leaves two blocked jobs running and one queued, so the kill
// switch has exactly one queued job to cancel: one deterministic event.
func threeJobs(t *testing.T, d *testDaemon) {
	t.Helper()
	ctx := context.Background()
	for range 3 {
		if _, err := d.client.Submit(ctx, []byte(blockingHarnessDoc)); err != nil {
			t.Fatal(err)
		}
	}
	settle(t, d)
}

// The stream opens with {"boot","newest"} and replays from the cursor;
// the kill switch's one new event then arrives on the same stream.
func TestActivityStreamBootAndCursor(t *testing.T) {
	d := startDaemon(t)
	threeJobs(t, d)
	newest0 := d.runner.ActivityNewest()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var seen []runner.ActivityEvent
	boot, err := d.client.FollowActivity(ctx, 0, "", func(e runner.ActivityEvent) bool {
		seen = append(seen, e)
		return int64(len(seen)) < int64(newest0) //nolint:gosec // newest is small in this test
	})
	if err != nil {
		t.Fatal(err)
	}
	if boot == "" || boot != d.runner.ActivityBoot() {
		t.Errorf("boot %q, want the runner's %q", boot, d.runner.ActivityBoot())
	}
	if uint64(len(seen)) != newest0 || seen[0].Seq != 1 || seen[len(seen)-1].Seq != newest0 {
		t.Fatalf("the replay carried %d events from Seq %d, want all %d from 1", len(seen), seen[0].Seq, newest0)
	}

	// A cursor at the newest waits; the kill switch's cancellation of
	// the queued job arrives as the next event.
	arrived := make(chan runner.ActivityEvent, 10)
	go func() {
		_, _ = d.client.FollowActivity(ctx, newest0, boot, func(e runner.ActivityEvent) bool {
			arrived <- e
			return true
		})
	}()
	select {
	case e := <-arrived:
		t.Fatalf("a cursor at the newest replayed %v instead of waiting", e)
	case <-time.After(200 * time.Millisecond):
	}
	if err := d.client.KillAll(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-arrived:
		if e.Seq != newest0+1 {
			t.Errorf("the new event has Seq %d, want %d", e.Seq, newest0+1)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the kill switch's event never arrived")
	}
	_ = d.client.Resume(ctx)
}

// A boot beyond which the runner started over answers from the start;
// the boot the reader knows never rewinds it.
func TestActivityStreamBootDiffers(t *testing.T) {
	d := startDaemon(t)
	threeJobs(t, d)
	big := d.runner.ActivityNewest() + 100
	var replay []runner.ActivityEvent
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		_, _ = d.client.FollowActivity(ctx, big, "deadbeefdeadbeef", func(e runner.ActivityEvent) bool {
			replay = append(replay, e)
			return len(replay) < 3
		})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the different boot never replayed from the start")
	}
	if len(replay) != 3 || replay[0].Seq != 1 {
		t.Errorf("the other boot replayed %d events starting at %d, want 3 from Seq 1", len(replay), replay[0].Seq)
	}
}

// A reader that goes away ends the handler at once, and a Shutdown does
// not wait for an open stream.
func TestActivityStreamReaderGoneAndShutdown(t *testing.T) {
	before := runtime.NumGoroutine()
	d := startDaemon(t)
	ctx, cancel := context.WithCancel(context.Background())
	arrived := make(chan struct{}, 1)
	go func() {
		_, _ = d.client.FollowActivity(ctx, 0, "", func(runner.ActivityEvent) bool {
			select {
			case arrived <- struct{}{}:
			default:
			}
			return true
		})
	}()
	if _, err := d.client.Submit(context.Background(), []byte(blockingHarnessDoc)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-arrived:
	case <-time.After(3 * time.Second):
		t.Fatal("no event arrived")
	}
	cancel() // the reader goes away
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if activityStreams.Load() == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := activityStreams.Load(); n != 0 {
		t.Errorf("%d activity handlers still running after the reader left", n)
	}
	// Shutdown with a second open stream must not wait.
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	go func() {
		_, _ = d.client.FollowActivity(ctx2, 0, "", func(runner.ActivityEvent) bool { return true })
	}()
	time.Sleep(200 * time.Millisecond) // let it open
	start := time.Now()
	d.cancel() // the daemon's shutdown
	var serr error
	select {
	case serr = <-d.done:
	case <-time.After(8 * time.Second):
		t.Fatal("Shutdown waited for the open activity stream")
	}
	d.done <- serr // the cleanup still reads it
	if serr != nil {
		t.Errorf("Serve: %v", serr)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("shutdown took %s", time.Since(start))
	}
	if runtime.NumGoroutine() > before+30 {
		t.Errorf("goroutines: %d before, %d after", before, runtime.NumGoroutine())
	}
}
