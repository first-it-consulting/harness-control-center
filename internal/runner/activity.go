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
// Center reads it to notice that the numbers started over), the fixed
// ring, the wake-up broadcast and the two small memories that keep the
// waiting state and the build phases from repeating themselves.
func (r *Runner) initActivity() {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	r.activityBoot = hex.EncodeToString(b)
	r.activityRingBuf = make([]ActivityEvent, activityRingCap)
	r.activityWake = make(chan struct{})
	r.activityStates = map[string]string{}
	r.activityPhases = map[string]string{}
}

// activityAdd stores one event. It takes its own mutex only - never
// another lock, never I/O: transitionLocked calls it under r.mu and the
// update sites call it under updateMu. An event with no kind (a rejected
// constructor) is dropped. The ring is a fixed index ring: a full ring
// overwrites its oldest slot, it never copies itself. Waking is a
// broadcast: the current channel is closed and a fresh one takes its
// place, so every reader waiting on the batch it read wakes for the next.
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
	if r.activityCount < activityRingCap {
		r.activityRingBuf[r.activityCount] = ev
		r.activityCount++
	} else {
		r.activityRingBuf[r.activityHead] = ev
		r.activityHead = (r.activityHead + 1) % activityRingCap
	}
	close(r.activityWake)
	r.activityWake = make(chan struct{})
	r.activityMu.Unlock()
}

// ActivityAfter is the one method a reader of /v1/activity loops over:
// the events after the given seq, oldest first, at most limit of them
// (limit <= 0: all), and the channel to wait on for the next batch. The
// batch and the channel come from the same lock hold, so an event cannot
// slip between reading and waiting; nothing is dropped for a slow reader,
// which only loses what left the ring.
func (r *Runner) ActivityAfter(after uint64, limit int) (events []ActivityEvent, more <-chan struct{}) {
	r.activityMu.Lock()
	defer r.activityMu.Unlock()
	start := 0
	if r.activityCount == activityRingCap {
		start = r.activityHead // oldest lives there once the ring wraps
	}
	for i := 0; i < r.activityCount; i++ {
		e := r.activityRingBuf[(start+i)%activityRingCap]
		if e.Seq > after {
			if limit > 0 && len(events) >= limit {
				break
			}
			events = append(events, e)
		}
	}
	return events, r.activityWake
}

// activityUpdateState records an update state with its one guard: the
// waiting state is worn inside a poll loop of 100 ms, so it is recorded
// only when the image's last recorded state was not already waiting.
// A fresh building clears the phase memory: it is a new build.
func (r *Runner) activityUpdateState(image, version, state string) {
	ev := ActivityUpdateState(image, version, state)
	if ev.Kind == "" {
		return
	}
	r.activityMu.Lock()
	if state == HarnessUpdateWaiting && r.activityStates[image] == HarnessUpdateWaiting {
		r.activityMu.Unlock()
		return
	}
	r.activityStates[image] = state
	if state == HarnessUpdateBuilding {
		delete(r.activityPhases, image)
	}
	r.activityMu.Unlock()
	r.activityAdd(ev)
}

// activityUpdatePhase records a mapped build phase only when its word
// differs from the last word recorded for this image's build: the script
// prints one "fetching" line per package, and one build is one story.
func (r *Runner) activityUpdatePhase(image, version, phase string) {
	ev := ActivityUpdatePhase(image, version, phase)
	if ev.Kind == "" {
		return
	}
	r.activityMu.Lock()
	if r.activityPhases[image] == ev.Phase {
		r.activityMu.Unlock()
		return
	}
	r.activityPhases[image] = ev.Phase
	r.activityMu.Unlock()
	r.activityAdd(ev)
}
