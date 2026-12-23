package control

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/activity"
	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// runnerEvents is the Control Center's watcher for the runners' own
// activity streams (ADR-0034 phase 2). One goroutine per configured
// runner follows GET /v1/activity; what arrives is trusted as little as
// a browser would be - every field is re-checked against closed sets
// and grammar, a bad line is dropped and counted, and nothing a runner
// sends becomes free text. Accepted events get their sequence from the
// Control Center's one number line, live in a ring of their own (1,000
// per runner, so one chatty runner cannot wash the others) and in their
// own file, and the page reads both rings merged.
//
// The cursor is per runner {boot, seq}: the boot says which lifetime
// the numbers belong to; a new boot means the runner started over and
// the answer comes from the start. The pair is kept in a small 0600
// file (activity-runners.seq) written only after the events themselves
// reached the log file - a crash costs at most the last batch twice,
// and a duplicate is dropped by the cursor anyway.
type runnerEvents struct {
	s   *Server
	dir string

	file *activity.Stream // the runner file: activity-runners.jsonl

	mu       sync.Mutex
	rings    map[string][]activity.Event
	cursor   map[string]*runCursor
	badLines map[string]uint64
	wakes    map[string]chan struct{}
	watchers map[string]*runWatcher
	// lastSubmit remembers when a POST /v1/jobs through this Control
	// Center succeeded: the runner's own start line stays quiet for a run
	// the Control Center already announced.
	lastSubmit map[string]time.Time
	// ckpt is the highest cursor state the seq file may claim.
	checkpointed map[string]uint64

	ctx      context.Context
	syncCh   chan struct{}
	cancel   context.CancelFunc
	loopDone chan struct{}
	ckDone   chan struct{}
	closeOne sync.Once
}

type runCursor struct {
	boot string
	// seq is the runner's own newest accepted sequence (the after= of
	// the next stream); gseq is the Control Center number the same
	// event got: the checkpoint may only claim the pair once the event
	// behind gseq - a number from the same line as the file's - is in
	// the file. Comparing seq against the file would mix two lines.
	seq  uint64
	gseq uint64
}

// runWatcher is one runner's watcher: its cancel and the config shape
// (socket or ssh host) it was started for - a changed shape is a
// different runner and the old watcher ends.
type runWatcher struct {
	cancel context.CancelFunc
	key    string
}

const (
	// runRingCap is how many events one runner may hold in memory:
	// enough for a busy hour of decisions after folding, small enough
	// that a dozen runners cost nothing.
	runRingCap = 1000
	// maxSeqBound bounds what a runner may claim as its newest or wear
	// in a line: no runner writes a trillion events, and without this a
	// crafted seq = 2^64-1 would poison the cursor or the gap line. A
	// sequence outside (cursor, head.newest + arrived] is a bad line:
	// dropped and counted, the cursor stays.
	maxSeqBound = 1 << 40
	// maxCountBound bounds a folded repeat count the same way.
	maxCountBound = 1_000_000
	// maxVersionLen bounds a semver the way the grammar does not.
	maxVersionLen = 64
	// startQuiet is how long a runner's own "started" line stays quiet
	// after this Control Center submitted a job there: it already wrote
	// "Started a run:" for it.
	startQuiet = 10 * time.Second
)

var runnerBootRe = regexp.MustCompile(`^[0-9a-f]{16}$`)

// wireEvent mirrors a runner's ActivityEvent JSON; unknown fields are
// ignored, so a runner that grows fields cannot smuggle anything in.
// Next to each string: the check it must pass before it can appear in
// a sentence - a field without a check is a field that is never shown.
// The reflection test feeds hostile text through every string field, so
// a field added later without a check is caught there.
type wireEvent struct {
	Seq     uint64    `json:"seq"`     // bounded: cursor < seq <= head.newest + arrived
	Time    time.Time `json:"time"`    // clamped: zero or future becomes now
	Kind    string    `json:"kind"`    // wireKinds (closed)
	Level   string    `json:"level"`   // never used: the level is ours to choose
	Job     string    `json:"job"`     // jobIDRe, and required where the kind bears a job
	Image   string    `json:"image"`   // imgRe, never empty for an update (both branches)
	Version string    `json:"version"` // runner.SemverRe and at most 64 chars
	State   string    `json:"state"`   // wireStates / updateStats (closed)
	Phase   string    `json:"phase"`   // phaseRe (closed)
	Pkg     string    `json:"pkg"`     // pkgRe (grammar)
	Host    string    `json:"host"`    // spec.ValidateHostName, only when target is "host"; forced empty otherwise
	Target  string    `json:"target"`  // targets (closed)
	Port    int       `json:"port"`    // 0..65535, else zeroed
	Verdict string    `json:"verdict"` // verdicts (closed)
	Rule    string    `json:"rule"`    // ruleWordsOK (closed)
	Count   int       `json:"count"`   // 0..maxCountBound, else zeroed
	Percent int       `json:"percent"` // 0, 80 or 95
}

func newRunnerEvents(s *Server) *runnerEvents {
	re := &runnerEvents{
		s: s, dir: s.dir,
		rings: map[string][]activity.Event{}, cursor: map[string]*runCursor{},
		badLines: map[string]uint64{}, wakes: map[string]chan struct{}{},
		watchers: map[string]*runWatcher{}, lastSubmit: map[string]time.Time{},
		checkpointed: map[string]uint64{},
		syncCh:       make(chan struct{}, 1),
	}
	f, err := activity.New(activity.Config{Dir: s.dir, File: "activity-runners.jsonl", RealCap: 64})
	if err != nil {
		s.log.Warn("activity: runner log unavailable", "err", err)
		return nil
	}
	re.file = f
	re.loadTail()
	re.loadCheckpoint()
	re.ctx, re.cancel = context.WithCancel(context.Background())
	re.loopDone = make(chan struct{})
	re.ckDone = make(chan struct{})
	go re.loop()
	go re.checkpointLoop()
	return re
}

// loadTail refills the per-runner rings from the file tail and keeps the
// one number line ahead of every sequence it sees.
func (re *runnerEvents) loadTail() {
	path := filepath.Join(re.dir, "activity-runners.jsonl")
	var maxSeq uint64
	for _, ev := range activity.ReadTail(path, runRingCap*4) {
		if ev.Runner == "" {
			continue
		}
		if ev.Seq > maxSeq {
			maxSeq = ev.Seq
		}
		re.rings[ev.Runner] = ringPush(re.rings[ev.Runner], ev)
	}
	if maxSeq > 0 {
		re.s.activity.AdoptSeq(maxSeq)
	}
}

func (re *runnerEvents) ckptPath() string { return filepath.Join(re.dir, "activity-runners.seq") }

func (re *runnerEvents) loadCheckpoint() {
	b, err := os.ReadFile(re.ckptPath())
	if err != nil {
		return
	}
	var m map[string]struct {
		Boot string `json:"boot"`
		Seq  uint64 `json:"seq"`
	}
	if json.Unmarshal(b, &m) != nil {
		return
	}
	for name, c := range m {
		if !runnerBootRe.MatchString(c.Boot) {
			continue
		}
		re.cursor[name] = &runCursor{boot: c.Boot, seq: c.Seq}
		re.checkpointed[name] = c.Seq
	}
}

// loop keeps one watcher per configured runner: it starts watchers for
// names the config gained, and ends them when a runner is removed or
// renamed (a rename is a different name: the old watcher ends).
func (re *runnerEvents) loop() {
	defer close(re.loopDone)
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	re.sync()
	for {
		select {
		case <-re.ctx.Done():
			return
		case <-t.C:
			re.sync()
		case <-re.syncCh:
			re.sync()
		}
	}
}

// sync is one pass of the watcher bookkeeping.
func (re *runnerEvents) sync() {
	re.s.mu.Lock()
	desired := map[string]string{}
	for _, r := range re.s.cfg.Runners {
		desired[r.Name] = r.Socket + "\x00" + r.SSH
	}
	re.s.mu.Unlock()
	re.mu.Lock()
	defer re.mu.Unlock()
	for name, key := range desired {
		if w, ok := re.watchers[name]; ok {
			if w.key == key {
				continue
			}
			w.cancel()
		}
		ctx, cancel := context.WithCancel(re.ctx)
		re.watchers[name] = &runWatcher{cancel: cancel, key: key}
		go re.watch(ctx, name)
	}
	for name, w := range re.watchers {
		if _, ok := desired[name]; !ok {
			w.cancel()
			delete(re.watchers, name)
		}
	}
}

// wake pokes a runner's watcher now: the reach edge says it answers
// again, and a stream should open at once instead of on the backoff
// timer. A 404 (no /v1/activity: an older runner) also waits only for
// this.
func (re *runnerEvents) wake(name string) {
	if re == nil {
		return
	}
	re.mu.Lock()
	ch, ok := re.wakes[name]
	if !ok {
		ch = make(chan struct{}, 1)
		re.wakes[name] = ch
	}
	re.mu.Unlock()
	select {
	case ch <- struct{}{}:
	default:
	}
}

// noteSubmit remembers that this Control Center started a job on a
// runner, so the runner's own start line does not say it twice.
func (re *runnerEvents) noteSubmit(name string) {
	if re == nil {
		return
	}
	re.mu.Lock()
	re.lastSubmit[name] = time.Now()
	re.mu.Unlock()
}

// watch is one runner's stream loop: connect, read, and on any error
// wait and try again, backing off to five minutes. A runner that does
// not know the route (404) stays quiet until it is reached again.
func (re *runnerEvents) watch(ctx context.Context, name string) {
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		c, err := re.s.client(name)
		if err != nil {
			if !re.waitOrWake(ctx, name, backoff) {
				return
			}
			backoff = min(backoff*2, 5*time.Minute)
			continue
		}
		re.mu.Lock()
		cur := re.cursor[name]
		if cur == nil {
			cur = &runCursor{}
			re.cursor[name] = cur
		}
		after, boot := cur.seq, cur.boot
		re.mu.Unlock()
		if boot != "" && !runnerBootRe.MatchString(boot) {
			boot = ""
		}
		s := &runSession{re: re, name: name, cur: cur}
		_, err = c.FollowActivity(ctx, after, boot, s.head, s.line)
		if ctx.Err() != nil {
			return
		}
		if s.gotSomething {
			backoff = 2 * time.Second // it does know the route; a break is a break
		}
		var ae *runnerd.APIError
		if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
			// An older runner: no news, and no hammering - wait for the
			// reach edge.
			if !re.waitOrWake(ctx, name, 0) {
				return
			}
			continue
		}
		if !re.waitOrWake(ctx, name, backoff) {
			return
		}
		backoff = min(backoff*2, 5*time.Minute)
	}
}

// waitOrWake waits for the wake channel, or the timer (no timer when
// withTimer is false); false means the watcher must end.
func (re *runnerEvents) waitOrWake(ctx context.Context, name string, d time.Duration) bool {
	re.mu.Lock()
	ch, ok := re.wakes[name]
	if !ok {
		ch = make(chan struct{}, 1)
		re.wakes[name] = ch
	}
	re.mu.Unlock()
	var timer <-chan time.Time
	if d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		timer = t.C
	}
	select {
	case <-ctx.Done():
		return false
	case <-ch:
		return true
	case <-timer:
		return true
	}
}

// runSession is one open stream: it validates, folds nothing (the
// runner already folded), stamps the one number line, and moves the
// cursor.
type runSession struct {
	re         *runnerEvents
	name       string
	cur        *runCursor
	headNewest uint64
	arrived    uint64 // events accepted since the head line
	missedSent bool
	// gotSomething says the runner answered the stream at all: it knows
	// the route, so a break is worth a quick retry, not longer backoff.
	gotSomething bool
}

func (s *runSession) head(boot string, newest uint64) bool {
	if newest > maxSeqBound {
		return false // a head that promises more than a runner could write ends the stream
	}
	s.headNewest = newest
	s.re.mu.Lock()
	if s.cur.boot != boot {
		// A different lifetime: the numbers start over.
		s.cur.boot, s.cur.seq = boot, 0
	}
	s.re.mu.Unlock()
	s.gotSomething = true
	return true
}

// line judges one raw line. Bad lines are dropped and counted; the
// cursor only ever moves on an accepted line, so a line without a
// readable seq cannot strand it.
func (s *runSession) line(raw []byte) bool {
	var w wireEvent
	if json.Unmarshal(raw, &w) != nil {
		s.re.count(s.name)
		return true
	}
	// Bounded sequence: it must lie between the cursor and what the
	// head promised plus what has arrived since. Anything else is a bad
	// line, counted, and the cursor stays.
	s.re.mu.Lock()
	cur := *s.cur
	s.re.mu.Unlock()
	if w.Seq <= cur.seq {
		// A replay after a reconnect: seen, dropped quietly - a runner
		// that replays its ring is honest, not hostile.
		return true
	}
	if w.Seq > s.headNewest+s.arrived {
		s.re.count(s.name)
		return true
	}
	ev, kind := s.validate(w)
	if kind == lineBad {
		s.re.count(s.name)
		return true
	}
	advance := func(g uint64) {
		s.re.mu.Lock()
		s.cur.seq = w.Seq
		if g != 0 {
			s.cur.gseq = g
		}
		s.re.mu.Unlock()
		s.arrived++
	}
	if kind == lineMachine {
		// queued, provisioning, over_budget: the machine's steps. They
		// move the cursor (they were reported) but never make a line.
		advance(0)
		return true
	}
	// A gap: the runner's ring dropped what we missed. One calm line
	// per reconnect, not one per event.
	if !s.missedSent && cur.seq > 0 && w.Seq > cur.seq+1 {
		s.missedSent = true
		gap := activity.MissedWords(s.name, w.Seq-cur.seq-1)
		s.re.stampAndStore(s.name, gap)
	}
	if w.Kind == "job-state" && w.State == "running" && s.re.recentSubmit(s.name) {
		// The Control Center started this run and said so already.
		advance(0)
		return true
	}
	g := s.re.stampAndStore(s.name, ev)
	advance(g)
	return true
}

var (
	wireKinds   = map[string]bool{"job-state": true, "update": true, "tool": true, "egress": true, "gate": true, "budget": true}
	wireStates  = map[string]bool{"queued": true, "provisioning": true, "running": true, "succeeded": true, "failed": true, "timed_out": true, "cancelled": true, "over_budget": true, "awaiting_approval": true, "waiting": true}
	updateStats = map[string]bool{"building": true, "waiting": true, "ready": true, "failed": true, "deleted": true}
	verdicts    = map[string]bool{"allowed": true, "denied": true, "failed": true}
	targets     = map[string]bool{"host": true, "address": true, "invalid": true, "secret": true}
	ruleWordsOK = map[string]bool{"": true, "malformed": true, "method": true, "target": true, "allowlist": true, "addresses": true, "no-ca": true, "resolve": true, "connect": true, "checked": true, "local": true, "timed-out": true, "over-cap": true}
)

// lineResult says what one parsed line became.
type lineResult int

const (
	lineOK lineResult = iota
	lineMachine
	lineBad
)

// validate judges every field against closed sets and grammar and
// builds the sentence.
func (s *runSession) validate(w wireEvent) (activity.Event, lineResult) {
	if !wireKinds[w.Kind] {
		return activity.Event{}, lineBad
	}
	if w.Job != "" && !jobIDRe.MatchString(w.Job) {
		return activity.Event{}, lineBad
	}
	needsJob := w.Kind == "job-state" || w.Kind == "egress" || w.Kind == "gate" || w.Kind == "budget"
	if needsJob && w.Job == "" {
		return activity.Event{}, lineBad
	}
	now := time.Now()
	if w.Time.IsZero() || w.Time.After(now) {
		w.Time = now // the runner's own clock may be wrong; the event is ours from now on
	}
	switch w.Kind {
	case "job-state":
		if !wireStates[w.State] {
			return activity.Event{}, lineBad
		}
		ev, ok := activity.JobStateWords(s.name, w.Job, w.State)
		if !ok {
			return activity.Event{}, lineMachine
		}
		return ev, lineOK
	case "update":
		// The image is checked first and must be there for both
		// branches: an update line without one would read "st builds .".
		if !runnerImageName(w.Image) {
			return activity.Event{}, lineBad
		}
		if w.Version != "" && (len(w.Version) > maxVersionLen || !runner.SemverRe.MatchString(w.Version)) {
			return activity.Event{}, lineBad
		}
		if w.Phase != "" {
			if !phaseWord(w.Phase) {
				return activity.Event{}, lineBad
			}
			return activity.PhaseWords(s.name, w.Image, w.Phase), lineOK
		}
		if !updateStats[w.State] {
			return activity.Event{}, lineBad
		}
		ev, ok := activity.UpdateWords(s.name, w.Image, w.Version, w.State)
		if !ok {
			return activity.Event{}, lineMachine
		}
		return ev, lineOK
	case "tool":
		if !toolPkg(w.Pkg) {
			return activity.Event{}, lineBad
		}
		return activity.ToolWords(s.name, w.Pkg), lineOK
	case "egress":
		if !verdicts[w.Verdict] || !targets[w.Target] || !ruleWordsOK[w.Rule] {
			return activity.Event{}, lineBad
		}
		if w.Port < 0 || w.Port > 65535 {
			w.Port = 0
		}
		if w.Count < 0 || w.Count > maxCountBound {
			w.Count = 0
		}
		if w.Target == "host" {
			if w.Host == "" || spec.ValidateHostName(w.Host) != nil {
				return activity.Event{}, lineBad
			}
		} else {
			w.Host = "" // a non-host target never carries a host, whatever the runner sent
		}
		if w.Rule == "over-cap" {
			return activity.OverCapWords(s.name, w.Job, w.Verdict, w.Count), lineOK
		}
		return activity.EgressWords(s.name, w.Job, w.Host, w.Target, w.Port, w.Verdict, w.Rule, w.Count), lineOK
	case "gate":
		if !verdicts[w.Verdict] || (w.Rule != "" && w.Rule != "timed-out") {
			return activity.Event{}, lineBad
		}
		return activity.GateWords(s.name, w.Job, w.Verdict, w.Rule), lineOK
	case "budget":
		if w.Percent != 0 && w.Percent != 80 && w.Percent != 95 {
			return activity.Event{}, lineBad
		}
		return activity.BudgetWords(s.name, w.Job, w.Percent != 0, w.Percent), lineOK
	}
	return activity.Event{}, lineBad
}

var (
	phaseRe = regexp.MustCompile(`^(kernel|image|fetching|cache)$`)
	pkgRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9+._-]{0,63}$`)
	imgRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
)

func phaseWord(p string) bool { return phaseRe.MatchString(p) }
func toolPkg(p string) bool   { return pkgRe.MatchString(p) }

// runnerImageName: an update always names the image it is about.
func runnerImageName(i string) bool { return imgRe.MatchString(i) }

// stampAndStore gives the event its number on the one line, puts it in
// the runner's ring and the runner file (poll events only in the ring),
// and returns that number.
func (re *runnerEvents) stampAndStore(name string, ev activity.Event) uint64 {
	ev.Seq = re.s.activity.NextSeq()
	re.mu.Lock()
	re.rings[name] = ringPush(re.rings[name], ev)
	re.mu.Unlock()
	re.file.AddStamp(ev)
	return ev.Seq
}

// ringPush keeps the newest runRingCap events: a full ring drops its
// oldest, so one runner's flood cannot grow memory or wash its history
// past an hour of decisions.
func ringPush(ring []activity.Event, ev activity.Event) []activity.Event {
	ring = append(ring, ev)
	if len(ring) > runRingCap {
		ring = ring[len(ring)-runRingCap:]
	}
	return ring
}

func (re *runnerEvents) count(name string) {
	re.mu.Lock()
	re.badLines[name]++
	re.mu.Unlock()
}

// dropped reports how many lines from a runner were dropped as bad.
func (re *runnerEvents) dropped(name string) uint64 {
	re.mu.Lock()
	defer re.mu.Unlock()
	return re.badLines[name]
}

func (re *runnerEvents) recentSubmit(name string) bool {
	re.mu.Lock()
	defer re.mu.Unlock()
	return time.Since(re.lastSubmit[name]) < startQuiet
}

// Snapshot returns the real (non-poll) runner events after the cursor,
// oldest first, at most limit.
func (re *runnerEvents) Snapshot(after uint64, limit int) []activity.Event {
	return re.snapshot(after, false, limit)
}

// snapshot collects runner events after the cursor from every ring.
func (re *runnerEvents) snapshot(after uint64, withPoll bool, limit int) []activity.Event {
	if re == nil {
		return nil
	}
	re.mu.Lock()
	var out []activity.Event
	for _, ring := range re.rings {
		for _, e := range ring {
			if e.Seq > after && (withPoll || !e.Poll) {
				out = append(out, e)
			}
		}
	}
	re.mu.Unlock()
	slices.SortFunc(out, func(a, b activity.Event) int {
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

// checkpointLoop writes the cursor file only after the events it
// describes are in the log file: the checkpoint lags, never leads.
func (re *runnerEvents) checkpointLoop() {
	defer close(re.ckDone)
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-re.ctx.Done():
			re.writeCheckpoint()
			return
		case <-t.C:
			re.writeCheckpoint()
		}
	}
}

type ckptEntry struct {
	Boot string `json:"boot"`
	Seq  uint64 `json:"seq"`
}

func (re *runnerEvents) writeCheckpoint() {
	re.mu.Lock()
	m := map[string]ckptEntry{}
	advanced := false
	flushed := re.file.Flushed()
	for name, c := range re.cursor {
		if c.seq > re.checkpointed[name] && c.gseq <= flushed {
			re.checkpointed[name] = c.seq // the events it describes are in the file
			advanced = true
		}
		if re.checkpointed[name] > 0 {
			m[name] = ckptEntry{Boot: c.boot, Seq: re.checkpointed[name]}
		}
	}
	re.mu.Unlock()
	if !advanced {
		return
	}
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	tmp := re.ckptPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, re.ckptPath())
}

func (re *runnerEvents) cursorSeq(name string) uint64 {
	re.mu.Lock()
	defer re.mu.Unlock()
	if c := re.cursor[name]; c != nil {
		return c.seq
	}
	return 0
}

func (re *runnerEvents) ringLen(name string) int {
	re.mu.Lock()
	defer re.mu.Unlock()
	return len(re.rings[name])
}

func (re *runnerEvents) watcherCount() int {
	re.mu.Lock()
	defer re.mu.Unlock()
	return len(re.watchers)
}

// Close ends every watcher, flushes the runner file, and lets the
// checkpoint catch up.
func (re *runnerEvents) Close() {
	if re == nil {
		return
	}
	re.closeOne.Do(func() {
		re.cancel()
		<-re.loopDone
		<-re.ckDone
		_ = re.file.Close()
	})
}
