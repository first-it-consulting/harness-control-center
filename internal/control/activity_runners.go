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
// The wire is decoded into the runner's own struct: what the runner
// sends and what the watcher reads cannot drift apart, because they are
// the same type.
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

	mu    sync.Mutex
	rings map[string][]activity.Event
	// cut says that the reload at the start did not reach the log's start.
	cut      bool
	cursor   map[string]*runCursor
	badLines map[string]uint64
	wire     map[string]*wireMinute
	wakes    map[string]chan struct{}
	watchers map[string]*runWatcher
	// submitted remembers, per job id, when this Control Center started
	// a run: the runner's own start line stays quiet for that run, which
	// the Control Center already announced - and only for that run, not
	// for every job of that runner.
	submitted map[string]time.Time
	// ckpt is the highest cursor state the seq file may claim.
	checkpointed map[string]uint64

	started  bool
	ctx      context.Context
	cancel   context.CancelFunc
	loopDone chan struct{}
	ckDone   chan struct{}
	wg       sync.WaitGroup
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

// wireMinute is one runner's share of one minute of the wire: how many
// lines could not be read, how many events were stored, and how many
// were left out because the runner wrote more than its share. Each
// count becomes at most one sentence per minute, so neither a hostile
// runner nor a format drift can wash the shared file or stay silent.
type wireMinute struct {
	minute  int64
	bad     int
	stored  int
	skipped int
	// pendBad and pendSkipped accumulate finished minutes until
	// flushMinutes has written their summaries: a steady flood rolls
	// the minute on its own events, before the ticker ever runs, and
	// the runner that floods must still be heard of.
	pendBad     int
	pendSkipped int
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
	// after this Control Center submitted that exact run: it already
	// wrote "Started a run:" for it.
	startQuiet = 10 * time.Second
	// eventsPerMinute is one runner's share of the shared file.
	eventsPerMinute = 120
)

var runnerBootRe = regexp.MustCompile(`^[0-9a-f]{16}$`)

func newRunnerEvents(s *Server) *runnerEvents {
	re := &runnerEvents{
		s: s, dir: s.dir,
		rings: map[string][]activity.Event{}, cursor: map[string]*runCursor{},
		badLines: map[string]uint64{}, wire: map[string]*wireMinute{},
		wakes: map[string]chan struct{}{}, watchers: map[string]*runWatcher{},
		submitted: map[string]time.Time{}, checkpointed: map[string]uint64{},
	}
	f, err := activity.New(activity.Config{Dir: s.dir, File: "activity-runners.jsonl", RealCap: 64})
	if err != nil {
		s.log.Warn("activity: runner log unavailable", "err", err)
		return nil
	}
	re.file = f
	re.loadTail()
	re.loadCheckpoint()
	return re
}

// start opens the watcher loops; Serve calls it, so a Server that is
// only built (a flag check, a test) opens no connections.
func (re *runnerEvents) start() {
	if re == nil {
		return
	}
	re.mu.Lock()
	defer re.mu.Unlock()
	if re.started {
		return
	}
	re.started = true
	re.ctx, re.cancel = context.WithCancel(context.Background())
	re.loopDone = make(chan struct{})
	re.ckDone = make(chan struct{})
	go re.loop()
	go re.checkpointLoop()
}

// loadTail refills the per-runner rings from the file tail and keeps the
// one number line ahead of every sequence it sees.
func (re *runnerEvents) loadTail() {
	path := filepath.Join(re.dir, "activity-runners.jsonl")
	var maxSeq uint64
	tail := activity.ReadTailRotated(path, runRingCap*4)
	re.cut = len(tail) >= runRingCap*4
	for _, ev := range tail {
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
	var m map[string]ckptEntry
	if json.Unmarshal(b, &m) != nil {
		return
	}
	for name, c := range m {
		if !runnerBootRe.MatchString(c.Boot) {
			continue
		}
		// gseq starts quiet: the file's number belongs to the runner's
		// line, not ours; the checkpoint may only advance once an event
		// with OUR number is in the log.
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
		re.wg.Add(1)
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
// timer.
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

// noteSubmitJob remembers that this Control Center started one run, so
// that run's start line does not say it twice - and no other run's.
func (re *runnerEvents) noteSubmitJob(jobID string) {
	if re == nil || jobID == "" {
		return
	}
	re.mu.Lock()
	re.submitted[jobID] = time.Now()
	for id, when := range re.submitted {
		if time.Since(when) > 2*startQuiet {
			delete(re.submitted, id)
		}
	}
	re.mu.Unlock()
}

// watch is one runner's stream loop: connect, read, and on any error
// wait and try again, backing off to five minutes. A runner that does
// not know the route (404) tries again every five minutes as well: an
// update restarts a runner, and between two heartbeats nobody may
// notice - one request every five minutes is cheap.
func (re *runnerEvents) watch(ctx context.Context, name string) {
	defer re.wg.Done()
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
			// An older runner: no news, and no hammering.
			if !re.waitOrWake(ctx, name, 5*time.Minute) {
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

// waitOrWake waits for the wake channel or the timer; false means the
// watcher must end.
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
	re   *runnerEvents
	name string
	cur  *runCursor
	// headNewest is what the runner promised; arrived counts every line
	// that came since - good and bad alike - because a runner may
	// honestly write new events past its own head number at any moment.
	headNewest uint64
	arrived    uint64
	missedSent bool
	// restarted says that this lifetime of a known runner is new to us.
	restarted bool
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
		// A different lifetime: the numbers start over, and so does the
		// checkpoint - pairing the new boot with the old claimed seq
		// would make the next Control Center ask after=old and lose the
		// new runner's first events.
		// Its first event has the number 1. A known runner whose first line
		// is a later one has dropped what came before.
		s.restarted = s.cur.boot != ""
		s.cur.boot, s.cur.seq, s.cur.gseq = boot, 0, 0
		s.re.checkpointed[s.name] = 0
	}
	s.re.mu.Unlock()
	s.gotSomething = true
	return true
}

// line judges one raw line. Bad lines are dropped and counted; a line
// whose seq is readable and in bounds moves the cursor even when the
// rest is bad, so the next good line does not look like a gap.
func (s *runSession) line(raw []byte) bool {
	var w runner.ActivityEvent
	if json.Unmarshal(raw, &w) != nil {
		s.re.count(s.name)
		return true
	}
	s.arrived++
	s.re.mu.Lock()
	cur := *s.cur
	s.re.mu.Unlock()
	if w.Seq <= cur.seq {
		// A replay after a reconnect: seen, dropped quietly - a runner
		// that replays its ring is honest, not hostile.
		return true
	}
	// Bounded sequence: it must lie between the cursor and what the
	// head promised plus what has arrived since. Anything else is a bad
	// line, counted, and the cursor stays.
	if w.Seq > s.headNewest+s.arrived {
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
	}
	// A gap: the runner's ring dropped what we missed. One calm line
	// per reconnect, not one per event. It is judged on every line with a
	// number: a machine step after the gap would close it unseen.
	if !s.missedSent && (cur.seq > 0 || s.restarted) && w.Seq > cur.seq+1 {
		s.missedSent = true
		s.re.stampAndStore(s.name, activity.MissedWords(s.name, w.Seq-cur.seq-1))
	}
	ev, kind := s.validate(w)
	if kind == lineBad {
		advance(0) // the number is readable and in bounds: spend it
		s.re.count(s.name)
		return true
	}
	if kind == lineMachine {
		// queued, provisioning, over_budget, a resumed "running": the
		// machine's steps. They move the cursor but never make a line.
		advance(0)
		return true
	}
	if w.Kind == "job-state" && w.To == "running" && s.re.recentSubmit(w.Job) {
		// The Control Center started this run and said so already.
		advance(0)
		return true
	}
	if !s.re.allowEvent(s.name) {
		// Over the runner's minute budget: counted, and one summary
		// line per minute says so; the cursor still spends the number.
		advance(0)
		return true
	}
	g := s.re.stampAndStore(s.name, ev)
	if ev.Poll {
		// A poll event never reaches the file, so it must not gate the
		// checkpoint either.
		g = 0
	}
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
func (s *runSession) validate(w runner.ActivityEvent) (activity.Event, lineResult) {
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
	if w.Job != "" && !spec.ValidName(w.Agent) {
		// Every event that bears a job names the agent it belongs to;
		// without a grammar-checked name the line would speak in ids.
		return activity.Event{}, lineBad
	}
	now := time.Now()
	if w.Time.IsZero() || w.Time.After(now) {
		w.Time = now // the runner's own clock may be wrong; the event is ours from now on
	}
	var ev activity.Event
	switch w.Kind {
	case "job-state":
		if !wireStates[w.From] || !wireStates[w.To] {
			return activity.Event{}, lineBad
		}
		e, ok := activity.JobStateWords(s.name, w.Agent, w.From, w.To)
		if !ok {
			return activity.Event{}, lineMachine
		}
		ev = e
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
			ev = activity.PhaseWords(s.name, w.Image, w.Phase)
			break
		}
		if !updateStats[w.State] {
			return activity.Event{}, lineBad
		}
		e, ok := activity.UpdateWords(s.name, w.Image, w.Version, w.State)
		if !ok {
			return activity.Event{}, lineMachine
		}
		ev = e
	case "tool":
		if !toolPkg(w.Pkg) {
			return activity.Event{}, lineBad
		}
		ev = activity.ToolWords(s.name, w.Pkg)
	case "egress":
		if !verdicts[w.Verdict] || !ruleWordsOK[w.Rule] {
			return activity.Event{}, lineBad
		}
		// An over-cap roll-up names no target: it speaks for many.
		if !targets[w.Target] && w.Rule != "over-cap" {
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
			ev = activity.OverCapWords(s.name, w.Agent, w.Verdict, w.Count)
			break
		}
		ev = activity.EgressWords(s.name, w.Agent, w.Host, w.Target, w.Port, w.Verdict, w.Rule, w.Count)
		if w.Verdict == "allowed" && w.Count > 0 {
			// The job's end total is routine: it counts what a person
			// already saw open, and stays out of the default view.
			ev.Poll = true
		}
	case "gate":
		if !verdicts[w.Verdict] || (w.Rule != "" && w.Rule != "timed-out") {
			return activity.Event{}, lineBad
		}
		ev = activity.GateWords(s.name, w.Agent, w.Verdict, w.Rule)
	case "budget":
		if w.Percent != 0 && w.Percent != 80 && w.Percent != 95 {
			return activity.Event{}, lineBad
		}
		ev = activity.BudgetWords(s.name, w.Agent, w.Percent != 0, w.Percent)
	}
	ev.Job = w.Job
	ev.Time = w.Time
	return ev, lineOK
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

// stampAndStore gives the event its number on the one line and puts it
// in the runner's ring and the runner file - atomically: a reader that
// sees the number must see the event. Poll events skip the file.
func (re *runnerEvents) stampAndStore(name string, ev activity.Event) uint64 {
	return re.s.activity.StampOnly(func(seq uint64) {
		ev.Seq = seq
		re.mu.Lock()
		re.rings[name] = ringPush(re.rings[name], ev)
		re.mu.Unlock()
		re.file.AddStamped(ev)
	})
}

// allowEvent spends one unit of the runner's minute budget; false means
// the event is left out and counted (the summary line tells about it).
func (re *runnerEvents) allowEvent(name string) bool {
	re.mu.Lock()
	defer re.mu.Unlock()
	re.rollMinuteLocked(name, time.Now())
	b := re.wire[name]
	if b.stored >= eventsPerMinute {
		b.skipped++
		return false
	}
	b.stored++
	return true
}

func (re *runnerEvents) count(name string) {
	re.mu.Lock()
	defer re.mu.Unlock()
	re.rollMinuteLocked(name, time.Now())
	re.wire[name].bad++
	re.badLines[name]++
}

// rollMinuteLocked closes a finished minute's bucket, carrying its
// counts into the pending sums until flushMinutes writes the summaries.
func (re *runnerEvents) rollMinuteLocked(name string, now time.Time) {
	minute := now.Unix() / 60
	b := re.wire[name]
	if b == nil {
		b = &wireMinute{minute: minute}
		re.wire[name] = b
	}
	if b.minute == minute {
		return
	}
	b.pendBad += b.bad
	b.pendSkipped += b.skipped
	b.minute, b.bad, b.stored, b.skipped = minute, 0, 0, 0
}

// flushMinutes emits the summaries of minutes that ended; the
// checkpoint ticker calls it so a quiet runner's last minute still
// speaks.
func (re *runnerEvents) flushMinutes() {
	type out struct {
		name      string
		bad, skip int
	}
	var due []out
	re.mu.Lock()
	for name := range re.wire {
		re.rollMinuteLocked(name, time.Now())
		b := re.wire[name]
		if b.pendBad > 0 || b.pendSkipped > 0 {
			due = append(due, out{name, b.pendBad, b.pendSkipped})
			b.pendBad, b.pendSkipped = 0, 0
		}
	}
	re.mu.Unlock()
	for _, o := range due {
		if o.bad > 0 {
			re.stampAndStore(o.name, activity.BadLinesWords(o.name, o.bad))
		}
		if o.skip > 0 {
			re.stampAndStore(o.name, activity.EventBudgetWords(o.name, o.skip))
		}
	}
}

func (re *runnerEvents) recentSubmit(jobID string) bool {
	re.mu.Lock()
	defer re.mu.Unlock()
	return time.Since(re.submitted[jobID]) < startQuiet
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

// Snapshot returns the real (non-poll) runner events after the cursor,
// oldest first, at most limit.
func (re *runnerEvents) Snapshot(after uint64, limit int) []activity.Event {
	return re.snapshot(after, false, re.s.activity.NewestSeq(), limit)
}

// snapshot collects runner events after the cursor and at or below cut
// from every ring.
func (re *runnerEvents) snapshot(after uint64, withPoll bool, cut uint64, limit int) []activity.Event {
	if re == nil {
		return nil
	}
	re.mu.Lock()
	var out []activity.Event
	for _, ring := range re.rings {
		for _, e := range ring {
			if e.Seq > after && e.Seq <= cut && (withPoll || !e.Poll) {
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
// describes are in the log file: the checkpoint lags, never leads. The
// same tick flushes finished wire minutes.
func (re *runnerEvents) checkpointLoop() {
	defer close(re.ckDone)
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-re.ctx.Done():
			return
		case <-t.C:
			re.flushMinutes()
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

// dropped reports, per runner, how many lines were dropped as bad.
func (re *runnerEvents) dropped() map[string]uint64 {
	re.mu.Lock()
	defer re.mu.Unlock()
	m := make(map[string]uint64, len(re.badLines))
	for k, v := range re.badLines {
		m[k] = v
	}
	return m
}

func (re *runnerEvents) cursorSeq(name string) uint64 {
	re.mu.Lock()
	defer re.mu.Unlock()
	if c := re.cursor[name]; c != nil {
		return c.seq
	}
	return 0
}

func (re *runnerEvents) skipped(name string) int {
	re.mu.Lock()
	defer re.mu.Unlock()
	if b := re.wire[name]; b != nil {
		return b.skipped
	}
	return 0
}

func (re *runnerEvents) ringLen(name string) int {
	re.mu.Lock()
	defer re.mu.Unlock()
	return len(re.rings[name])
}

// oldest reports the first event still kept for one runner. A missing ring
// says nothing about retention; the caller must not turn that into a claim
// that earlier activity was lost. lost says that older events may have left:
// the ring is at its size, or the reload stopped before the log's start.
// started says that the ring holds job's own first minute after start.
func (re *runnerEvents) oldest(name, job string, start time.Time) (first activity.Event, lost, started, ok bool) {
	if re == nil {
		return first, false, false, false
	}
	re.mu.Lock()
	defer re.mu.Unlock()
	ring := re.rings[name]
	if len(ring) == 0 {
		return first, false, false, false
	}
	started = slices.ContainsFunc(ring, func(e activity.Event) bool {
		return e.Job == job && e.Time.Before(start.Add(time.Minute))
	})
	return ring[0], re.cut || len(ring) >= runRingCap, started, true
}

func (re *runnerEvents) watcherCount() int {
	re.mu.Lock()
	defer re.mu.Unlock()
	return len(re.watchers)
}

// Close ends every watcher and waits for them, flushes the runner file,
// and only then lets the checkpoint catch up: the checkpoint may only
// claim what is really in the file.
func (re *runnerEvents) Close() {
	if re == nil {
		return
	}
	re.closeOne.Do(func() {
		re.mu.Lock()
		started := re.started
		re.mu.Unlock()
		if !started {
			_ = re.file.Close()
			return
		}
		re.cancel()
		<-re.loopDone
		re.wg.Wait()
		re.flushMinutes() // the last minute's summaries go into the file too
		_ = re.file.Close()
		re.writeCheckpoint() // now everything claimed is really in the file
	})
}
