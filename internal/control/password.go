package control

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// Password sign-in (docs/superpowers/specs/2026-12-03-password-login-design.md).
//
// The login link stays the escape hatch; a password is what a person
// types on the sign-in page. The first password only arrives through a
// link session, so no local program can claim the Control Center before
// its owner. The password is stored as PBKDF2-HMAC-SHA256 (600,000
// iterations, 16-byte random salt) in an owner-only file, compared in
// constant time. Browser sessions (auth.sessions) persist hashed like
// the paired devices, so a restart does not sign anyone out.
//
// The password and the session ids are secrets: they never enter a
// response, an error or the log.

// Password rules and the sign-in rate limit. The KDF cost is pinned low
// in tests (a full 600,000 iterations per try would make the rate-limit
// test crawl); production code always sees pbkdf2Iters.
const (
	minPasswordLen = 12
	signinMaxFail  = 5                // wrong tries before the block
	signinBlock    = 15 * time.Minute // how long sign-in stays refused
	pbkdf2Iters    = 600_000          // OWASP's PBKDF2-SHA256 figure
	pbkdf2KeyLen   = 32               // bytes of derived key
	saltLen        = 16               // random salt per password
)

// pbkdf2TestIters is 0 outside tests; a test sets it to a few thousand
// and pins the stored file's iteration count to the same value.
var pbkdf2TestIters = 0

// passwordFile is the store's name inside the CC config dir.
const passwordFile = "signin.json"

// storedPassword is the file's shape: only what a check needs.
type storedPassword struct {
	Salt       string `json:"salt"`  // base64, 16 random bytes
	Hash       string `json:"hash"`  // base64, PBKDF2-SHA256 of the password
	Iterations int    `json:"iters"` // pinned: an old file keeps verifying
	// SetAt is when it was set, for the log line only - no secret.
	SetAt time.Time `json:"setAt"`
}

// passwordStore is the file-backed password, and the sign-in rate limit.
type passwordStore struct {
	path string
	now  func() time.Time
	log  *slog.Logger

	mu     sync.Mutex
	stored *storedPassword // nil: none set yet
	fails  map[string]*failState
}

func newPasswordStore(dir string, log *slog.Logger) *passwordStore {
	return &passwordStore{path: filepath.Join(dir, passwordFile), now: time.Now, log: log,
		fails: map[string]*failState{}}
}

// load reads an existing store. A file that cannot be read is an error
// (fail closed: a damaged password file must not read as "no password
// set", which would let a local program set one); a missing file is the
// normal "never set a password" state.
func (p *passwordStore) load() error {
	data, err := os.ReadFile(p.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	// A store another program made readable by others is refused, not
	// adopted: fail closed, the owner fixes it with chmod.
	if err := p.checkFileMode(); err != nil {
		return err
	}
	var sp storedPassword
	if err := json.Unmarshal(data, &sp); err != nil {
		return fmt.Errorf("sign-in file %s: %w", p.path, err)
	}
	// A file weaker than today's figure is refused, not silently
	// accepted (and never re-derived on a mere login). Tests lower the
	// figure through pbkdf2TestIters.
	minIters := pbkdf2Iters
	if pbkdf2TestIters > 0 {
		minIters = pbkdf2TestIters
	}
	if sp.Iterations < minIters || len(sp.Salt) == 0 || len(sp.Hash) == 0 {
		return fmt.Errorf("sign-in file %s: malformed", p.path)
	}
	p.mu.Lock()
	p.stored = &sp
	p.mu.Unlock()
	return nil
}

// setPassword stores a new password: at least minPasswordLen characters,
// no other rule (the person chooses something they can remember).
func (p *passwordStore) setPassword(pw string) error {
	if len(pw) < minPasswordLen {
		return fmt.Errorf("the password needs at least %d characters", minPasswordLen)
	}
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	iters := pbkdf2Iters
	if pbkdf2TestIters > 0 {
		iters = pbkdf2TestIters
	}
	key, err := pbkdf2.Key(sha256.New, pw, salt, iters, pbkdf2KeyLen)
	if err != nil {
		return err
	}
	sp := &storedPassword{
		Salt:       base64.StdEncoding.EncodeToString(salt),
		Hash:       base64.StdEncoding.EncodeToString(key),
		Iterations: iters,
		SetAt:      p.now(),
	}
	p.mu.Lock()
	p.stored = sp
	p.mu.Unlock()
	return p.save(sp)
}

// save writes the store owner-only and atomically.
func (p *passwordStore) save(sp *storedPassword) error {
	data, err := json.Marshal(sp)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(p.path, data); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return nil // there are no POSIX modes; the ACL from CreateTemp stands
	}
	// Chmod after the rename as well: an existing file keeps its mode.
	if err := os.Chmod(p.path, 0o600); err != nil {
		return err
	}
	info, err := os.Stat(p.path)
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("sign-in file %s is readable by others", p.path)
	}
	return nil
}

// checkFileMode refuses a store another program made world-readable.
func (p *passwordStore) checkFileMode() error {
	if runtime.GOOS == "windows" {
		return nil // no POSIX modes to check
	}
	info, err := os.Stat(p.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("sign-in file %s is readable by others: fix it with chmod 600", p.path)
	}
	return nil
}

// check verifies a password against the store, in constant time.
func (p *passwordStore) check(pw string) bool {
	p.mu.Lock()
	sp := p.stored
	p.mu.Unlock()
	if sp == nil {
		return false
	}
	salt, err := base64.StdEncoding.DecodeString(sp.Salt)
	if err != nil {
		return false
	}
	want, err := base64.StdEncoding.DecodeString(sp.Hash)
	if err != nil {
		return false
	}
	key, err := pbkdf2.Key(sha256.New, pw, salt, sp.Iterations, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(key, want) == 1
}

// isSet reports whether a password exists (the page's only clue).
func (p *passwordStore) isSet() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stored != nil
}

// blocked reports whether sign-in from ip is inside a failure block.
func (p *passwordStore) blocked(ip string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.fails[ip]
	return ok && st.until.After(p.now())
}

// badTry counts one wrong password from ip: signinMaxFail of them block
// sign-in for signinBlock. It reports whether the failure filled the
// count, so the caller can log the block once. Like the hub's pairing
// fails, silent addresses fade out of the map.
func (p *passwordStore) badTry(ip string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	for k, st := range p.fails {
		if now.Sub(st.touch) > signinBlock && !st.until.After(now) {
			delete(p.fails, k)
		}
	}
	st, ok := p.fails[ip]
	if !ok {
		st = &failState{}
		p.fails[ip] = st
	}
	st.touch = now
	st.count++
	if st.count >= signinMaxFail {
		st.count = 0
		st.until = now.Add(signinBlock)
		return true
	}
	return false
}

// ipOf is the loopback peer's address; the CC only ever listens on
// loopback, so this is one person on one machine - the block covers the
// machine, not a browser.
func ipOf(r *http.Request) string {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return ip
}

// --- API ---

// sessionOut is what a sign-in or a link login hands the page.
type sessionOut struct {
	Session   string    `json:"session"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// signin is POST /api/signin: the password, and whether to stay 30 days.
// The answer never says whether a password is set beyond the state the
// page already shows; a wrong one and a blocked machine get the same
// shape, so guessing learns nothing.
func (s *Server) signin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
		Stay     bool   `json:"stay"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	defer clearRequestSecrets(&req.Password)
	ip := ipOf(r)
	if s.pwds.blocked(ip) {
		s.log.Warn("sign-in refused: too many wrong passwords", "ip", ip)
		writeError(w, http.StatusTooManyRequests, errString("too many wrong passwords: sign-in is paused for a while"))
		return
	}
	if !s.pwds.check(req.Password) {
		// The block lands on this very try: the fifth wrong password
		// is already refused with 429, so the sixth - even a correct
		// one - cannot get through.
		if s.pwds.badTry(ip) {
			s.log.Warn("sign-in blocked: too many wrong passwords", "ip", ip)
			writeError(w, http.StatusTooManyRequests, errString("too many wrong passwords: sign-in is paused for a while"))
			return
		}
		s.log.Warn("sign-in refused: wrong password", "ip", ip)
		s.recordSignIn(false)
		setTold(w)
		writeError(w, http.StatusUnauthorized, errString("wrong password"))
		return
	}
	// The loopback mux is the only door that makes sessions: the remote
	// listener refuses the password routes, so every session it records is
	// this computer's own.
	id, exp := s.auth.newSession(req.Stay, false, r.UserAgent(), "local")
	if err := s.saveSessions(); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.log.Info("signed in", "stay", req.Stay)
	s.recordSignIn(true)
	setTold(w)
	writeJSON(w, http.StatusOK, sessionOut{Session: id, ExpiresAt: exp})
}

// signout is POST /api/signout: this browser only.
func (s *Server) signout(w http.ResponseWriter, r *http.Request) {
	s.auth.logout(r)
	if err := s.saveSessions(); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{})
}

// signoutAll is POST /api/signout-all: every browser session, not the
// paired devices (a phone is a person's own, watched from Settings).
func (s *Server) signoutAll(w http.ResponseWriter, _ *http.Request) {
	s.auth.dropSessions()
	if err := s.saveSessions(); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.log.Info("signed out every browser session")
	writeJSON(w, http.StatusOK, map[string]string{})
}

// signinState is GET /api/signin/state: the page needs only this.
func (s *Server) signinState(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"passwordSet": s.pwds.isSet()})
}

// setPassword is POST /api/password: the guard already demands a
// session. Changing needs the current password, except in a session
// that came from the link (the forgot-it case). Guessing the current
// one is the same attack as guessing it at sign-in (a stolen 30-day
// session should not turn into a free oracle), so the wrong ones feed
// the same per-machine counter and a blocked machine gets 429 here too.
func (s *Server) setPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	defer clearRequestSecrets(&req.Current, &req.New)
	ip := ipOf(r)
	fromLink := s.auth.sessionFromLink(r)
	// The rate limit guards the GUESSING, and guessing only happens
	// once a password is set: before that, "current" is not checked at
	// all (the link sets the first password), so counting its empty
	// value would block a machine that never guessed.
	if s.pwds.isSet() {
		if s.pwds.blocked(ip) {
			s.log.Warn("password change refused: too many wrong passwords", "ip", ip)
			writeError(w, http.StatusTooManyRequests, errString("too many wrong passwords: changing the password is paused for a while"))
			return
		}
		if !fromLink && !s.pwds.check(req.Current) {
			if s.pwds.badTry(ip) {
				s.log.Warn("password change blocked: too many wrong passwords", "ip", ip)
				writeError(w, http.StatusTooManyRequests, errString("too many wrong passwords: changing the password is paused for a while"))
				return
			}
			s.log.Warn("password change refused", "ip", ip)
			writeError(w, http.StatusUnauthorized, errString("the current password is not right"))
			return
		}
	}
	if err := s.pwds.setPassword(req.New); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// The link's escape hatch is spent: a new password only changes
	// through itself now, so the new session must not be a link one.
	// The session that set the password stays usable: the page keeps
	// its id, and only the link right is spent (replace is for a
	// session whose id got around - the sign-in answer's).
	s.auth.endLinkRight(r)
	if err := s.saveSessions(); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.log.Info("password set")
	setKind(w, "settings")
	writeJSON(w, http.StatusOK, map[string]string{})
}

// clearRequestSecrets drops the decoded secrets when a handler is
// done. Go strings are immutable and may be shared, so there is no
// clearing their bytes; dropping the reference is what we have (the
// password never goes into a response, an error or the log).
func clearRequestSecrets(ptrs ...*string) {
	for _, p := range ptrs {
		if p != nil {
			*p = ""
		}
	}
}

// sessionsList answers the signed-in list: which browsers hold a session
// now, and which one this request is. Metadata only - never a token or
// its hash.
func (s *Server) sessionsList(w http.ResponseWriter, r *http.Request) {
	id, _ := s.auth.lookup(r)
	current, _ := s.auth.viewOf(id)
	writeJSON(w, http.StatusOK, map[string]any{"sessions": s.auth.listSessions(), "current": current.ID})
}

// sessionsDelete ends the session an opaque id names.
func (s *Server) sessionsDelete(w http.ResponseWriter, r *http.Request) {
	if !s.auth.revokeByID(r.PathValue("id")) {
		writeError(w, http.StatusNotFound, errString("no such session"))
		return
	}
	if err := s.saveSessions(); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
