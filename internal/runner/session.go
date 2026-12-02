package runner

import (
	"sync"
	"time"
)

// Caps of a live session (ADR-0022). MaxSessionBytes bounds the event text
// kept per job, like MaxConsoleBytes bounds the console log: an agent that
// floods its output must not grow the runner's memory without bound.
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
// part of the cap: the stored text never exceeds MaxSessionBytes.
const truncatedNotice = "output truncated: the session log is full"

// sessionLog keeps a job's session events in memory, oldest first, with a
// sequence number a viewer can continue from. Like the console, the events
// live in the runner and are lost when it restarts (ADR-0022).
type sessionLog struct {
	mu     sync.Mutex
	events []SessionEvent
	size   int64
	seq    int64
	// pieces are the secret values to mask, as the console has them.
	pieces [][]byte
	full   bool
	now    func() time.Time
}

func newSessionLog(secrets []string) *sessionLog {
	return &sessionLog{pieces: secretPieces(secrets), now: time.Now}
}

// append records events in order, masking secrets and numbering them. Once
// the cap is reached it records the truncation notice once and drops
// everything after it: dropping new events keeps the conversation the
// viewer already read stable.
// append stores the events, masked, and returns the time of the last one
// (zero when nothing was stored) so the job can carry when it last spoke.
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
		if l.size+int64(len(e.Text)) > MaxSessionBytes-int64(len(truncatedNotice)) {
			l.seq++
			l.events = append(l.events, SessionEvent{Seq: l.seq, At: l.now(), Kind: EventNotice, Author: AuthorSystem, Text: truncatedNotice})
			l.size += int64(len(truncatedNotice))
			l.full = true
			return l.events[len(l.events)-1].At
		}
		l.seq++
		e.Seq, e.At = l.seq, l.now()
		l.events = append(l.events, e)
		l.size += int64(len(e.Text))
	}
	if len(l.events) == 0 {
		return time.Time{}
	}
	return l.events[len(l.events)-1].At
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
