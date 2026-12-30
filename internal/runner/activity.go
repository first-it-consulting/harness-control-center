package runner

import (
	"crypto/rand"
	"encoding/hex"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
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

// activityRingCap is how many events the ring holds: egress
// decisions are the chatty producer, 2,000 short events stay far below a
// megabyte and cover a busy minute with room to scroll back.
const activityRingCap = 2000

// ActivityEvent is one thing the runner did, as it crosses to the Control
// Center. Every field is a closed word or a validated name; Count is set
// only on a roll-up event, never bumped in place (a reader that already
// has a Seq never hears of it again, and "after" skips it).
type ActivityEvent struct {
	Seq   uint64    `json:"seq"`
	Time  time.Time `json:"time"`
	Kind  string    `json:"kind"` // job-state | update | tool | egress | gate | budget
	Level string    `json:"level"`
	Job   string    `json:"job,omitempty"`
	// Agent is the harness name the job was started with: the word a
	// person reads where the Control Center would otherwise print an
	// id. It is checked against the name grammar on both sides.
	Agent   string `json:"agent,omitempty"`
	Image   string `json:"image,omitempty"`
	Version string `json:"version,omitempty"`
	State   string `json:"state,omitempty"`
	Phase   string `json:"phase,omitempty"`
	Pkg     string `json:"pkg,omitempty"`
	Host    string `json:"host,omitempty"`
	Target  string `json:"target,omitempty"`
	Port    int    `json:"port,omitempty"`
	Verdict string `json:"verdict,omitempty"`
	Rule    string `json:"rule,omitempty"`
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
	Count   int    `json:"count,omitempty"`
	// Percent is the budget warning's threshold (80 or 95); 0 elsewhere.
	Percent int `json:"percent,omitempty"`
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
func ActivityJobState(job, agent string, from, to State) ActivityEvent {
	return ActivityEvent{Kind: "job-state", Level: "info", Job: activityJobID(job),
		Agent: activityAgent(agent), From: string(from), To: string(to)}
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
		level = "warn" // a failed update is what the page is read for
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
func ActivityToolFetch(job, agent, image, pkg string) ActivityEvent {
	if !activityPkgRe.MatchString(pkg) {
		return ActivityEvent{}
	}
	return ActivityEvent{Kind: "tool", Level: "info", Job: activityJobID(job),
		Agent: activityAgent(agent), Image: activityImage(image), Pkg: pkg}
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

// activityAgent keeps only a name the grammar allows: the Control
// Center checks it again, and a name that fails here never travels.
func activityAgent(name string) string {
	if spec.ValidName(name) {
		return name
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
	r.activityFold = map[string]*foldEntry{}
	r.activityJobs = map[string]*minuteCount{}
	r.activityRollStop = make(chan struct{})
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

// ActivityBoot is the id of this runner's lifetime: it changes when the
// runner starts over, and it is how a reader learns its cursor fell out
// of the current ring.
func (r *Runner) ActivityBoot() string {
	r.activityMu.Lock()
	defer r.activityMu.Unlock()
	return r.activityBoot
}

// ActivityNewest is the sequence number of the last event written.
func (r *Runner) ActivityNewest() uint64 {
	r.activityMu.Lock()
	defer r.activityMu.Unlock()
	return r.activitySeq
}

// ActivityStop closes when the runner shuts down; open activity streams
// end with it, so Shutdown never waits for one.
func (r *Runner) ActivityStop() <-chan struct{} { return r.activityRollStop }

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

// ActivityEgress is one egress decision: the host (already judged by
// grammar and the job's mask by the caller), what it became (host,
// address, invalid or secret), the port, the verdict (allowed, denied or
// failed) and the closed rule word of the refusing point.
func ActivityEgress(job, agent, host, target string, port int, verdict, rule string) ActivityEvent {
	switch verdict {
	case "allowed", "denied", "failed":
	default:
		return ActivityEvent{}
	}
	switch target {
	case "host", "address", "invalid", "secret":
	default:
		target = "invalid"
	}
	if target == "host" && !activityHostRe.MatchString(host) {
		target, host = "invalid", ""
	}
	if target != "host" {
		host = ""
	}
	if port < 1 || port > 65535 {
		port = 0
	}
	level := "info"
	if verdict != "allowed" {
		level = "warn" // a denial or a failure is what the page is read for
	}
	return ActivityEvent{Kind: "egress", Level: level, Job: activityJobID(job),
		Agent: activityAgent(agent),
		Host:  host, Target: target, Port: port, Verdict: verdict, Rule: activityRule(rule)}
}

// ActivityGate is one answered approval gate: allowed, denied, or denied
// by the gate's own timeout.
func ActivityGate(job, agent, verdict, rule string) ActivityEvent {
	if verdict != "allowed" && verdict != "denied" {
		return ActivityEvent{}
	}
	if rule != "" && rule != "timed-out" {
		rule = ""
	}
	level := "info"
	if verdict == "denied" {
		level = "warn"
	}
	return ActivityEvent{Kind: "gate", Level: level, Job: activityJobID(job),
		Agent: activityAgent(agent), Verdict: verdict, Rule: rule}
}

// ActivityBudget is a budget warning, naming its threshold, or the stop.
func ActivityBudget(job, agent string, warn bool, pct int) ActivityEvent {
	level := "error"
	if warn {
		if pct != 80 && pct != 95 {
			return ActivityEvent{}
		}
		level = "warn"
	} else {
		pct = 0
	}
	return ActivityEvent{Kind: "budget", Level: level, Job: activityJobID(job),
		Agent: activityAgent(agent), Percent: pct}
}

var (
	activityHostRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?)+$`)
	activityRuleRe = regexp.MustCompile(`^[a-z-]{1,32}$`)
)

func activityRule(r string) string {
	if activityRuleRe.MatchString(r) {
		return r
	}
	return ""
}

// egressJobPerMinute is how many egress decisions one job may write in a
// minute before the rest are counted: an agent that hammers a
// blocked host fills a counter, not the ring.
const (
	egressJobPerMinute = 30
	// activityQuietAllowed is how many minutes of quiet an allowed key
	// survives: a local model may think for many minutes between two
	// calls, and its steady traffic must stay one line. Denied and
	// failed keys are forgotten after one quiet minute, because a
	// refusal worth re-reporting comes in bursts, not in hours.
	activityQuietAllowed = 30
)

// foldEntry remembers that the first line of one kind was written. The
// key stays "seen" until it was quiet for a whole minute; until then
// repeats only count up. Allowed keys write no minute roll at all: the
// first one at once, the total when the job ends (or when the key goes
// quiet, so the total is never lost). Denied and failed roll once a
// minute.
type foldEntry struct {
	minute  int64 // minute of the last decision of this kind
	n       int   // repeats since the last roll (allowed: since the first)
	allowed bool
	tmpl    ActivityEvent // the first line, for the roll-up's shape
}

// minuteCount bounds how many NEW lines a job writes per minute -
// folded repeats do not spend the cap. The over-cap counts are kept per
// verdict class and rolled as events naming their verdict; the allowed
// cap waits for the job's end like its fold totals do.
type minuteCount struct {
	minute        int64
	agent         string // the job's harness name, for over-cap roll-ups
	allowedShown  int
	denyFailShown int
	capAllowed    int
	capDeny       int
	capFail       int
}

// egressActivity returns the hook one job's proxy reports through. The
// host arrives as the agent asked for it: lower-cased, judged by
// spec.ValidateHostName, and run through the job's own console mask
// compared case-insensitively. A secret the job holds therefore cannot
// leave through a host name - and the agent learns nothing new by
// trying, because the mask is the same one its console already uses.
// What the mask does not catch: a secret transformed or hashed before
// use, and a secret cut into labels ("abc123" as "abc.123.example.com").
func (r *Runner) egressActivity(job, agent string, secrets []string) func(host string, port int, allowed bool, rule string) {
	values := make([]string, 0, 2*len(secrets))
	for _, v := range secrets {
		values = append(values, v, strings.ToLower(v))
	}
	pieces := secretPieces(values)
	return func(host string, port int, allowed bool, rule string) {
		verdict := "denied"
		switch {
		case allowed:
			verdict = "allowed"
		case rule == "resolve" || rule == "connect" || rule == "checked":
			verdict = "failed" // not refused: not reached
		}
		h := spec.NormalizeHost(host)
		target := "host"
		if err := spec.ValidateHostName(h); err != nil {
			if _, perr := netip.ParseAddr(strings.Trim(h, "[]")); perr == nil {
				target = "address"
			} else {
				target = "invalid"
			}
			h = ""
		}
		if h != "" && string(maskWith(pieces, []byte(h))) != h {
			target, h = "secret", ""
		}
		r.activityEgress(ActivityEgress(job, agent, h, target, port, verdict, rule))
	}
}

// activityEgress applies the fold: the first decision of a kind is an
// event at once, repeats count up, denied and failed become one roll-up
// event with its own Seq when the minute rolls (and at the job's end),
// allowed only total at the job's end. Past egressJobPerMinute NEW lines
// per verdict class and minute the rest count into the job's over-cap
// roll-up. Like activityAdd it takes only its own mutex and does no I/O.
func (r *Runner) activityEgress(ev ActivityEvent) {
	if ev.Kind == "" {
		return
	}
	now := r.cfg.Now()
	if ev.Time.IsZero() {
		ev.Time = now
	}
	minute := now.Unix() / 60
	var out []ActivityEvent
	r.activityMu.Lock()
	jm := r.activityJobs[ev.Job]
	if jm == nil {
		jm = &minuteCount{minute: minute}
		r.activityJobs[ev.Job] = jm
	}
	if jm.agent == "" {
		jm.agent = ev.Agent
	}
	if jm.minute != minute {
		// The minute rolled: a denied or failed over-cap count from an
		// older minute gets its roll-up now; the allowed one waits.
		if jm.capDeny > 0 {
			out = append(out, capEvent(ev.Job, jm.agent, "denied", jm.capDeny, now))
			jm.capDeny = 0
		}
		if jm.capFail > 0 {
			out = append(out, capEvent(ev.Job, jm.agent, "failed", jm.capFail, now))
			jm.capFail = 0
		}
		jm.minute, jm.allowedShown, jm.denyFailShown = minute, 0, 0
	}
	allowed := ev.Verdict == "allowed"
	k := foldKey(ev)
	fp := r.activityFold[k]
	if fp != nil {
		// A repeat writes no line, so it never spends the cap.
		if !allowed && fp.minute < minute && fp.n > 0 {
			out = append(out, rollUp(*fp, now))
			fp.n = 0
		}
		fp.minute = minute
		fp.n++
		r.activityMu.Unlock()
		r.addAll(out)
		return
	}
	// A first line: only these count against the cap.
	if allowed {
		if jm.allowedShown >= egressJobPerMinute {
			jm.capAllowed++
			r.activityMu.Unlock()
			r.addAll(out)
			return
		}
		jm.allowedShown++
	} else {
		if jm.denyFailShown >= egressJobPerMinute {
			if ev.Verdict == "failed" {
				jm.capFail++
			} else {
				jm.capDeny++
			}
			r.activityMu.Unlock()
			r.addAll(out)
			return
		}
		jm.denyFailShown++
	}
	r.activityFold[k] = &foldEntry{minute: minute, allowed: allowed, tmpl: ev}
	r.activityMu.Unlock()
	r.addAll(out)
	r.activityAdd(ev)
}

func foldKey(ev ActivityEvent) string {
	return ev.Job + "|" + ev.Target + "|" + ev.Host + "|" + strconv.Itoa(ev.Port) + "|" + ev.Verdict + "|" + ev.Rule
}

func rollUp(fp foldEntry, now time.Time) ActivityEvent {
	ev := fp.tmpl
	ev.Count = fp.n
	ev.Time = now
	return ev
}

func capEvent(job, agent, verdict string, n int, now time.Time) ActivityEvent {
	level := "info"
	if verdict != "allowed" {
		level = "warn"
	}
	return ActivityEvent{Kind: "egress", Level: level, Job: job, Agent: agent,
		Verdict: verdict, Rule: "over-cap", Count: n, Time: now}
}

func (r *Runner) addAll(evs []ActivityEvent) {
	for _, e := range evs {
		r.activityAdd(e)
	}
}

// rollActivity is the timer's sweep: denied and failed counts from a
// past minute roll once; a key quiet for a whole minute is forgotten
// (its allowed total, if any, is written first, so it is never lost) -
// that is also what drops the state a late refusal recreates after the
// job's end. Like activityAdd it takes only its own mutex and no I/O.
func (r *Runner) rollActivity() {
	now := r.cfg.Now()
	m := now.Unix() / 60
	var out []ActivityEvent
	r.activityMu.Lock()
	for k, fp := range r.activityFold {
		if fp.minute >= m {
			continue
		}
		if !fp.allowed && fp.n > 0 {
			out = append(out, rollUp(*fp, now))
			fp.n = 0
		}
		if !fp.allowed && fp.minute < m-1 {
			delete(r.activityFold, k)
		}
		// An allowed key is kept for activityQuietAllowed quiet
		// minutes: a local model thinks longer than a minute, and its
		// steady traffic must stay one line, not one per minute.
		if fp.allowed && fp.minute < m-activityQuietAllowed {
			if fp.n > 0 {
				out = append(out, rollUp(*fp, now))
			}
			delete(r.activityFold, k)
		}
	}
	for j, jm := range r.activityJobs {
		if jm.minute >= m {
			continue
		}
		if jm.capDeny > 0 {
			out = append(out, capEvent(j, jm.agent, "denied", jm.capDeny, now))
			jm.capDeny = 0
		}
		if jm.capFail > 0 {
			out = append(out, capEvent(j, jm.agent, "failed", jm.capFail, now))
			jm.capFail = 0
		}
		if jm.minute < m-1 {
			if jm.capAllowed > 0 {
				out = append(out, capEvent(j, jm.agent, "allowed", jm.capAllowed, now))
				jm.capAllowed = 0
			}
			delete(r.activityJobs, j)
		}
	}
	r.activityMu.Unlock()
	r.addAll(out)
}

// rollActivityJob writes everything the job still owes - fold totals
// (allowed included) and every pending over-cap count - and forgets the
// job's state, so nothing of a finished job is held.
func (r *Runner) rollActivityJob(job string) {
	now := r.cfg.Now()
	var out []ActivityEvent
	r.activityMu.Lock()
	prefix := job + "|"
	for k, fp := range r.activityFold {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		if fp.n > 0 {
			out = append(out, rollUp(*fp, now))
		}
		delete(r.activityFold, k)
	}
	if jm := r.activityJobs[job]; jm != nil {
		if jm.capAllowed > 0 {
			out = append(out, capEvent(job, jm.agent, "allowed", jm.capAllowed, now))
		}
		if jm.capDeny > 0 {
			out = append(out, capEvent(job, jm.agent, "denied", jm.capDeny, now))
		}
		if jm.capFail > 0 {
			out = append(out, capEvent(job, jm.agent, "failed", jm.capFail, now))
		}
		delete(r.activityJobs, job)
	}
	r.activityMu.Unlock()
	r.addAll(out)
}

// activityRollLoop is the minute roll's timer: a quiet minute after a
// busy one still gets its summary. It ends with Shutdown through its own
// channel - never by reading r.root, which Shutdown renews under r.mu.
func (r *Runner) activityRollLoop() {
	// half a minute late at worst, cheap enough to run always
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-r.activityRollStop:
			return
		case <-t.C:
			r.rollActivity()
		}
	}
}
