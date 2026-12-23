package runnerd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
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
	var headBoot string
	var headNewest uint64
	boot, err := d.client.FollowActivity(ctx, 0, "", func(b string, n uint64) bool {
		headBoot, headNewest = b, n
		return true
	}, func(line []byte) bool {
		var e runner.ActivityEvent
		if json.Unmarshal(line, &e) != nil {
			return true
		}
		seen = append(seen, e)
		return int64(len(seen)) < int64(newest0) //nolint:gosec // newest is small in this test
	})
	if err != nil {
		t.Fatal(err)
	}
	if boot == "" || boot != d.runner.ActivityBoot() {
		t.Errorf("boot %q, want the runner's %q", boot, d.runner.ActivityBoot())
	}
	if headBoot != boot || headNewest != newest0 {
		t.Errorf("the head came as {%q,%d}, want {%q,%d} before the first event", headBoot, headNewest, boot, newest0)
	}
	if uint64(len(seen)) != newest0 || seen[0].Seq != 1 || seen[len(seen)-1].Seq != newest0 {
		t.Fatalf("the replay carried %d events from Seq %d, want all %d from 1", len(seen), seen[0].Seq, newest0)
	}

	// A cursor at the newest waits; the kill switch's cancellation of
	// the queued job arrives as the next event.
	arrived := make(chan runner.ActivityEvent, 10)
	go func() {
		_, _ = d.client.FollowActivity(ctx, newest0, boot, func(string, uint64) bool { return true }, func(line []byte) bool {
			var e runner.ActivityEvent
			if json.Unmarshal(line, &e) == nil {
				arrived <- e
			}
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
		_, _ = d.client.FollowActivity(ctx, big, "deadbeefdeadbeef", func(string, uint64) bool { return true }, func(line []byte) bool {
			var e runner.ActivityEvent
			if json.Unmarshal(line, &e) == nil {
				replay = append(replay, e)
			}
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
		_, _ = d.client.FollowActivity(ctx, 0, "", func(string, uint64) bool { return true }, func([]byte) bool {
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
		_, _ = d.client.FollowActivity(ctx2, 0, "", func(string, uint64) bool { return true }, func([]byte) bool { return true })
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

// A reader that connects and never reads must not hold the handler:
// the flush happens inside the write deadline, so the blocked bytes end
// the stream instead of standing there forever - through Shutdown too.
func TestActivityStreamStalledReaderEnds(t *testing.T) {
	d := startDaemon(t)
	ctx := context.Background()
	for range 200 { // enough events to fill the socket buffer of a reader that never reads
		if _, err := d.client.Submit(ctx, []byte(harnessDoc)); err != nil {
			t.Fatal(err)
		}
	}
	conn, err := net.Dial("unix", d.socket)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprint(conn, "GET /v1/activity HTTP/1.1\r\nHost: x\r\n\r\n")
	// Read nothing. The handler's flush must hit its deadline and end.
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		if activityStreams.Load() == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Errorf("the handler of a reader that never reads is still running after %s", time.Since(deadline.Add(-25*time.Second)))
}

// One bad line must not stop a runner's log forever: the caller gets
// the raw bytes and judges them itself; a line too long for the bound
// is dropped whole, and the lines after it still arrive.
func TestActivityFollowActivityRawLines(t *testing.T) {
	long := make([]byte, 65*1024)
	for i := range long {
		long[i] = 'x'
	}
	l, err := net.Listen("unix", filepath.Join(shortTempDir(t), "s.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = fmt.Fprint(c, "HTTP/1.1 200 OK\r\nContent-Type: application/x-ndjson\r\n\r\n"+
			`{"boot":"0123456789abcdef","newest":2}`+"\n"+
			"{not json}\n"+
			`{"seq":2,"kind":"gate"}`+"\n"+string(long)+"\n"+
			`{"seq":3,"kind":"egress"}`+"\n")
	}()
	var got [][]byte
	var headBoot string
	boot, err := NewUnixClient(l.Addr().String()).FollowActivity(context.Background(), 0, "", func(b string, _ uint64) bool {
		headBoot = b
		return true
	}, func(line []byte) bool {
		got = append(got, line)
		return !bytes.Contains(line, []byte(`"seq":3`))
	})
	if err != nil {
		t.Fatal(err)
	}
	if boot != "0123456789abcdef" || headBoot != boot {
		t.Errorf("boot %q head %q, want 0123456789abcdef", boot, headBoot)
	}
	if len(got) != 3 || !bytes.Contains(got[0], []byte("not json")) || !bytes.Contains(got[2], []byte(`"seq":3`)) || len(got[1]) != len(`{"seq":2,"kind":"gate"}`) {
		t.Errorf("the raw lines are %d lines %q, want the bad one, seq 2, then seq 3 after the dropped long one", len(got), got)
	}
}

// The head's boot goes into the next request URL and into the cursor
// file: a head whose boot is not the server's own shape ends the
// follow as a bad head, before the caller ever sees the string.
func TestActivityFollowActivityHeadBootShape(t *testing.T) {
	for _, boot := range []string{"", "DEADBEEFDEADBEEF", "0123456789abcde", "x123456789abcdef"} {
		l, err := net.Listen("unix", filepath.Join(shortTempDir(t), "s.sock"))
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			c, err := l.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			_, _ = fmt.Fprint(c, "HTTP/1.1 200 OK\r\n\r\n"+
				`{"boot":"`+boot+`","newest":1}`+"\n")
		}()
		headCalled := false
		_, err = NewUnixClient(l.Addr().String()).FollowActivity(context.Background(), 0, "",
			func(string, uint64) bool { headCalled = true; return true },
			func([]byte) bool { return true })
		if err == nil || headCalled {
			t.Errorf("boot %q: err %v headCalled %v, want a bad-head error before the head runs", boot, err, headCalled)
		}
		_ = l.Close()
	}
}
