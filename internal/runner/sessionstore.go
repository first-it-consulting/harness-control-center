package runner

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"sync"
	"time"
)

// SessionStore keeps the conversations of live sessions, so they can still
// be read after the runner restarted (ADR-0022). Store.Delete removes a
// job's conversation with everything else the job left.
type SessionStore interface {
	// AppendSession adds complete lines to a job's conversation.
	AppendSession(id string, lines []byte) error
	// HasSession reports whether a conversation is stored for the job.
	HasSession(id string) bool
	// ReadSession returns the stored lines, at most MaxSessionBytes.
	ReadSession(id string) ([]byte, error)
}

// ParseSession reads stored lines back. A line that is no event, or is out
// of order, is skipped; damaged says that one was, or that numbers are
// missing in between.
func ParseSession(data []byte) (evs []SessionEvent, damaged bool) {
	var last int64
	for _, line := range bytes.Split(data, []byte("\n")) {
		if line = bytes.TrimSpace(line); len(line) == 0 {
			continue
		}
		var e SessionEvent
		if json.Unmarshal(line, &e) != nil || e.Seq <= last || !storedKind(e.Kind) {
			damaged = true
			continue
		}
		if e.Seq != last+1 {
			damaged = true
		}
		last = e.Seq
		evs = append(evs, e)
	}
	return evs, damaged
}

func storedKind(kind string) bool {
	switch kind {
	case EventText, EventTool, EventToolResult, EventTurnEnd, EventMessage, EventNotice:
		return true
	}
	return false
}

// readStoredSession returns a stored conversation, with a notice at its end
// when parts of it are gone.
func readStoredSession(st SessionStore, id string) ([]SessionEvent, error) {
	data, err := st.ReadSession(id)
	if err != nil {
		return nil, err
	}
	evs, damaged := ParseSession(data)
	if damaged {
		n := SessionEvent{Seq: 1, Kind: EventNotice, Author: AuthorSystem, Text: damagedNotice}
		if len(evs) > 0 {
			n.Seq, n.At = evs[len(evs)-1].Seq+1, evs[len(evs)-1].At
		}
		evs = append(evs, n)
	}
	return evs, nil
}

// closeStoredSession notes in a stored conversation that the runner went
// away under it.
func closeStoredSession(st SessionStore, id string, now time.Time) error {
	data, err := st.ReadSession(id)
	if err != nil {
		return err
	}
	evs, _ := ParseSession(data)
	var last int64
	if len(evs) > 0 {
		e := evs[len(evs)-1]
		// It was told already, on the way down - by the runner: an agent can
		// print the same words.
		if e.Kind == EventNotice && e.Author == AuthorSystem && e.Text == stoppedNotice {
			return nil
		}
		last = e.Seq
	}
	return st.AppendSession(id, sessionLine(SessionEvent{Seq: last + 1, At: now,
		Kind: EventNotice, Author: AuthorSystem, Text: restartedNotice}))
}

// sessionRetry is how long lines wait after the disk refused them.
const sessionRetry = 2 * time.Second

// sessionWriter stores conversations from one goroutine, so a slow disk
// never holds the runner's lock. What waits is bounded by the logs' own cap.
type sessionWriter struct {
	st  SessionStore
	log *slog.Logger

	mu      sync.Mutex
	pending map[string][]byte
	failed  map[string]bool // logged once per job
	closed  bool

	ioMu sync.Mutex // held while writing; forget waits for it
	wake chan struct{}
	done chan struct{}
}

func newSessionWriter(st SessionStore, log *slog.Logger) *sessionWriter {
	w := &sessionWriter{st: st, log: log, pending: map[string][]byte{}, failed: map[string]bool{},
		wake: make(chan struct{}, 1), done: make(chan struct{})}
	go w.run()
	return w
}

// add queues one line. It never blocks on the disk.
func (w *sessionWriter) add(id string, line []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	w.pending[id] = append(w.pending[id], line...)
	w.signal()
}

func (w *sessionWriter) signal() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *sessionWriter) run() {
	defer close(w.done)
	for range w.wake {
		w.mu.Lock()
		last := w.closed // nothing is added any more: this flush sees it all
		w.mu.Unlock()
		if w.flush() && !last {
			time.AfterFunc(sessionRetry, w.signal)
		}
		if last {
			return
		}
	}
}

// flush writes what waits. A batch the disk refused stays first in line, so
// a full disk delays a conversation instead of dropping a part of it; retry
// says that there is one. Lines of a job that is gone have no place to go.
func (w *sessionWriter) flush() (retry bool) {
	w.ioMu.Lock()
	defer w.ioMu.Unlock()
	w.mu.Lock()
	batch := w.pending
	w.pending = map[string][]byte{}
	w.mu.Unlock()
	for id, lines := range batch {
		err := w.st.AppendSession(id, lines)
		w.mu.Lock()
		first := err != nil && !w.failed[id]
		switch {
		case err == nil:
			delete(w.failed, id)
		case errors.Is(err, fs.ErrNotExist):
			w.failed[id] = true
		default:
			w.failed[id] = true
			w.pending[id] = append(lines, w.pending[id]...)
			retry = true
		}
		w.mu.Unlock()
		if first {
			w.log.Error("session conversation not stored", "job", id, "err", err)
		}
	}
	return retry
}

// forget drops what still waits for jobs that are being deleted, and
// returns only when no write to them is under way.
func (w *sessionWriter) forget(ids []string) {
	w.ioMu.Lock()
	defer w.ioMu.Unlock()
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, id := range ids {
		delete(w.pending, id)
		delete(w.failed, id)
	}
}

// close writes what is left and stops. A disk that hangs does not hold the
// runner's shutdown for longer than sessionCloseWait.
func (w *sessionWriter) close() {
	w.mu.Lock()
	w.closed = true
	w.signal()
	w.mu.Unlock()
	select {
	case <-w.done:
	case <-time.After(sessionCloseWait):
		w.log.Error("the last session lines were not stored in time")
	}
}
