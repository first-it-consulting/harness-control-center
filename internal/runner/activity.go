package runner

import (
	"crypto/rand"
	"encoding/hex"
	"regexp"
	"strings"
	"time"
)

// The runner's own activity ring (ADR-0034 phase 2): the things a person
// reading the Activity page wants to see from this runner - job state
// changes, update states and phases, tool fetches, and from task 2 on the
// egress, gate and budget decisions. It is memory only: the runner writes
// no activity file, the Control Center owns the file.
//
// The wire shape carries no sentence, no source and no runner name on
// purpose: the Control Center stamps those from the connection it opened
// and writes the sentence itself. A runner can therefore never speak as
// "control", as another runner, or in words of its own.

// activityRingCap is how many events the ring holds (my choice): egress
// decisions are the chatty producer, 2,000 short events stay far below a
// megabyte and cover a busy minute with room to scroll back.
const activityRingCap = 2000

// ActivityEvent is one thing the runner did, as it crosses to the Control
// Center. Every field is a closed word or a validated name; Count is set
// only on a roll-up event, never bumped in place (a reader that already
// has a Seq never hears of it again, and "after" skips it).
type ActivityEvent struct {
	Seq     uint64    `json:"seq"`
	Time    time.Time `json:"time"`
	Kind    string    `json:"kind"` // job-state | update | tool | egress | gate | budget
	Level   string    `json:"level"`
	Job     string    `json:"job,omitempty"`
	Image   string    `json:"image,omitempty"`
	Version string    `json:"version,omitempty"`
	State   string    `json:"state,omitempty"`
	Phase   string    `json:"phase,omitempty"`
	Pkg     string    `json:"pkg,omitempty"`
	Host    string    `json:"host,omitempty"`
	Target  string    `json:"target,omitempty"`
	Port    int       `json:"port,omitempty"`
	Verdict string    `json:"verdict,omitempty"`
	Rule    string    `json:"rule,omitempty"`
	From    string    `json:"from,omitempty"`
	To      string    `json:"to,omitempty"`
	Count   int       `json:"count,omitempty"`
}

// activityMapPhase maps a build script's "==" line to a closed word. Build
// phases are the script's own text - even a hostile script - and only the
// shapes below are ever stored; everything else is left out.
func activityMapPhase(phase string) (string, bool) {
	p := strings.ToLower(strings.TrimSpace(phase))
	for _, w := range []struct{ prefix, word string }{
		{"kernel", "kernel"}, {"image", "image"}, {"fetching", "fetching"}, {"cache:", "cache"},
	} {
		if strings.HasPrefix(p, w.prefix) {
			return w.word, true
		}
	}
	return "", false
}

// ActivityJobState says a job moved from one state to the next.
func ActivityJobState(job string, from, to State) ActivityEvent {
	return ActivityEvent{Kind: "job-state", Level: "info", Job: activityJobID(job),
		From: string(from), To: string(to)}
}

// ActivityUpdateState says an image's update wore one of its five states.
// A state outside the closed set, or a version that is not a version, is
// no event at all.
func ActivityUpdateState(image, version, state string) ActivityEvent {
	switch state {
	case HarnessUpdateBuilding, HarnessUpdateWaiting, HarnessUpdateReady, HarnessUpdateFailed, HarnessUpdateDeleted:
	default:
		return ActivityEvent{}
	}
	level := "info"
	if state == HarnessUpdateFailed {
		level = "warn" // my choice: a failed update is worth the colour
	}
	return ActivityEvent{Kind: "update", Level: level, Image: activityImage(image),
		Version: activityVersion(version), State: state}
}

// ActivityUpdatePhase says a running build reported a phase; only the
// closed mapping's words pass.
func ActivityUpdatePhase(image, version, phase string) ActivityEvent {
	word, ok := activityMapPhase(phase)
	if !ok {
		return ActivityEvent{}
	}
	return ActivityEvent{Kind: "update", Level: "info", Image: activityImage(image),
		Version: activityVersion(version), Phase: word}
}

// ActivityToolFetch says the runner pulled one package from a mirror for a
// job (or for a check, when no job is known yet).
func ActivityToolFetch(job, image, pkg string) ActivityEvent {
	if !activityPkgRe.MatchString(pkg) {
		return ActivityEvent{}
	}
	return ActivityEvent{Kind: "tool", Level: "info", Job: activityJobID(job),
		Image: activityImage(image), Pkg: pkg}
}

var (
	// activityJobIDRe is a job id as randomID makes them; anything else
	// (a test id, a crafted one) is not stored, the event still stands.
	activityJobIDRe = regexp.MustCompile(`^job-[0-9a-f]{16}$`)
	activityPkgRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9+._-]{0,63}$`)
)

func activityJobID(id string) string {
	if activityJobIDRe.MatchString(id) {
		return id
	}
	return ""
}

func activityImage(s string) string {
	if ImageRe.MatchString(s) {
		return s
	}
	return ""
}

func activityVersion(s string) string {
	if s == "" || SemverRe.MatchString(s) {
		return s
	}
	return ""
}

// initActivity sets the ring's living parts: a fresh boot id (the Control
// Center reads it to notice that the numbers started over) and the shared
// wake-up signal.
func (r *Runner) initActivity() {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	r.activityBoot = hex.EncodeToString(b)
	r.activityNotify = make(chan struct{}, 1)
	r.activityEvents = make([]ActivityEvent, 0, 256)
}

// activityAdd stores one event. It takes its own mutex only - never
// another lock, never I/O: transitionLocked calls it under r.mu and the
// update sites call it under updateMu. An event with no kind (a rejected
// constructor) is dropped.
func (r *Runner) activityAdd(ev ActivityEvent) {
	if ev.Kind == "" {
		return
	}
	if ev.Time.IsZero() {
		ev.Time = r.cfg.Now()
	}
	r.activityMu.Lock()
	r.activitySeq++
	ev.Seq = r.activitySeq
	r.activityEvents = append(r.activityEvents, ev)
	if n := len(r.activityEvents); n > activityRingCap {
		keep := make([]ActivityEvent, activityRingCap)
		copy(keep, r.activityEvents[n-activityRingCap:])
		r.activityEvents = keep
	}
	r.activityMu.Unlock()
	select {
	case r.activityNotify <- struct{}{}:
	default: // somebody will look anyway; the signal is coalesced
	}
}

// activityRing copies out the events after the given seq, oldest first,
// at most limit of them (limit <= 0: all). This is what the /v1/activity
// handler reads: a cursor over the ring, never a channel of drops.
func (r *Runner) activityRing(after uint64, limit int) []ActivityEvent {
	r.activityMu.Lock()
	defer r.activityMu.Unlock()
	var out []ActivityEvent
	for _, e := range r.activityEvents {
		if e.Seq > after {
			if limit > 0 && len(out) >= limit {
				break
			}
			out = append(out, e)
		}
	}
	return out
}

// SubscribeActivity hands out what a reader of /v1/activity needs: the
// events already after "after" (the caller reads further from the ring by
// cursor, at most its batch limit at a time) and the shared wake-up
// signal. Nothing is dropped for a slow reader: it only loses what left
// the ring. Read the ring first, then wait on notify, then read again -
// stop is there for symmetry.
func (r *Runner) SubscribeActivity(after uint64) (history []ActivityEvent, notify <-chan struct{}, stop func()) {
	return r.activityRing(after, 0), r.activityNotify, func() {}
}
