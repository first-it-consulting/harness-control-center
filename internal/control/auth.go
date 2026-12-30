package control

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Session lifetime and limits.
const (
	SessionTTL     = 12 * time.Hour
	StaySessionTTL = 30 * 24 * time.Hour // "stay signed in", sliding
	maxSessions    = 64
	sessionHeader  = "X-HCC-Session"
	ticketTTL      = time.Minute
	maxTickets     = 256
)

// auth guards the UI. The Control Center listens on loopback only, but
// any local process and any web page the user visits can talk to
// loopback, so:
//
//   - the Host header must name this server (no DNS rebinding),
//   - every API call needs a session, created only by opening the login
//     URL with the secret token printed at startup,
//   - the session is not a cookie (browsers send cookies to every port
//     of 127.0.0.1, so another local server could collect it): the login
//     redirect hands it to the page in the URL fragment, which is never
//     sent anywhere; the page keeps it in sessionStorage (this origin,
//     this port only) and sends it in a header that other sites cannot
//     set, which also rules out CSRF; changes also need a same-origin
//     Origin header,
//   - downloads, which cannot carry a header, use single-use tickets
//     that expire within a minute.
type auth struct {
	loginToken string
	now        func() time.Time
	// save persists the session store after a change (nil: in memory
	// only, as before sessions were persisted). It runs on the
	// request's own goroutine: a save that raced a test's TempDir
	// cleanup was enough to fail an unrelated test.
	save func() error

	mu       sync.Mutex
	hosts    []string // allowed Host headers
	sessions map[string]*session
	tickets  map[string]ticket
}

// session is one signed-in browser. It is kept by the hash of its id
// (like a paired device's token), so the store leaks nothing even from
// memory. A 30-day ("stay") session slides on use; a 12-h one keeps its
// fixed end. fromLink marks the session the login link made: it may
// set a password without the old one, and only until it has.
type session struct {
	Expires  time.Time
	Long     bool
	FromLink bool
	// The signed-in list (hcc item 3) shows these: an opaque id of its
	// own (never the token, never its hash), the browser and OS the
	// sign-in announced, which listener made the session, and when it
	// was made and last seen.
	ID       string
	Browser  string
	Listener string
	Created  time.Time
	LastSeen time.Time
}

// sessionView is what the signed-in list may show: which browser, where,
// since when, seen when. Never the token, never its hash.
type sessionView struct {
	ID       string    `json:"id"`
	Browser  string    `json:"browser"`
	Listener string    `json:"listener"`
	Created  time.Time `json:"createdAt"`
	LastSeen time.Time `json:"lastSeen"`
}

// parseBrowser names the browser and the OS a User-Agent announces, in
// the words a person uses; an agent nobody recognises is "Unknown
// browser", never a guess dressed as one.
func parseBrowser(ua string) string {
	browser := ""
	switch {
	case strings.Contains(ua, "Firefox/"):
		browser = "Firefox"
	case strings.Contains(ua, "Edg/"):
		browser = "Edge"
	case strings.Contains(ua, "HeadlessChrome/"):
		// Headless Chrome is Chrome; the word "Headless" says how it
		// runs, not what it is.
		browser = "Chrome"
	case strings.Contains(ua, "Chrome/"):
		browser = "Chrome"
	case strings.Contains(ua, "Safari/"):
		browser = "Safari"
	}
	system := ""
	switch {
	case strings.Contains(ua, "Windows"):
		system = "Windows"
	case strings.Contains(ua, "Macintosh"): // "like Mac OS X" also rides in iPhone agents
		system = "macOS"
	case strings.Contains(ua, "Android"):
		system = "Android"
	case strings.Contains(ua, "iPhone"):
		system = "iPhone"
	case strings.Contains(ua, "iPad"):
		system = "iPad"
	case strings.Contains(ua, "Linux"):
		system = "Linux"
	}
	switch {
	case browser == "" && system == "":
		return "Unknown browser"
	case browser == "":
		return "Browser on " + system
	case system == "":
		return browser
	}
	return browser + " on " + system
}

// listSessions answers the signed-in list, oldest first.
func (a *auth) listSessions() []sessionView {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]sessionView, 0, len(a.sessions))
	for _, s := range a.sessions {
		out = append(out, sessionView{ID: s.ID, Browser: s.Browser, Listener: s.Listener, Created: s.Created, LastSeen: s.LastSeen})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out
}

// viewOf returns the row of the session a token holds, so the list can
// mark "this browser" with the opaque id and never with the token.
func (a *auth) viewOf(id string) (sessionView, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[hashSession(id)]
	if !ok {
		return sessionView{}, false
	}
	return sessionView{ID: s.ID, Browser: s.Browser, Listener: s.Listener, Created: s.Created, LastSeen: s.LastSeen}, true
}

// revokeByID ends the session an opaque id names; the id is not the
// token, so a leaked list cannot spend it.
func (a *auth) revokeByID(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, s := range a.sessions {
		if s.ID == id {
			delete(a.sessions, k)
			return true
		}
	}
	return false
}

func hashSession(id string) string {
	h := sha256.Sum256([]byte(id))
	return hex.EncodeToString(h[:])
}

type ticket struct {
	path    string // the API path it opens
	expires time.Time
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	return hex.EncodeToString(b)
}

func newAuth() *auth {
	return &auth{loginToken: randomToken(), now: time.Now, sessions: map[string]*session{}, tickets: map[string]ticket{}}
}

func (a *auth) setHosts(hosts []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.hosts = slices.Clone(hosts)
}

func (a *auth) hostAllowed(host string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Contains(a.hosts, host)
}

// login exchanges the login token for a new session: a short one that
// came from the link, so it may set a first (or forgotten) password.
// It adds one session and signs nothing else out - a link open is a
// navigation, it cannot carry a session header, and "sign out
// everywhere" is the explicit tool for ending the others.
func (a *auth) login(token string) (id string, ok bool) {
	if subtle.ConstantTimeCompare([]byte(token), []byte(a.loginToken)) != 1 {
		return "", false
	}
	a.mu.Lock()
	id, ok = a.newLocked(false, true, "", "local")
	a.mu.Unlock()
	if ok && a.save != nil {
		// The link session survives a restart too. (Never save under
		// a.mu: saveSessions reads through auth and would deadlock.)
		_ = a.save()
	}
	return id, ok
}

// newSession makes a signed-in browser's session: 30 days sliding with
// the box, 12 h without. It reports the id (shown once, to the page)
// and when the session ends.
func (a *auth) newSession(stay, fromLink bool, ua, listener string) (id string, expires time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	id, _ = a.newLocked(stay, fromLink, ua, listener)
	return id, a.sessions[hashSession(id)].Expires
}

// newLocked adds one session and returns its id; callers hold a.mu.
func (a *auth) newLocked(stay, fromLink bool, ua, listener string) (string, bool) {
	now := a.now()
	for k, s := range a.sessions {
		if now.After(s.Expires) {
			delete(a.sessions, k)
		}
	}
	if len(a.sessions) >= maxSessions { // drop the one that ends first
		oldest := ""
		for k, s := range a.sessions {
			if oldest == "" || s.Expires.Before(a.sessions[oldest].Expires) {
				oldest = k
			}
		}
		delete(a.sessions, oldest)
	}
	id := randomToken()
	ttl := SessionTTL
	if stay {
		ttl = StaySessionTTL
	}
	a.sessions[hashSession(id)] = &session{
		Expires: now.Add(ttl), Long: stay, FromLink: fromLink,
		ID: randomToken(), Browser: parseBrowser(ua), Listener: listener,
		Created: now, LastSeen: now,
	}
	return id, true
}

// loadSessions adopts persisted sessions at startup (the store has
// already dropped expired ones).
func (a *auth) loadSessions(byHash map[string]*session) {
	a.mu.Lock()
	// Sessions persisted before the signed-in list carried no opaque id
	// and no stamps: adopt them with a fresh id so the list can mark and
	// revoke them like any other row.
	for _, s := range byHash {
		if s.ID == "" {
			s.ID = randomToken()
		}
	}
	defer a.mu.Unlock()
	for k, s := range byHash {
		a.sessions[k] = s
	}
}

// snapshotSessions is a copy of the store for saving, oldest first
// pruned by the caller.
func (a *auth) snapshotSessions() map[string]*session {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make(map[string]*session, len(a.sessions))
	for k, s := range a.sessions {
		cp := *s
		out[k] = &cp
	}
	return out
}

// session reports whether the request carries a live session, sliding a
// 30-day one. A slide the check moved by more than a day is persisted
// then (at most one write per session per day): the point of a
// persisted slide is surviving a restart near the end, not tracing
// every page view.
func (a *auth) session(r *http.Request) bool {
	id, slid := a.lookup(r)
	if id == "" {
		return false
	}
	if slid && a.save != nil {
		_ = a.save()
	}
	return true
}

// lookup is session with the id the request carries and whether the
// check slid it; a caller that wants to end or replace that exact
// session holds the right one.
func (a *auth) lookup(r *http.Request) (string, bool) {
	id := r.Header.Get(sessionHeader)
	if id == "" {
		return "", false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[hashSession(id)]
	if !ok || a.now().After(s.Expires) {
		return "", false
	}
	s.LastSeen = a.now()
	slid := false
	if s.Long {
		if newEnd := a.now().Add(StaySessionTTL); newEnd.Sub(s.Expires) > 24*time.Hour {
			s.Expires = newEnd
			slid = true
		}
	}
	return id, slid
}

// sessionFromLink reports whether the request's session came from the
// login link (the forgot-the-password case).
func (a *auth) sessionFromLink(r *http.Request) bool {
	id := r.Header.Get(sessionHeader)
	if id == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[hashSession(id)]
	return ok && !a.now().After(s.Expires) && s.FromLink
}

// endLinkRight spends a link session's right to set a password without
// the old one: after a password was set through it, only the password
// opens the door. The session itself stays usable - its id never left
// the page that holds it.
func (a *auth) endLinkRight(r *http.Request) {
	id, slid := a.lookup(r)
	if id == "" {
		return
	}
	a.mu.Lock()
	if s, ok := a.sessions[hashSession(id)]; ok {
		s.FromLink = false
	}
	a.mu.Unlock()
	if slid && a.save != nil {
		_ = a.save()
	}
}

// logout ends the request's session, whatever id it actually carries.
func (a *auth) logout(r *http.Request) {
	id, slid := a.lookup(r)
	a.mu.Lock()
	delete(a.sessions, hashSession(id))
	a.mu.Unlock()
	if slid && a.save != nil {
		_ = a.save() // the slide leaves with the session; the file stays true
	}
}

// dropSessions signs every browser out (not the paired devices).
func (a *auth) dropSessions() {
	a.mu.Lock()
	clear(a.sessions)
	a.mu.Unlock()
}

// newTicket returns a single-use ticket for GET path.
func (a *auth) newTicket(path string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	for k, t := range a.tickets {
		if now.After(t.expires) {
			delete(a.tickets, k)
		}
	}
	if len(a.tickets) >= maxTickets {
		clear(a.tickets)
	}
	id := randomToken()
	a.tickets[id] = ticket{path: path, expires: now.Add(ticketTTL)}
	return id
}

// redeem consumes a ticket and returns the path it opens.
func (a *auth) redeem(id string) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, ok := a.tickets[id]
	delete(a.tickets, id)
	if !ok || a.now().After(t.expires) {
		return "", false
	}
	return t.path, true
}

// securityHeaders are sent with every response. The UI loads nothing
// from elsewhere and runs no inline script.
func securityHeaders(h http.Header) {
	// manifest-src: the page links its PWA manifest, and without this
	// directive default-src 'none' refuses to read it - so Add to Home
	// Screen would get no name and no icon.
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; manifest-src 'self'; "+
		"base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	h.Set("Cache-Control", "no-store")
}

// guard applies the host check and security headers to every request,
// and the session and CSRF checks to the API.
func (a *auth) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		securityHeaders(w.Header())
		if !a.hostAllowed(r.Host) {
			http.Error(w, "unexpected Host header", http.StatusMisdirectedRequest)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if !a.session(r) {
				writeError(w, http.StatusUnauthorized, errString("not signed in: open the link that \"hcc control serve\" printed"))
				return
			}
			// A live browser session exists: the loopback face is the owner's
			// own. Recorded before the CSRF check, so a signed-in request
			// refused for a wrong Origin still says who it was.
			setWho(w, "owner")
			if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("Origin") != "http://"+r.Host {
				writeError(w, http.StatusForbidden, errString("cross-origin request refused"))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// public wraps the sign-in routes, which a page without a session must
// reach: the host check and the CSRF rules apply (sign-in is a POST
// from a page on this origin), only the session rule is dropped.
func (a *auth) public(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		securityHeaders(w.Header())
		if !a.hostAllowed(r.Host) {
			http.Error(w, "unexpected Host header", http.StatusMisdirectedRequest)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("Origin") != "http://"+r.Host {
			writeError(w, http.StatusForbidden, errString("cross-origin request refused"))
			return
		}
		next(w, r)
	})
}

// route composes the guarded API with routes that bypass the session
// rule (the sign-in page's own two).
func (a *auth) route(guarded http.Handler, public map[string]http.Handler) http.Handler {
	px := http.NewServeMux()
	for pattern, h := range public {
		px.Handle(pattern, h)
	}
	g := a.guard(guarded)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := public[r.Method+" "+r.URL.Path]; ok {
			px.ServeHTTP(w, r)
			return
		}
		g.ServeHTTP(w, r)
	})
}

type errString string

func (e errString) Error() string { return string(e) }
