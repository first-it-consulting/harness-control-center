package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"
)

// The persistent browser-session store: sessions live in auth (by the
// hash of their id, like a paired device's token) and this file is what
// lets a restart keep everyone signed in. The ids themselves never
// touch the disk.

// sessionsFile is the store's name inside the CC config dir.
const sessionsFile = "sessions.json"

// storedSession is one entry of the file.
type storedSession struct {
	Hash     string    `json:"hash"` // sha256 of the session id, hex
	Expires  time.Time `json:"expires"`
	Long     bool      `json:"long,omitempty"`
	FromLink bool      `json:"fromLink,omitempty"`
	// What the signed-in list shows: without it every restart turned all
	// rows into unknown browsers. Zero in a file from before.
	Browser  string    `json:"browser,omitempty"`
	Listener string    `json:"listener,omitempty"`
	Created  time.Time `json:"created,omitzero"`
	LastSeen time.Time `json:"lastSeen,omitzero"`
}

func (s *Server) sessionsPath() string { return filepath.Join(s.dir, sessionsFile) }

// loadSessions reads the store at startup. Expired entries are dropped
// (and will be gone from the next save); unreadable garbage is an
// error, so a damaged file is noticed instead of silently signing
// everyone out at the next save.
func (s *Server) loadSessions() error {
	data, err := os.ReadFile(s.sessionsPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var entries []storedSession
	if err := json.Unmarshal(data, &entries); err != nil {
		return fmt.Errorf("session file %s: %w", s.sessionsPath(), err)
	}
	now := s.auth.now()
	byHash := map[string]*session{}
	for _, e := range entries {
		if e.Hash == "" || now.After(e.Expires) {
			continue
		}
		byHash[e.Hash] = &session{
			Expires: e.Expires, Long: e.Long, FromLink: e.FromLink,
			Browser: e.Browser, Listener: e.Listener, Created: e.Created, LastSeen: e.LastSeen,
		}
	}
	s.auth.loadSessions(byHash)
	return nil
}

// saveSessions writes the current sessions, expired ones gone and the
// oldest past the cap dropped, atomically and owner-only.
func (s *Server) saveSessions() error {
	all := s.auth.snapshotSessions()
	now := s.auth.now()
	entries := make([]storedSession, 0, len(all))
	for h, sess := range all {
		if now.After(sess.Expires) {
			continue
		}
		entries = append(entries, storedSession{
			Hash: h, Expires: sess.Expires, Long: sess.Long, FromLink: sess.FromLink,
			Browser: sess.Browser, Listener: sess.Listener, Created: sess.Created, LastSeen: sess.LastSeen,
		})
	}
	slices.SortFunc(entries, func(a, b storedSession) int { return a.Expires.Compare(b.Expires) })
	if len(entries) > maxSessions {
		entries = entries[len(entries)-maxSessions:]
	}
	data, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(s.sessionsPath(), data); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return nil // no POSIX modes; the ACL from CreateTemp stands
	}
	// Chmod after the rename as well: an existing file keeps its mode.
	return os.Chmod(s.sessionsPath(), 0o600)
}
