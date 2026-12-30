package control

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Tests run PBKDF2 at a few thousand iterations (the file pins the
// figure it used, and load refuses anything weaker).
func init() { pbkdf2TestIters = 1000 }

const testPassword = "correct horse battery"

// signIn signs in through the API with the test password and returns
// the fresh session id.
func (ts *testServer) signIn(t *testing.T, stay bool) (string, time.Time) {
	t.Helper()
	var out sessionOut
	code := ts.do(http.MethodPost, "/api/signin", map[string]any{"password": testPassword, "stay": stay}, &out)
	if code != http.StatusOK {
		t.Fatalf("signin: %d", code)
	}
	return out.Session, out.ExpiresAt
}

func TestPasswordStore(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	p := newPasswordStore(dir, slog.New(slog.DiscardHandler))
	p.now = func() time.Time { return now }
	if p.isSet() || p.check(testPassword) {
		t.Fatal("a fresh store has a password")
	}
	if err := p.setPassword("short"); err == nil {
		t.Error("a 5-character password was accepted")
	}
	if err := p.setPassword(testPassword); err != nil {
		t.Fatal(err)
	}
	if !p.isSet() || !p.check(testPassword) {
		t.Error("the password does not verify")
	}
	if p.check(testPassword + "x") {
		t.Error("a wrong password verified")
	}
	// The file holds neither password, and it is owner-only.
	data, err := os.ReadFile(p.path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), testPassword) {
		t.Error("the store holds the password")
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(p.path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("store mode = %v, %v; want 0600", fi.Mode(), err)
		}
	}
	// A restart reads it back.
	p2 := newPasswordStore(dir, slog.New(slog.DiscardHandler))
	p2.now = func() time.Time { return now }
	if err := p2.load(); err != nil {
		t.Fatal(err)
	}
	if !p2.check(testPassword) {
		t.Error("the password did not survive a restart")
	}
	// A store another program made readable is refused, not adopted.
	if runtime.GOOS != "windows" {
		if err := os.Chmod(p.path, 0o644); err != nil { //nolint:gosec // G302: the point IS a loose mode
			t.Fatal(err)
		}
		p3 := newPasswordStore(dir, slog.New(slog.DiscardHandler))
		p3.now = func() time.Time { return now }
		if err := p3.load(); err == nil {
			t.Error("a world-readable store loaded")
		}
	}
}

func TestSigninNoPasswordSet(t *testing.T) {
	ts := newTestServer(t)
	var st map[string]bool
	if code := ts.do(http.MethodGet, "/api/signin/state", nil, &st); code != http.StatusOK {
		t.Fatalf("state: %d", code)
	}
	if st["passwordSet"] {
		t.Error("a fresh server claims a password")
	}
	// Review focus 1: without a link session, neither route answers.
	anon := func(method, path, body string) int {
		req := httptest.NewRequest(method, "http://"+host+path, strings.NewReader(body))
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		ts.s.handler.ServeHTTP(rec, req)
		return rec.Code
	}
	if c := anon(http.MethodPost, "/api/signin", `{"password":"whatever","stay":false}`); c != http.StatusUnauthorized {
		t.Errorf("anonymous signin: %d, want 401", c)
	}
	if c := anon(http.MethodPost, "/api/password", `{"current":"","new":"another good one"}`); c != http.StatusUnauthorized {
		t.Errorf("anonymous setPassword: %d, want 401", c)
	}
	// Even with a link session the first password is refused until it
	// is long enough - and a local program without the link never gets
	// that far.
	var out map[string]string
	if c := ts.do(http.MethodPost, "/api/password", map[string]string{"current": "", "new": "short"}, &out); c != http.StatusBadRequest {
		t.Errorf("short first password: %d, want 400", c)
	}
}

func TestSigninAndRateLimit(t *testing.T) {
	ts := newTestServer(t)
	if c := ts.do(http.MethodPost, "/api/password", map[string]string{"current": "", "new": testPassword}, nil); c != http.StatusOK {
		t.Fatalf("first password through the link: %d", c)
	}
	// Sign-in works. Sign-in is a page without a session.
	id, exp := ts.signIn(t, false)
	if len(id) != 64 || !exp.After(time.Now().Add(11*time.Hour)) {
		t.Errorf("short session: %d chars, ends %v", len(id), exp)
	}
	ts.session = id
	// Review focus 5 and the fresh session: it is no longer a link
	// one, so changing needs the current password - and guessing it
	// feeds the same counter as sign-in (focus 2).
	if c := ts.do(http.MethodPost, "/api/password", map[string]string{"current": "wrong wrong wrong", "new": "a different good one"}, nil); c != http.StatusUnauthorized {
		t.Errorf("change without the current password: %d, want 401", c)
	}
	for i := 0; i < signinMaxFail-2; i++ { // 1 + these = 5: the fifth blocks
		if c := ts.do(http.MethodPost, "/api/password", map[string]string{"current": "wrong wrong wrong", "new": "a different good one"}, nil); c != http.StatusUnauthorized {
			t.Fatalf("wrong current %d: %d", i, c)
		}
	}
	if c := ts.do(http.MethodPost, "/api/password", map[string]string{"current": "wrong wrong wrong", "new": "a different good one"}, nil); c != http.StatusTooManyRequests {
		t.Fatalf("the fifth wrong current: %d, want 429", c)
	}
	// Even the right one stays refused until the block ends.
	if c := ts.do(http.MethodPost, "/api/password", map[string]string{"current": testPassword, "new": "a different good one"}, nil); c != http.StatusTooManyRequests {
		t.Errorf("the right current during the block: %d, want 429", c)
	}
	// And sign-in on the same machine is blocked too: one counter.
	if c := ts.do(http.MethodPost, "/api/signin", map[string]any{"password": testPassword, "stay": false}, nil); c != http.StatusTooManyRequests {
		t.Errorf("sign-in during the block: %d, want 429", c)
	}
	// The clock moves - for the store that owns the block window.
	base := time.Now()
	ts.s.pwds.now = func() time.Time { return base.Add(signinBlock + time.Minute) }
	var so sessionOut
	if c := ts.do(http.MethodPost, "/api/signin", map[string]any{"password": testPassword, "stay": true}, &so); c != http.StatusOK {
		t.Fatalf("after the block ends: %d", c)
	}
	if !so.ExpiresAt.After(time.Now().Add(29 * 24 * time.Hour)) {
		t.Errorf("a stay session ends %v, want ~30 days out", so.ExpiresAt)
	}
	// Review focus 5, again in the clear: with the current password
	// the change works.
	ts.session = so.Session
	if c := ts.do(http.MethodPost, "/api/password", map[string]string{"current": testPassword, "new": "a different good one"}, nil); c != http.StatusOK {
		t.Errorf("change with the current password: %d, want 200", c)
	}
	// The block is gone for good: a wrong try counts again, it does
	// not answer 429.
	if c := ts.do(http.MethodPost, "/api/password", map[string]string{"current": "wrong wrong wrong", "new": "a third good one"}, nil); c != http.StatusUnauthorized {
		t.Errorf("a try after the block: %d, want 401", c)
	}
}

func TestSessionsSurviveARestart(t *testing.T) {
	ts := newTestServer(t)
	linkID := ts.session // the link's own session, before anything replaces it
	if c := ts.do(http.MethodPost, "/api/password", map[string]string{"current": "", "new": testPassword}, nil); c != http.StatusOK {
		t.Fatalf("first password: %d", c)
	}
	longID, _ := ts.signIn(t, true)
	shortID, _ := ts.signIn(t, false)
	ts.session = "" // raw requests below carry exactly one header
	// Signed-out ones do not come back: a browser sends the id it was
	// handed, whatever ts.session's plumbing happens to add.
	sreq := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/signout", nil)
	sreq.Header.Set("Origin", "http://"+host)
	sreq.Header.Set(sessionHeader, shortID)
	rec := httptest.NewRecorder()
	ts.s.handler.ServeHTTP(rec, sreq)
	if rec.Code != http.StatusOK {
		t.Fatalf("signout: %d", rec.Code)
	}
	// The file holds hashes, never an id.
	data, err := os.ReadFile(ts.s.sessionsPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{longID, linkID} {
		if strings.Contains(string(data), id) {
			t.Error("the session file holds a session id")
		}
		h := sha256.Sum256([]byte(id))
		if !strings.Contains(string(data), hex.EncodeToString(h[:])) {
			t.Error("the session file does not hold the session's hash")
		}
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(ts.s.sessionsPath()); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("session file mode = %v, %v; want 0600", fi.Mode(), err)
		}
	}
	// Review focus 3: a restart keeps everyone who did not sign out.
	s2, err := func() (*Server, error) {
		c, l := ConfigPaths(ts.dir)
		return NewServer(c, l, slog.New(slog.DiscardHandler))
	}()
	if err == nil {
		s2.auth.setHosts([]string{host})
	}
	if err != nil {
		t.Fatal(err)
	}
	endLogs(t, s2)
	// It keeps what the signed-in list says of them, too.
	before, after := ts.s.auth.snapshotSessions(), s2.auth.snapshotSessions()
	for h, a := range after {
		b := before[h]
		if b == nil || a.Browser != b.Browser || a.Listener != b.Listener || a.Listener == "" ||
			!a.Created.Equal(b.Created) || a.Created.IsZero() || a.LastSeen.IsZero() {
			t.Errorf("after a restart the list says %+v, before it said %+v", a, b)
		}
	}
	call := func(id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/session", nil)
		req.Header.Set(sessionHeader, id)
		rec := httptest.NewRecorder()
		s2.startOnce()
		s2.handler.ServeHTTP(rec, req)
		return rec
	}
	if c := call(longID); c.Code != http.StatusOK {
		t.Errorf("long session after a restart: %d %s", c.Code, c.Body.String())
	}
	if c := call(linkID); c.Code != http.StatusOK {
		t.Errorf("link session after a restart: %d %s", c.Code, c.Body.String())
	}
	if c := call(shortID); c.Code != http.StatusUnauthorized {
		t.Errorf("a signed-out session came back: %d %s", c.Code, c.Body.String())
	}
	// An expired one does not come back either (fake clock).
	s3, err := func() (*Server, error) {
		c, l := ConfigPaths(ts.dir)
		return NewServer(c, l, slog.New(slog.DiscardHandler))
	}()
	if err != nil {
		t.Fatal(err)
	}
	endLogs(t, s3)
	s3.auth.now = func() time.Time { return time.Now().Add(31 * 24 * time.Hour) }
	if err := s3.loadSessions(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/session", nil)
	if s3.auth.session(req) {
		t.Error("a request without a header is a session")
	}
	req.Header.Set(sessionHeader, longID)
	if s3.auth.session(req) {
		t.Error("an expired session loaded")
	}
}

func TestSignoutAll(t *testing.T) {
	ts := newTestServer(t)
	if c := ts.do(http.MethodPost, "/api/password", map[string]string{"current": "", "new": testPassword}, nil); c != http.StatusOK {
		t.Fatalf("first password: %d", c)
	}
	other, _ := ts.signIn(t, false)
	if c := ts.do(http.MethodPost, "/api/signout-all", nil, nil); c != http.StatusOK {
		t.Fatalf("signout-all: %d", c)
	}
	// Even the caller's own session is gone.
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/session", nil)
	req.Header.Set(sessionHeader, other)
	rec := httptest.NewRecorder()
	ts.s.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("the other browser survived signout-all: %d", rec.Code)
	}
	// And a restart does not bring them back.
	s2, err := func() (*Server, error) {
		c, l := ConfigPaths(ts.dir)
		return NewServer(c, l, slog.New(slog.DiscardHandler))
	}()
	if err == nil {
		s2.auth.setHosts([]string{host})
	}
	if err != nil {
		t.Fatal(err)
	}
	endLogs(t, s2)
	req.Header.Set(sessionHeader, other)
	rec = httptest.NewRecorder()
	s2.startOnce()
	s2.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Error("signout-all did not reach the disk")
	}
}

// TestRemoteListenerRefusesSignin covers review focus 4: the network
// listener's mux answers 403 on the password door - while loopback
// keeps working with the same server, remote access always on.
func TestRemoteListenerRefusesSignin(t *testing.T) {
	ts := newTestServer(t)
	if c := ts.do(http.MethodPost, "/api/password", map[string]string{"current": "", "new": testPassword}, nil); c != http.StatusOK {
		t.Fatalf("first password: %d", c)
	}
	remote := ts.s.remoteAPI()
	call := func(method, path string) int {
		body := ""
		if method != http.MethodGet {
			body = "{}"
		}
		if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		req := httptest.NewRequest(method, "https://hcc.example"+path, strings.NewReader(body))
		req.Header.Set("Origin", "https://hcc.example")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		remote.ServeHTTP(rec, req)
		return rec.Code
	}
	if c := call(http.MethodPost, "/api/signin"); c != http.StatusForbidden {
		t.Errorf("remote signin: %d, want 403", c)
	}
	if c := call(http.MethodGet, "/api/signin/state"); c != http.StatusForbidden {
		t.Errorf("remote signin state: %d, want 403", c)
	}
	if c := call(http.MethodPost, "/api/password"); c != http.StatusForbidden {
		t.Errorf("remote password change: %d, want 403", c)
	}
	// The refusal marks the phone face, so the bare page can offer
	// pairing instead of a password form it could never answer here.
	req := httptest.NewRequest(http.MethodGet, "https://hcc.example/api/signin/state", nil)
	req.Header.Set("Origin", "https://hcc.example")
	rec := httptest.NewRecorder()
	remote.ServeHTTP(rec, req)
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("refusal body: %v (%s)", err, rec.Body.String())
	}
	if body["remote"] != true {
		t.Errorf("the refusal does not mark the phone face: %v", body)
	}
	// The very same server signs in on loopback, right now: remote
	// access being up costs the owner nothing.
	ts.session = ""
	ts.signIn(t, true)
}

// TestPasswordChangeRateLimited: a stolen session must not become a
// free oracle on the current password - the same counter as sign-in
// blocks it too.
func TestPasswordChangeRateLimited(t *testing.T) {
	ts := newTestServer(t)
	if c := ts.do(http.MethodPost, "/api/password", map[string]string{"current": "", "new": testPassword}, nil); c != http.StatusOK {
		t.Fatalf("first password: %d", c)
	}
	for i := 0; i < signinMaxFail-1; i++ {
		if c := ts.do(http.MethodPost, "/api/password", map[string]string{"current": "wrong wrong wrong", "new": "a different good one"}, nil); c != http.StatusUnauthorized {
			t.Fatalf("wrong current %d: %d", i, c)
		}
	}
	// The fifth wrong current blocks, and the right one stays refused
	// until the window passes.
	if c := ts.do(http.MethodPost, "/api/password", map[string]string{"current": "wrong wrong wrong", "new": "a different good one"}, nil); c != http.StatusTooManyRequests {
		t.Errorf("the blocking fifth wrong current: %d, want 429", c)
	}
	if c := ts.do(http.MethodPost, "/api/password", map[string]string{"current": testPassword, "new": "a different good one"}, nil); c != http.StatusTooManyRequests {
		t.Errorf("the right one during the block: %d, want 429", c)
	}
	ts.s.pwds.now = func() time.Time { return time.Now().Add(signinBlock + time.Minute) }
	if c := ts.do(http.MethodPost, "/api/password", map[string]string{"current": testPassword, "new": "a different good one"}, nil); c != http.StatusOK {
		t.Errorf("after the block ends: %d, want 200", c)
	}
}

// TestStaySessionSlidePersists: a 30-day session used on day 20 is
// good for 30 more days - and a restart must not forget that.
func TestStaySessionSlidePersists(t *testing.T) {
	ts := newTestServer(t)
	if c := ts.do(http.MethodPost, "/api/password", map[string]string{"current": "", "new": testPassword}, nil); c != http.StatusOK {
		t.Fatalf("first password: %d", c)
	}
	base := time.Now()
	ts.s.auth.now = func() time.Time { return base }
	id, _ := ts.signIn(t, true)
	call := func(srv *Server, at time.Time) int {
		srv.auth.now = func() time.Time { return at }
		req := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/session", nil)
		req.Header.Set(sessionHeader, id)
		rec := httptest.NewRecorder()
		srv.startOnce()
		srv.handler.ServeHTTP(rec, req)
		return rec.Code
	}
	// Day 20: used, the slide (10 days) is worth a write.
	if c := call(ts.s, base.Add(20*24*time.Hour)); c != http.StatusOK {
		t.Fatalf("day 20: %d", c)
	}
	// Restart (fresh server, real clock irrelevant), then day 40: the
	// saved end (day 50) still covers it. Without the persisted slide
	// the file would say day 30 and this would be 401.
	s2, err := func() (*Server, error) {
		c, l := ConfigPaths(ts.dir)
		return NewServer(c, l, slog.New(slog.DiscardHandler))
	}()
	if err != nil {
		t.Fatal(err)
	}
	endLogs(t, s2)
	if err == nil {
		s2.auth.setHosts([]string{host})
	}
	if c := call(s2, base.Add(40*24*time.Hour)); c != http.StatusOK {
		t.Errorf("day 40 after a restart: %d, want 200", c)
	}
}

// TestLinkOpenKeepsOtherSessions: opening the link adds one session
// and signs no one else out - a link open is a navigation, and
// "sign out everywhere" is the explicit tool.
func TestLinkOpenKeepsOtherSessions(t *testing.T) {
	ts := newTestServer(t)
	if c := ts.do(http.MethodPost, "/api/password", map[string]string{"current": "", "new": testPassword}, nil); c != http.StatusOK {
		t.Fatalf("first password: %d", c)
	}
	stayID, _ := ts.signIn(t, true)
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/login?token="+ts.s.auth.loginToken, nil)
	rec := httptest.NewRecorder()
	ts.s.handler.ServeHTTP(rec, req)
	loc := rec.Header().Get("Location")
	linkID, ok := strings.CutPrefix(loc, "/#session=")
	if rec.Code != http.StatusSeeOther || !ok {
		t.Fatalf("link open: %d %q", rec.Code, loc)
	}
	call := func(id string) int {
		req := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/session", nil)
		req.Header.Set(sessionHeader, id)
		rec := httptest.NewRecorder()
		ts.s.handler.ServeHTTP(rec, req)
		return rec.Code
	}
	if call(stayID) != http.StatusOK {
		t.Error("a link open signed the stay session out")
	}
	if call(linkID) != http.StatusOK {
		t.Error("the link session does not work")
	}
}

// TestNoSecretsInLogs guards the standing rule: neither a password nor
// a session id ever reaches the log.
func TestNoSecretsInLogs(t *testing.T) {
	var buf strings.Builder
	dir := t.TempDir()
	cfg, lib := ConfigPaths(dir)
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	s, err := NewServer(cfg, lib, logger)
	if err != nil {
		t.Fatal(err)
	}
	endLogs(t, s)
	s.auth.setHosts([]string{host})
	const pw = "a password nobody logs"
	req := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/password", strings.NewReader(`{"current":"","new":"`+pw+`"}`))
	req.Header.Set("Origin", "http://"+host)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.handler.ServeHTTP(rec, req) // no session: refused, nothing logged
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no-session change: %d", rec.Code)
	}
	id, _ := s.auth.login(s.auth.loginToken)
	req = httptest.NewRequest(http.MethodPost, "http://"+host+"/api/password", strings.NewReader(`{"current":"","new":"`+pw+`"}`))
	req.Header.Set("Origin", "http://"+host)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(sessionHeader, id)
	rec = httptest.NewRecorder()
	s.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("first password: %d %s", rec.Code, rec.Body.String())
	}
	// A wrong sign-in, then the log.
	req = httptest.NewRequest(http.MethodPost, "http://"+host+"/api/signin", strings.NewReader(`{"password":"wrong wrong wrong","stay":false}`))
	req.Header.Set("Origin", "http://"+host)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	s.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d", rec.Code)
	}
	logged := buf.String()
	for _, secret := range []string{pw, id, s.auth.loginToken, "wrong wrong wrong"} {
		if strings.Contains(logged, secret) {
			t.Errorf("the log holds a secret: %s", logged)
		}
	}
}
