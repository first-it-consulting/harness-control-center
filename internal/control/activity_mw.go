package control

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/activity"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// activityMiddleware records one event per Control Center API request (ADR-0034)
// on the loopback face.
func (s *Server) activityMiddleware(next http.Handler) http.Handler {
	return emitRequests(s.activity, s.anon, next)
}

// anonLimiter caps how many "not signed in" request lines a minute may
// write, so anyone on the LAN cannot wash the log with unauthenticated
// traffic (ADR-0034). The budget belongs to the real events, not to the
// ones nobody signed in to: at most 10% of the ring's room per minute and
// per rolling 5-minute window go to anonymous lines; one address gets at
// most 100 lines a minute. As soon as an address is cut off it gets one
// line ("N requests from <ip> were not logged") and then nothing for an
// hour - a repeated flooder does not buy a new 100 lines every minute.
// The minute's roll adds at most one total line plus a line for each of the
// busiest few addresses, so at most six summary lines a minute: the
// summaries must never become the flood themselves. At most 256 addresses
// are tracked per minute (IPv6 hands one sender millions of addresses);
// beyond that everything counts into the total only. Real (signed-in)
// events never pass through it and are never pushed out by anonymous ones.
// Addresses are the peer address the connection came from, printed by
// netip - never header text.
const (
	anonIPPerMinute      = 100
	anonAddrsPerMinute   = 256
	anonSummaryAddrLines = 5  // busiest addresses with a line of their own
	anonCutCooldown      = 60 // cut-off lines: one per address per hour
	anonCutTracked       = 1024
)

// The global budget: a tenth of the ring's room per minute, and the same
// for any rolling 5-minute window - a flood cannot spend the ring.
var (
	anonGlobalPerMinute = activity.RealRingCap / 10
	anonWindowMax       = activity.RealRingCap / 10
)

type anonCount struct {
	shown   int
	pending int
}

type anonLimiter struct {
	mu           sync.Mutex
	now          func() time.Time // tests stand in for the clock
	minute       int64
	buckets      [5]int // anonymous lines per minute, rolling window
	addrs        map[string]*anonCount
	cut          map[string]int64     // minute an address was cut off; silent for an hour
	pendingTotal int                  // suppressed lines this minute, all addresses
	repeats      map[string]time.Time // when a failing read was last written down
}

// maxRepeats bounds repeats. Its keys are routes and status codes, a closed
// set; the bound is for the day that stops being true.
const maxRepeats = 1024

// first says whether something that repeats is to be written down now: once a
// minute for each key.
func (l *anonLimiter) first(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if t, ok := l.repeats[key]; ok && now.Sub(t) < time.Minute {
		return false
	}
	if l.repeats == nil || len(l.repeats) >= maxRepeats {
		l.repeats = map[string]time.Time{}
	}
	l.repeats[key] = now
	return true
}

func newAnonLimiter() *anonLimiter {
	return &anonLimiter{now: time.Now, addrs: map[string]*anonCount{}, cut: map[string]int64{}}
}

func (l *anonLimiter) windowSum() int {
	n := 0
	for _, b := range l.buckets {
		n += b
	}
	return n
}

// rollLocked starts a new minute and returns its summary lines: one for the
// total, plus one for each of the busiest few addresses that did not
// already get a cut-off line.
func (l *anonLimiter) rollLocked(m int64) []activity.Event {
	if gap := m - l.minute; gap >= 5 {
		l.buckets = [5]int{}
	} else {
		for i := int64(1); i <= gap; i++ { // every minute that passed leaves the window
			l.buckets[(l.minute+i)%5] = 0
		}
	}
	l.minute = m
	var sums []activity.Event
	if l.pendingTotal > 0 {
		sums = append(sums, activity.AnonSummary(l.pendingTotal, ""))
	}
	type pc struct {
		ip string
		n  int
	}
	var top []pc
	for ip, c := range l.addrs {
		if c.pending > 0 && !l.recentlyCut(ip, m) {
			top = append(top, pc{ip, c.pending})
		}
	}
	sort.Slice(top, func(i, j int) bool {
		if top[i].n != top[j].n {
			return top[i].n > top[j].n
		}
		return top[i].ip < top[j].ip // deterministic for tests
	})
	for i, t := range top {
		if i >= anonSummaryAddrLines {
			break
		}
		sums = append(sums, activity.AnonSummary(t.n, t.ip))
	}
	l.addrs = map[string]*anonCount{}
	l.pendingTotal = 0
	for ip, when := range l.cut {
		if m-when > anonCutCooldown {
			delete(l.cut, ip)
		}
	}
	return sums
}

func (l *anonLimiter) recentlyCut(ip string, m int64) bool {
	when, ok := l.cut[ip]
	return ok && m-when <= anonCutCooldown
}

// allow reports whether this anonymous request from ip gets its own line,
// and returns any summary or cut-off lines it produced.
func (l *anonLimiter) allow(ip string) (line bool, sums []activity.Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := l.now().Unix() / 60
	if m != l.minute {
		sums = l.rollLocked(m)
	}
	if l.recentlyCut(ip, m) {
		l.pendingTotal++ // silent for an hour, counted into the total
		return false, sums
	}
	c := l.addrs[ip]
	if c == nil && len(l.addrs) >= anonAddrsPerMinute {
		l.pendingTotal++ // beyond the bound: counted, never named
		return false, sums
	}
	if c == nil {
		c = &anonCount{}
		l.addrs[ip] = c
	}
	if l.buckets[m%5] >= anonGlobalPerMinute || l.windowSum() >= anonWindowMax ||
		c.shown >= anonIPPerMinute {
		c.pending++
		l.pendingTotal++
		// The address is cut off: one line, now, and then an hour of quiet.
		if c.shown >= anonIPPerMinute && len(l.cut) < anonCutTracked {
			l.cut[ip] = m
			sums = append(sums, activity.AnonCut(anonIPPerMinute, ip))
		}
		return false, sums
	}
	c.shown++
	l.buckets[m%5]++
	return true, sums
}

// tick rolls the minute even when no request arrives (rollAnon), so a summary
// owed after a flood does not wait for the next one.
func (l *anonLimiter) tick() []activity.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := l.now().Unix() / 60
	if m == l.minute {
		return nil
	}
	return l.rollLocked(m)
}

// rollAnon writes the summaries a flood still owes once a minute, for both
// listeners, until ctx ends.
func (s *Server) rollAnon(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.rollAnonOnce()
		}
	}
}

func (s *Server) rollAnonOnce() {
	s.remoteMu.Lock()
	remote := s.remoteAnon
	s.remoteMu.Unlock()
	for _, l := range []*anonLimiter{s.anon, remote} {
		if l == nil {
			continue
		}
		for _, sum := range l.tick() {
			s.record(sum)
		}
	}
}

// peerAddr is the address the connection came from, printed by netip.
func peerAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if addr, perr := netip.ParseAddr(host); perr == nil {
		return addr.String()
	}
	return host
}

// emitRequests wraps a handler chain and records one event per API request. It
// reads r.Pattern only after the mux has dispatched and filled it, and logs only
// the method, the route PATTERN, the status, the duration and who - never the
// body, header, query or cookie. who starts at "not signed in"; the handler that
// authenticates (auth.guard for a browser session, the remote listener for a
// device) overwrites it on the statusWriter, so the log never claims "owner" for
// a request nobody signed in to. Anonymous lines go through lim.
func emitRequests(act *activity.Stream, lim *anonLimiter, next http.Handler) http.Handler {
	if act == nil {
		return next
	}
	if lim == nil {
		lim = newAnonLimiter() // a bare handler chain (tests) still gets its cap
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r) // static assets would be pure noise
			return
		}
		start := time.Now()
		ww := &statusWriter{ResponseWriter: w, status: http.StatusOK, who: "not signed in"}
		next.ServeHTTP(ww, r)
		if ww.told {
			return // its handler wrote the line: one act, one line
		}

		// r.Pattern is filled by the mux that dispatched. The remote listener
		// hands the request to its inner mux through a context copy, so that
		// mux fills Pattern on the copy, not here; it records the real pattern
		// on the statusWriter instead.
		pattern := ww.pattern
		if pattern == "" {
			pattern = r.Pattern
		}
		if pattern == "" {
			pattern = activity.UnknownRoute // a refused or unmatched path, never raw
		}
		method := activity.Method(r.Method)
		route := activity.Route(pattern)
		// What only reads and went well is routine; the same read failing again
		// and again (a page asks every two seconds) is one line a minute. Who
		// is not signed in has a limit of their own below, which counts them.
		routine := activity.Routine(method, route) && ww.status < 400
		// A refusal is never folded: somebody signed in who asks for what is not
		// theirs is what this log is read for.
		refused := ww.status == http.StatusUnauthorized || ww.status == http.StatusForbidden
		if ww.status >= 400 && !refused && ww.who != "not signed in" && activity.Routine(method, route) &&
			!lim.first(ww.who+" "+method+" "+string(route)+" "+strconv.Itoa(ww.status)) {
			return
		}
		if ww.req == nil {
			ww.req = r
		}
		ev := activity.RequestEvent(method, route, ww.status, time.Since(start), ww.who, aboutRequest(ww), routine)
		if ww.kind != "" && ww.status < 400 {
			ev.Kind = ww.kind
		}
		if ww.who != "not signed in" {
			for _, sum := range lim.tick() {
				act.Add(sum)
			}
			act.Add(ev)
			return
		}
		line, sums := lim.allow(peerAddr(r))
		for _, sum := range sums {
			act.Add(sum)
		}
		if line {
			act.Add(ev)
		}
	})
}

// statusWriter captures the response status and the actor the authenticating
// handler decided on, and keeps the response writer's streaming ability: it
// forwards Flush and exposes Unwrap, so http.Flusher and http.NewResponseController
// keep working through it (a live stream must not break just because we watch).
type statusWriter struct {
	http.ResponseWriter
	status  int
	who     string
	pattern string         // route pattern set by an inner mux (see emitRequests)
	req     *http.Request  // the request that mux dispatched: it holds the path's values
	about   activity.About // what a handler knows of its request (setAbout)
	kind    string         // what sort of act this was, "" for a plain request (setKind)
	told    bool           // the handler recorded the act itself (setTold)
	wrote   bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status = code
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.status = http.StatusOK
		w.wrote = true
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Flush() { _ = http.NewResponseController(w.ResponseWriter).Flush() }

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// setAbout says what a request was about where its address does not: the agent
// a run was started for stands in the body, which nothing here reads.
func setAbout(w http.ResponseWriter, a activity.About) {
	if sw, ok := w.(*statusWriter); ok {
		sw.about = a
	}
}

// setKind files a request that went well under a kind of its own ("settings",
// "pairing"), so the page can be narrowed to those.
func setKind(w http.ResponseWriter, kind string) {
	if sw, ok := w.(*statusWriter); ok {
		sw.kind = kind
	}
}

// setTold says that the handler recorded this act itself, so the request does
// not become a second line beside it.
func setTold(w http.ResponseWriter) {
	if sw, ok := w.(*statusWriter); ok {
		sw.told = true
	}
}

// aboutRequest names what a request was about: what its handler said, or the
// names in its address. An address is what the client typed, so a name counts
// only when the request went well - it is then one the Control Center or a
// runner knows - and only in the form such names have.
func aboutRequest(w *statusWriter) activity.About {
	if w.about != (activity.About{}) || w.status >= 400 || w.req == nil {
		return w.about
	}
	name := func(key string) string {
		if v := w.req.PathValue(key); spec.ValidName(v) {
			return v
		}
		return ""
	}
	a := activity.About{Runner: name("runner"), Thing: name("name")}
	if strings.Contains(w.req.Pattern, "/api/harnesses/{name}") {
		a.Agent, a.Thing = a.Thing, ""
	}
	if id := w.req.PathValue("id"); jobIDRe.MatchString(id) && strings.Contains(w.req.Pattern, "/jobs/{id}") {
		a.Job = id
	}
	return a
}

// jobIDRe is a job's id as runners make them.
var jobIDRe = regexp.MustCompile(`^job-[0-9a-f]{16}$`)

// setWho records the actor on the statusWriter the request middleware created, so
// the activity line says who acted. It is a no-op when the request is not being
// logged (no statusWriter), so callers never guard.
func setWho(w http.ResponseWriter, who string) {
	if sw, ok := w.(*statusWriter); ok {
		sw.who = who
	}
}

// activityFeed answers GET /api/activity: the events after ?after=<seq>, plus the
// writer's health so the page can say when the log is not being written. Owner
// only - it is registered on the loopback mux and never on the remote one, so a
// paired device gets 403.
func (s *Server) activityFeed(w http.ResponseWriter, r *http.Request) {
	if s.activity == nil {
		writeError(w, http.StatusServiceUnavailable, errString("activity stream unavailable"))
		return
	}
	q := r.URL.Query()
	after, _ := strconv.ParseUint(q.Get("after"), 10, 64)
	withPoll := q.Get("poll") == "1"
	limit := 500
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 && n <= 10000 {
		limit = n
	}
	job, runner := q.Get("job"), q.Get("runner")
	runFilter := job != "" || runner != ""
	if runFilter && (!jobIDRe.MatchString(job) || !spec.ValidName(runner)) {
		writeError(w, http.StatusBadRequest, errString("invalid activity run filter"))
		return
	}
	var runStart time.Time
	if raw := q.Get("start"); raw != "" && runFilter {
		var err error
		runStart, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, errString("invalid activity run start"))
			return
		}
	}
	// The runners' events carry the same one number line, so one cursor
	// pages over both merged. The cut is taken first: stamping and
	// storing are one step (see activity.StampOnly), so every event at
	// or below the cut already stands in both rings, and nothing above
	// it can raise the cursor the page gets back.
	cut := s.activity.NewestSeq()
	// A run filter is applied before the limit. Otherwise a busy stream of
	// other runs could fill the limit and hide every retained event of the
	// run the person asked to see. The unfiltered page keeps the cheaper
	// bounded snapshots.
	snapshotLimit := limit
	if runFilter {
		snapshotLimit = 0
	}
	evs := s.activity.Snapshot(after, withPoll, snapshotLimit)
	kept := evs[:0]
	for _, e := range evs {
		if e.Seq <= cut {
			kept = append(kept, e)
		}
	}
	evs = kept
	if s.activityRunners != nil {
		evs = append(evs, s.activityRunners.snapshot(after, withPoll, cut, snapshotLimit)...)
	}
	if runFilter {
		kept = evs[:0]
		for _, e := range evs {
			// Both fields matter: the Control Center's own request events
			// and the runner's events use the same run identity.
			if e.Job == job && e.Runner == runner {
				kept = append(kept, e)
			}
		}
		evs = kept
	}
	slices.SortFunc(evs, func(a, b activity.Event) int {
		switch {
		case a.Seq < b.Seq:
			return -1
		case a.Seq > b.Seq:
			return 1
		default:
			return 0
		}
	})
	if len(evs) > limit {
		evs = evs[len(evs)-limit:]
	}
	if evs == nil {
		evs = []activity.Event{}
	}
	var last uint64
	if n := len(evs); n > 0 {
		last = evs[n-1].Seq
	}
	// An empty initial answer can mean either no reported activity or an
	// older run whose earlier events have left a ring. A non-empty answer can
	// also be incomplete: the page must say that earlier activity is gone,
	// not just when the whole list is empty. Only a ring that actually has an
	// oldest event newer than the run start is evidence. The boolean describes
	// that boundary even on an incremental empty answer; the page combines it
	// with the events it already holds rather than erasing those rows.
	missing := false
	if runFilter && !runStart.IsZero() {
		// A ring that begins after the run did has lost some of it when older
		// events left the ring, or when the run's own start is not in it. The
		// first run on a new runner has neither. The Control Center's own log
		// need not hold a start: a schedule starts a run without it.
		if oldest, full, ok := s.activity.OldestReal(); ok && full {
			missing = oldest.Time.After(runStart)
		}
		if oldest, lost, started, ok := s.activityRunners.oldest(runner, job, runStart); ok && oldest.Time.After(runStart) {
			missing = missing || lost || !started
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"events":  evs,
		"status":  s.activity.Status(),
		"lastSeq": last,
		"missing": missing,
	})
}

// record adds an event when a stream exists. It is a no-op for a bare test
// server, so callers never guard for nil.
func (s *Server) record(ev activity.Event) {
	if s.activity != nil {
		s.activity.Add(ev)
	}
}

// recordSignIn logs a sign-in by outcome only.
func (s *Server) recordSignIn(ok bool) { s.record(activity.SignInEvent(ok)) }
