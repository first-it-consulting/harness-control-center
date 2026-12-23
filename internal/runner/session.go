package runner

import (
	"bytes"
	"encoding/json"
	"sync"
	"time"
)

// Caps of a live session (ADR-0022). MaxSessionBytes bounds the events kept
// per job, counted as the lines they are stored as, like MaxConsoleBytes
// bounds the console log: an agent that floods its output must not grow the
// runner's memory or fill its disk.
const (
	MaxSessionBytes = 10 << 20
	// MaxMessageBytes is the longest single message a person may send.
	MaxMessageBytes = 16 << 10
)

// SessionEvent is one line of a live session's conversation: what the
// agent said or did, what a person answered, or a notice from the runner.
type SessionEvent struct {
	Seq int64     `json:"seq"`
	At  time.Time `json:"at"`
	// Kind is one of EventText, EventTool, EventToolResult, EventTurnEnd,
	// EventMessage or EventNotice.
	Kind string `json:"kind"`
	// Author is AuthorAgent, AuthorUser, AuthorSystem or AuthorSupervisor.
	Author string `json:"author"`
	Text   string `json:"text"`
}

// truncatedNotice is recorded once when the log is full, and is itself
// part of the cap: what is stored never exceeds MaxSessionBytes.
const truncatedNotice = "output truncated: the session log is full"

// noticeReserve is the room the cap keeps free for the runner's own last
// words: the truncation notice, and why the session ended.
const noticeReserve = 1 << 10

// Why a session ended when it was the runner that went away, and what is
// said about a stored conversation that has holes.
const (
	stoppedNotice   = "The runner was stopped, so this session ended."
	restartedNotice = "The runner restarted while this session was open, so it ended here."
	damagedNotice   = "Part of this conversation could not be read back from the runner's disk."
)

// sessionLog keeps a job's session events in memory, oldest first, with a
// sequence number a viewer can continue from. With a sink, every event also
// goes to the job's stored conversation, which outlives the runner
// (ADR-0022).
type sessionLog struct {
	mu     sync.Mutex
	events []SessionEvent
	size   int64
	seq    int64
	// pieces are the secret values to mask, as the console has them.
	pieces [][]byte
	full   bool
	now    func() time.Time
	// sink takes each stored event as one line, already masked. It is
	// called with mu held and must not block.
	sink func(line []byte)
}

func newSessionLog(secrets []string) *sessionLog {
	return &sessionLog{pieces: secretPieces(secrets), now: time.Now}
}

// append records events in order, masking secrets and numbering them, and
// returns the time of the last one (zero when nothing was ever stored) so
// the job can carry when it last spoke. Once the cap is reached it records
// the truncation notice once and drops everything after it: dropping new
// events keeps the conversation the viewer already read stable.
func (l *sessionLog) append(evs ...SessionEvent) time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.full {
		return time.Time{}
	}
	for _, e := range evs {
		// Mask first, then cut: cutting first would leave the head of a
		// secret that straddles the cut, and the mask would find nothing
		// left to replace.
		e.Text = string(maskWith(l.pieces, []byte(e.Text)))
		if e.Kind == EventTool || e.Kind == EventToolResult {
			e.Text = cutText(e.Text)
		}
		if !l.addLocked(e, MaxSessionBytes-noticeReserve) {
			l.full = true
			l.addLocked(SessionEvent{Kind: EventNotice, Author: AuthorSystem, Text: truncatedNotice}, MaxSessionBytes)
			break
		}
	}
	if len(l.events) == 0 {
		return time.Time{}
	}
	return l.events[len(l.events)-1].At
}

// closing records why the runner ended the session. It goes in even when
// the log is full: that is what noticeReserve is kept for.
func (l *sessionLog) closing(text string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.addLocked(SessionEvent{Kind: EventNotice, Author: AuthorSystem, Text: text}, MaxSessionBytes)
}

// addLocked numbers and stores one event if it fits below limit.
func (l *sessionLog) addLocked(e SessionEvent, limit int64) bool {
	e.Seq, e.At = l.seq+1, l.now()
	line := sessionLine(e)
	if l.size+int64(len(line)) > limit {
		return false
	}
	l.seq = e.Seq
	l.events = append(l.events, e)
	l.size += int64(len(line))
	if l.sink != nil {
		l.sink(line)
	}
	return true
}

// sessionLine is an event as it is stored: one line of JSON.
func sessionLine(e SessionEvent) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false) // the file is read by the runner, never by a browser
	_ = enc.Encode(e)        // strings, a number and a time: it cannot fail
	return b.Bytes()
}

// since returns copies of the events after the given sequence number.
func (l *sessionLog) since(after int64) []SessionEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []SessionEvent
	for _, e := range l.events {
		if e.Seq > after {
			out = append(out, e)
		}
	}
	return out
}
