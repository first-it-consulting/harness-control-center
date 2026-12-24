package runner

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// memSessions is a SessionStore in memory; gate, if set, holds every write.
type memSessions struct {
	mu   sync.Mutex
	data map[string][]byte
	gate chan struct{}
	err  error
}

func (m *memSessions) AppendSession(id string, lines []byte) error {
	if m.gate != nil {
		<-m.gate
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.data[id] = append(m.data[id], lines...)
	return nil
}

func (m *memSessions) HasSession(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.data[id] != nil
}

func (m *memSessions) ReadSession(id string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data[id] == nil {
		return nil, errors.New("no such file")
	}
	return append([]byte(nil), m.data[id]...), nil
}

func texts(evs []SessionEvent) string {
	var out []string
	for _, e := range evs {
		out = append(out, e.Text)
	}
	return strings.Join(out, "|")
}

func storedRunner(t *testing.T, st Store, ss SessionStore) (*Runner, *captureEgress) {
	t.Helper()
	p := newFakeProvider()
	p.block = true
	eg := &captureEgress{}
	r, err := New(Config{Provider: p, Images: []string{"base", "claude-code"}, MaxConcurrent: 4,
		Egress: eg.factory, Store: st, SessionStore: ss})
	if err != nil {
		t.Fatal(err)
	}
	return r, eg
}

func shutdown(t *testing.T, r *Runner) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.Shutdown(ctx); err != nil {
		t.Errorf("Shutdown: %v", err)
	}
}

// The whole point (ADR-0022): what was said before a restart is there after.
func TestSessionSurvivesARestart(t *testing.T) {
	st, ss := newMemStore(), &memSessions{data: map[string][]byte{}}
	r, eg := storedRunner(t, st, ss)
	id, err := r.Submit(harness(t, sessionDoc))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, id, StateRunning)
	if err := r.SendMessage(id, AuthorUser, "how are you <b>?"); err != nil {
		t.Fatal(err)
	}
	if rec := postEvents(t, eg.handler(t), `{"type":"assistant","message":{"content":[{"type":"text","text":"fine"}]}}`+"\n"); rec.Code != http.StatusNoContent {
		t.Fatalf("events: %d", rec.Code)
	}
	shutdown(t, r)

	r2, _ := storedRunner(t, st, ss)
	defer shutdown(t, r2)
	j, ok := r2.Get(id)
	if !ok || !j.Session || !j.State.Terminal() {
		t.Fatalf("restored job = %+v, want an ended session", j)
	}
	evs, err := r2.SessionEvents(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := texts(evs), "how are you <b>?|fine|"+stoppedNotice; got != want {
		t.Errorf("conversation = %q, want %q", got, want)
	}
	if tail, _ := r2.SessionEvents(id, 2); len(tail) != 1 || tail[0].Seq != 3 {
		t.Errorf("since 2 = %+v, want only event 3", tail)
	}
	if err := r2.SendMessage(id, AuthorUser, "still there?"); !errors.Is(err, ErrNotLive) {
		t.Errorf("SendMessage to a restored session = %v, want ErrNotLive", err)
	}
	if err := r2.EndSession(id); !errors.Is(err, ErrNotLive) {
		t.Errorf("EndSession of a restored session = %v, want ErrNotLive", err)
	}
}

// A runner that crashed told nobody anything: the next one says it, once,
// and the job is failed.
func TestSessionOpenAtACrashIsClosed(t *testing.T) {
	line := string(sessionLine(SessionEvent{Seq: 1, Kind: EventText, Author: AuthorAgent, Text: "half way"}))
	st := newMemStore(Job{ID: "job-a", Harness: "a", State: StateWaiting, Created: time.Now(), Session: true})
	ss := &memSessions{data: map[string][]byte{"job-a": []byte(line)}}
	for range 2 {
		r, _ := storedRunner(t, st, ss)
		j, _ := r.Get("job-a")
		evs, err := r.SessionEvents("job-a", 0)
		if err != nil || j.State != StateFailed || texts(evs) != "half way|"+restartedNotice {
			t.Errorf("state %s, conversation %q, err %v", j.State, texts(evs), err)
		}
		shutdown(t, r)
	}
}

func TestSessionDamagedOnDiskSaysSo(t *testing.T) {
	one := string(sessionLine(SessionEvent{Seq: 1, Kind: EventText, Text: "one"}))
	two := string(sessionLine(SessionEvent{Seq: 2, Kind: EventText, Text: "two"}))
	three := string(sessionLine(SessionEvent{Seq: 3, Kind: EventText, Text: "three"}))
	for name, c := range map[string]struct{ data, want string }{
		"whole":        {one + two, "one|two"},
		"torn end":     {one + two[:20], "one|" + damagedNotice},
		"hole":         {one + three, "one|three|" + damagedNotice},
		"garbage":      {one + "\x00\x00\n" + two, "one|two|" + damagedNotice},
		"twice":        {one + one, "one|" + damagedNotice},
		"unknown kind": {`{"seq":1,"kind":"evil","text":"x"}` + "\n", damagedNotice},
		"empty":        {"", ""},
	} {
		evs, err := readStoredSession(&memSessions{data: map[string][]byte{"j": []byte(c.data)}}, "j")
		if err != nil || texts(evs) != c.want {
			t.Errorf("%s: %q, %v; want %q", name, texts(evs), err, c.want)
		}
	}
}

// What is stored is what the log holds: masked, and within the cap even when
// the events are empty or grow when they are escaped.
func TestSessionStoredLinesAreMaskedAndCapped(t *testing.T) {
	var stored []byte
	l := newSessionLog([]string{"s3cr3t-token"})
	l.sink = func(line []byte) { stored = append(stored, line...) }
	l.append(SessionEvent{Kind: EventText, Text: "the key is s3cr3t-token"})
	if strings.Contains(string(stored), "s3cr3t") {
		t.Fatal("a secret reached the stored conversation")
	}
	for range 200 {
		l.append(SessionEvent{Kind: EventText, Text: strings.Repeat("\x01", 100<<10)})
	}
	l.closing(stoppedNotice)
	if len(stored) > MaxSessionBytes {
		t.Errorf("stored %d bytes, the cap is %d", len(stored), MaxSessionBytes)
	}
	evs, damaged := ParseSession(stored)
	if n := len(evs); damaged || n < 3 || evs[n-2].Text != truncatedNotice || evs[n-1].Text != stoppedNotice {
		t.Errorf("a full log ends with %q, damaged %v", texts(evs[max(0, len(evs)-2):]), damaged)
	}
}

// A disk that hangs must not hold the runner: its lock is taken while the
// events are stored.
func TestSessionSlowDiskDoesNotHoldTheRunner(t *testing.T) {
	ss := &memSessions{data: map[string][]byte{}, gate: make(chan struct{})}
	r, _ := storedRunner(t, newMemStore(), ss)
	id, err := r.Submit(harness(t, sessionDoc))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, id, StateRunning)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 50 {
			_ = r.SendMessage(id, AuthorUser, "hi")
		}
		_ = r.List()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the runner waits for the disk")
	}
	close(ss.gate)
	shutdown(t, r)
	data, _ := ss.ReadSession(id)
	if evs, damaged := ParseSession(data); damaged || len(evs) != 51 {
		t.Errorf("stored %d events (damaged %v), want 50 messages and the notice", len(evs), damaged)
	}
}

func TestSessionWriterForgetsAndSurvivesErrors(t *testing.T) {
	ss := &memSessions{data: map[string][]byte{}, err: errors.New("disk full")}
	w := newSessionWriter(ss, slog.New(slog.DiscardHandler))
	w.add("a", []byte("x\n"))
	w.forget([]string{"a"})
	ss.mu.Lock()
	ss.err = nil
	ss.mu.Unlock()
	w.add("b", []byte("y\n"))
	w.close(5 * time.Second)
	w.add("b", []byte("late\n"))
	if ss.HasSession("a") || string(ss.data["b"]) != "y\n" {
		t.Errorf("stored %q", ss.data)
	}
}

// A full disk delays a conversation; it must not cost a part of it.
func TestSessionWriterKeepsWhatTheDiskRefused(t *testing.T) {
	ss := &memSessions{data: map[string][]byte{}, err: errors.New("disk full")}
	w := newSessionWriter(ss, slog.New(slog.DiscardHandler))
	w.add("a", []byte("1\n"))
	for tries := 0; ; tries++ {
		w.mu.Lock()
		refused := w.failed["a"]
		w.mu.Unlock()
		if refused {
			break
		}
		if tries > 500 {
			t.Fatal("nothing was written")
		}
		time.Sleep(10 * time.Millisecond)
	}
	w.add("a", []byte("2\n"))
	ss.mu.Lock()
	ss.err = nil
	ss.mu.Unlock()
	w.close(5 * time.Second)
	if string(ss.data["a"]) != "1\n2\n" {
		t.Errorf("stored %q", ss.data)
	}
}

// Lines of a job whose directory is gone are not kept for ever, and a disk
// that stays full does not hold the shutdown.
func TestSessionWriterGivesUp(t *testing.T) {
	for _, err := range []error{fs.ErrNotExist, errors.New("disk full")} {
		w := newSessionWriter(&memSessions{data: map[string][]byte{}, err: err}, slog.New(slog.DiscardHandler))
		w.add("a", []byte("1\n"))
		start := time.Now()
		w.close(5 * time.Second)
		if time.Since(start) > 3*time.Second {
			t.Errorf("%v: the close hung", err)
		}
		if gone := errors.Is(err, fs.ErrNotExist); gone != (len(w.pending) == 0) {
			t.Errorf("%v: %d jobs still wait", err, len(w.pending))
		}
	}
}

// An agent that prints the runner's own words has not ended the session.
func TestSessionAgentCannotFakeTheEnd(t *testing.T) {
	line := string(sessionLine(SessionEvent{Seq: 1, Kind: EventText, Author: AuthorAgent, Text: stoppedNotice}))
	ss := &memSessions{data: map[string][]byte{"job-a": []byte(line)}}
	r, _ := storedRunner(t, newMemStore(Job{ID: "job-a", Harness: "a", State: StateWaiting, Created: time.Now(), Session: true}), ss)
	defer shutdown(t, r)
	evs, err := r.SessionEvents("job-a", 0)
	if err != nil || texts(evs) != stoppedNotice+"|"+restartedNotice {
		t.Errorf("conversation %q, err %v", texts(evs), err)
	}
}

func FuzzParseSession(f *testing.F) {
	f.Add([]byte(`{"seq":1,"kind":"text","author":"agent","text":"hi"}` + "\n"))
	f.Add([]byte("{\"seq\":9223372036854775807,\"kind\":\"notice\"}\n{\"seq\":-1}"))
	f.Fuzz(func(t *testing.T, data []byte) {
		evs, _ := ParseSession(data)
		var last int64
		for _, e := range evs {
			if e.Seq <= last || !storedKind(e.Kind) {
				t.Fatalf("event out of order or of no kind: %+v", e)
			}
			last = e.Seq
		}
	})
}
