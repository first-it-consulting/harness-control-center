package activity

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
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
	// RetryAfter is how long the writer waits before touching the file again
	// after a write fails, so a disk that was full for a minute does not end
	// the log until the next restart.
	RetryAfter = 60 * time.Second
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
	// File names the log inside Dir; empty is "activity.jsonl". The
	// runner events live in their own file so the Control Center's own
	// ring and file never carry a runner's traffic.
	File string
}

// Status reports the health of the file writer, so the page can say when the
// log is not being written and how many events were dropped.
type Status struct {
	Writing   bool      `json:"writing"`
	DownSince time.Time `json:"downSince,omitempty"`
	Dropped   uint64    `json:"dropped"`
	// Newest is the number of the newest event, of the routine checks too: a
	// page that has seen a higher one knows that the log started over.
	Newest uint64 `json:"newest"`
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

	// wmu guards the writer goroutine's status, which Status reads. The writer
	// itself is single-threaded.
	wmu       sync.Mutex
	writing   bool
	downSince time.Time
	// flushed is the Seq of the newest event the writer has put in the
	// file; a checkpoint may only claim what is in there.
	flushed uint64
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
	name := cfg.File
	if name == "" {
		name = "activity.jsonl"
	}
	s.path = filepath.Join(cfg.Dir, name)
	s.loadTail(rc)
	s.writing = true // healthy until a write proves otherwise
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

// StampOnly hands out the next number of the one line and calls extra
// with it before the lock is released: a reader that cuts at a number
// (NewestSeq) never sees a number whose event does not already stand in
// every place it belongs - the runner watcher stores its events in
// rings of its own, and the page's cut is only honest if handing out
// and storing are one step. extra must not take this Stream's lock
// again.
func (s *Stream) StampOnly(extra func(seq uint64)) uint64 {
	s.mu.Lock()
	s.seq++
	seq := s.seq
	if extra != nil {
		extra(seq)
	}
	s.mu.Unlock()
	return seq
}

// AddStamped records an event whose Seq was already handed out from the
// global line (a runner event keeps the Control Center's number, see
// StampOnly): ring and file queue as Add, polls to their own ring.
func (s *Stream) AddStamped(ev Event) {
	s.mu.Lock()
	if ev.Seq > s.seq {
		s.seq = ev.Seq
	}
	if ev.Poll {
		pushRing(&s.pollRing, ev, s.pollCap)
		s.mu.Unlock()
		return
	}
	pushRing(&s.realRing, ev, s.realCap)
	if ch := s.ch; ch != nil {
		select {
		case ch <- ev:
		default:
			s.dropped++
		}
	}
	s.mu.Unlock()
}

// NewestSeq reports the highest number handed out. Cut a merged read at
// this number first, then read the rings: an event at or below it is
// already stored everywhere it belongs (see StampOnly), and anything
// above it belongs to the next page.
func (s *Stream) NewestSeq() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seq
}

// NextSeq hands out the next number of the one global line without
// recording an event: runner events are stamped here so one cursor
// orders everything the page shows.
func (s *Stream) NextSeq() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	return s.seq
}

// AdoptSeq raises the counter past a sequence that was handed out but
// whose event lives only in another file (a runner log loaded at
// startup), so no future event reuses a number.
func (s *Stream) AdoptSeq(n uint64) {
	s.mu.Lock()
	if n > s.seq {
		s.seq = n
	}
	s.mu.Unlock()
}

// Flushed reports the Seq of the newest event in the file. A checkpoint
// waits for this before claiming progress: it lags, never leads.
func (s *Stream) Flushed() uint64 {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.flushed
}

// ReadTail returns the last n decodable events of a log file, oldest
// first; a missing file yields nothing.
func ReadTail(path string, n int) []Event { return readTail(path, n) }

// ReadTailRotated is ReadTail over a log and its rotated files: right after a
// rotation the newest file is almost empty.
func ReadTailRotated(path string, n int) []Event {
	var evs []Event
	for i := 0; i <= Rotations && len(evs) < n; i++ {
		p := path
		if i > 0 {
			p += "." + strconv.Itoa(i)
		}
		evs = append(readTail(p, n-len(evs)), evs...) // older files go before newer
	}
	return evs
}

// Snapshot returns real events with Seq greater than after, oldest first, at most
// limit of them (newest kept). withPoll adds the small poll ring's events too.
// The copy happens under the lock; the sort happens after it is released, so a
// full 10,500-event snapshot never sorts while holding the lock.
func (s *Stream) Snapshot(after uint64, withPoll bool, limit int) []Event {
	s.mu.Lock()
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
	s.mu.Unlock()

	slices.SortFunc(out, func(a, b Event) int {
		switch {
		case a.Seq < b.Seq:
			return -1
		case a.Seq > b.Seq:
			return 1
		default:
			return 0
		}
	})
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

// OldestReal reports the oldest real event still in the
// ring, and whether such an event exists. Routine polls have a separate ring;
// retention notices deliberately rely on real events only. full says that the
// ring is at its size, so older events may have left it.
func (s *Stream) OldestReal() (oldest Event, full, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.realRing) == 0 {
		return Event{}, false, false
	}
	return s.realRing[0], len(s.realRing) >= s.realCap, true
}

// Dropped reports how many events could not reach the file (a full queue, or a
// disk in cool-down).
func (s *Stream) Dropped() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dropped
}

// Status reports whether the file is being written, since when it has been down,
// and how many events were dropped from the disk queue.
func (s *Stream) Status() Status {
	s.wmu.Lock()
	w, d := s.writing, s.downSince
	s.wmu.Unlock()
	s.mu.Lock()
	dr, newest := s.dropped, s.seq
	s.mu.Unlock()
	return Status{Writing: w, DownSince: d, Dropped: dr, Newest: newest}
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

func (s *Stream) markDown() {
	s.wmu.Lock()
	if s.writing {
		s.writing = false
		s.downSince = now()
	}
	s.wmu.Unlock()
}

func (s *Stream) markUp() {
	s.wmu.Lock()
	s.writing = true
	s.downSince = time.Time{}
	s.wmu.Unlock()
}

// countDropped records an event that could not reach the file (a full queue or a
// disk in cool-down). The ring still holds it; only the file missed it.
func (s *Stream) countDropped() {
	s.mu.Lock()
	s.dropped++
	s.mu.Unlock()
}

// writeLoop is the single goroutine that owns the file. It never runs on the
// request path. A write failure turns the file off and schedules a retry, so a
// transient disk problem does not end the log.
func (s *Stream) writeLoop(ch chan Event, done chan struct{}) {
	defer close(done)
	var f *os.File
	var size int64
	var retryAt time.Time
	defer func() {
		if f != nil {
			_ = f.Close()
		}
	}()
	for ev := range ch {
		line, err := json.Marshal(ev)
		if err != nil {
			continue
		}
		line = append(line, '\n')
		if f == nil {
			if !retryAt.IsZero() && now().Before(retryAt) {
				// Still cooling down after a failed write: this event is lost.
				// Count it, so "the log is not being written" also says how much
				// was missed - otherwise the loss is invisible.
				s.countDropped()
				continue
			}
			var err error
			f, size, err = openAppend(s.path)
			if err != nil {
				s.markDown()
				retryAt = now().Add(RetryAfter)
				continue
			}
			s.markUp()
			retryAt = time.Time{}
		}
		if size+int64(len(line)) > MaxFileByte {
			var err error
			f, size, err = s.rotate(f)
			if err != nil {
				f = nil
				s.markDown()
				retryAt = now().Add(RetryAfter)
				continue
			}
		}
		if _, err := f.Write(line); err != nil {
			_ = f.Close()
			f = nil
			s.markDown()
			retryAt = now().Add(RetryAfter)
			continue
		}
		size += int64(len(line))
		s.wmu.Lock()
		if ev.Seq > s.flushed {
			s.flushed = ev.Seq
		}
		s.wmu.Unlock()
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
	_ = os.Remove(base + "." + strconv.Itoa(Rotations))
	for i := Rotations - 1; i >= 1; i-- {
		_ = os.Rename(base+"."+strconv.Itoa(i), base+"."+strconv.Itoa(i+1))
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

// loadTail reads the tail of the log into the real ring, skipping broken lines,
// so a restart does not start with an empty page. It reads the newest file first
// and then the rotated ones, because right after a rotation the newest file is
// almost empty and reading only it would leave the page nearly blank.
func (s *Stream) loadTail(limit int) {
	for _, ev := range ReadTailRotated(s.path, limit) {
		if ev.Seq > s.seq {
			s.seq = ev.Seq
		}
		if !ev.Poll {
			pushRing(&s.realRing, ev, limit)
		}
	}
}

// readTail returns the last n decodable events of one file, oldest first. A
// missing file yields nothing.
func readTail(path string, n int) []Event {
	// The path is the operator's own data dir plus a fixed name, never a request value.
	f, err := os.Open(path) //nolint:gosec // G304: operator-owned path, not user input
	if err != nil {
		return nil
	}
	defer f.Close()
	var evs []Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 10<<20)
	for sc.Scan() {
		var ev Event
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue // a torn or foreign line: skip it
		}
		evs = append(evs, ev)
		if len(evs) > n {
			evs = evs[len(evs)-n:]
		}
	}
	return evs
}

// pushRing appends to a slice used as a FIFO ring, dropping the oldest when full.
func pushRing(ring *[]Event, ev Event, keep int) {
	*ring = append(*ring, ev)
	if len(*ring) > keep {
		*ring = (*ring)[len(*ring)-keep:]
	}
}
