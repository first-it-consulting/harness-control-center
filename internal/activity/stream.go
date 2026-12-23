package activity

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// now is the clock; a test may replace it.
var now = time.Now

// Defaults fixed for phase 1 (the on-page retention setting is phase 3).
const (
	RealRingCap = 10000 // real events kept in memory
	PollRingCap = 500   // successful polls kept in their own small ring
	Rotations   = 4     // base + .1 .. .4 == five files
	QueueDepth  = 1024
)

// MaxFileByte is the size a log file reaches before it rotates. A var so a test
// can force rotation without writing 10 MiB.
var MaxFileByte int64 = 10 << 20

// Config builds a Stream. An empty Dir keeps events in memory only (used by
// tests and by callers that do not persist).
type Config struct {
	Dir     string
	RealCap int
	PollCap int
}

// Stream is the in-memory ring plus the best-effort rotating file. It is safe
// for concurrent use. A request never waits on the disk: Add hands the event to
// a bounded queue and returns; one goroutine drains it to the file.
type Stream struct {
	mu       sync.Mutex
	seq      uint64
	realRing []Event
	pollRing []Event
	realCap  int
	pollCap  int
	dropped  uint64

	path string
	ch   chan Event
	done chan struct{}
	// wmu guards the writer goroutine's own state (it runs single-threaded, but
	// Close joins it).
	firstErr error
}

// New starts a Stream. When Dir is set it loads the tail of the existing file
// into the ring and starts the writer goroutine.
func New(cfg Config) (*Stream, error) {
	rc, pc := cfg.RealCap, cfg.PollCap
	if rc <= 0 {
		rc = RealRingCap
	}
	if pc <= 0 {
		pc = PollRingCap
	}
	s := &Stream{realRing: make([]Event, 0, 256), pollRing: make([]Event, 0, 64), realCap: rc, pollCap: pc}
	if cfg.Dir == "" {
		return s, nil
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return nil, err
	}
	s.path = filepath.Join(cfg.Dir, "activity.jsonl")
	s.loadTail(rc)
	s.ch = make(chan Event, QueueDepth)
	s.done = make(chan struct{})
	// Pass the channel in: the writer must not re-read s.ch, which Close nils.
	go s.writeLoop(s.ch, s.done)
	return s, nil
}

// Add records one event. A poll event (successful periodic poll) goes only to
// the small poll ring and never to the file, so it neither fills the disk nor
// pushes real events out of the big ring. Everything else is real.
func (s *Stream) Add(ev Event) {
	s.mu.Lock()
	s.seq++
	ev.Seq = s.seq
	if ev.Time.IsZero() {
		ev.Time = now()
	}
	if ev.Poll {
		pushRing(&s.pollRing, ev, s.pollCap)
		s.mu.Unlock()
		return
	}
	pushRing(&s.realRing, ev, s.realCap)
	ch := s.ch
	if ch != nil {
		// Bounded, non-blocking: a slow or full disk must never hold up a request.
		select {
		case ch <- ev:
		default:
			s.dropped++
		}
	}
	s.mu.Unlock()
}

// Snapshot returns real events with Seq greater than after, oldest first, at most
// limit of them (newest kept). withPoll adds the small poll ring's events too.
func (s *Stream) Snapshot(after uint64, withPoll bool, limit int) []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		limit = RealRingCap
	}
	out := make([]Event, 0, 64)
	collect := func(ring []Event) {
		for _, e := range ring {
			if e.Seq > after {
				out = append(out, e)
			}
		}
	}
	collect(s.realRing)
	if withPoll {
		collect(s.pollRing)
	}
	// Order by Seq ascending (the two rings interleave).
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Seq < out[j-1].Seq; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

// Dropped reports how many events could not reach the disk queue (a slow disk).
func (s *Stream) Dropped() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dropped
}

// Close stops the writer, flushes and closes the file.
func (s *Stream) Close() error {
	s.mu.Lock()
	ch, done := s.ch, s.done
	s.ch = nil
	s.mu.Unlock()
	if ch == nil {
		return nil
	}
	close(ch)
	<-done
	return nil
}

// writeLoop is the single goroutine that owns the file. It never runs on the
// request path.
func (s *Stream) writeLoop(ch chan Event, done chan struct{}) {
	defer close(done)
	var f *os.File
	var size int64
	defer func() {
		if f != nil {
			_ = f.Close()
		}
	}()
	for ev := range ch {
		if s.firstErr != nil {
			continue // a broken disk: keep the ring, stop touching the file
		}
		line, err := json.Marshal(ev)
		if err != nil {
			continue
		}
		line = append(line, '\n')
		if f == nil {
			f, size, s.firstErr = openAppend(s.path)
			if s.firstErr != nil {
				continue
			}
		}
		if size+int64(len(line)) > MaxFileByte {
			f, size, s.firstErr = s.rotate(f)
			if s.firstErr != nil {
				f = nil
				continue
			}
		}
		if _, err := f.Write(line); err != nil {
			s.firstErr = err
			_ = f.Close()
			f = nil
			continue
		}
		size += int64(len(line))
	}
	if f != nil {
		_ = f.Sync()
	}
}

// rotate closes the current file, shifts the numbered files (deleting the oldest
// first, so no rename lands on an open file - Windows forbids that), renames the
// base to .1, and reopens a fresh base.
func (s *Stream) rotate(f *os.File) (*os.File, int64, error) {
	if err := f.Close(); err != nil {
		return nil, 0, err
	}
	base := s.path
	_ = os.Remove(base + "." + itoaSmall(Rotations))
	for i := Rotations - 1; i >= 1; i-- {
		_ = os.Rename(base+"."+itoaSmall(i), base+"."+itoaSmall(i+1))
	}
	if err := os.Rename(base, base+".1"); err != nil && !os.IsNotExist(err) {
		return nil, 0, err
	}
	return openAppend(base)
}

// openAppend opens the log for appending at 0600 and reports its current size.
func openAppend(path string) (*os.File, int64, error) {
	// The path is the operator's own data dir plus a fixed name, never a request value.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // G304: operator-owned path, not user input
	if err != nil {
		return nil, 0, err
	}
	if runtime.GOOS != "windows" {
		_ = f.Chmod(0o600) // the ACL from CreateTemp stands on Windows
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	return f, st.Size(), nil
}

// loadTail reads the newest file's tail into the real ring, skipping broken
// lines, so a restart does not start with an empty page.
func (s *Stream) loadTail(limit int) {
	f, err := os.Open(s.path)
	if err != nil {
		return
	}
	defer f.Close()
	var last []Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 10<<20)
	for sc.Scan() {
		var ev Event
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue // a torn or foreign line: skip it
		}
		last = append(last, ev)
		if len(last) > limit {
			last = last[len(last)-limit:]
		}
	}
	for _, ev := range last {
		if ev.Seq > s.seq {
			s.seq = ev.Seq
		}
		if !ev.Poll {
			pushRing(&s.realRing, ev, limit)
		}
	}
}

// pushRing appends to a slice used as a FIFO ring, dropping the oldest when full.
func pushRing(ring *[]Event, ev Event, keep int) {
	*ring = append(*ring, ev)
	if len(*ring) > keep {
		*ring = (*ring)[len(*ring)-keep:]
	}
}

func itoaSmall(n int) string {
	if n <= 0 {
		return "0"
	}
	var b [4]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
