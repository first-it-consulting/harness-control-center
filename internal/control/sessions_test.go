package control

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// TestSessionsMetadata pins the signed-in list: metadata only (never a
// token or its hash), one row per session with its browser, listener and
// timestamps, revocation by the opaque id, and the remote listener's
// refusal.
func TestSessionsMetadata(t *testing.T) {
	ts := newTestServer(t)
	// The link session that opened the server sets the password, then
	// signs itself out so the list holds exactly the two browsers.
	if code := ts.do(http.MethodPost, "/api/password", map[string]any{"current": "", "new": testPassword}, nil); code != http.StatusOK {
		t.Fatalf("set password: %d", code)
	}
	if code := ts.do(http.MethodPost, "/api/signout", nil, nil); code != http.StatusOK {
		t.Fatalf("signout: %d", code)
	}
	ts.session = ""
	id1, _ := ts.signIn(t, true)
	id2, _ := ts.signIn(t, false)
	ts.session = id2

	var list struct {
		Sessions []sessionView `json:"sessions"`
		Current  string        `json:"current"`
	}
	if code := ts.do(http.MethodGet, "/api/sessions", nil, &list); code != http.StatusOK {
		t.Fatalf("list: %d", code)
	}
	if len(list.Sessions) != 2 {
		t.Fatalf("sessions: %d, want 2", len(list.Sessions))
	}
	marked := false
	for _, sv := range list.Sessions {
		if sv.ID == list.Current {
			marked = true
		}
	}
	if !marked || list.Current == "" {
		t.Errorf("current does not mark a row: %q", list.Current)
	}
	for _, sv := range list.Sessions {
		if sv.ID == "" || sv.Browser == "" || sv.Listener != "local" || sv.Created.IsZero() || sv.LastSeen.IsZero() {
			t.Errorf("a row is missing metadata: %+v", sv)
		}
	}
	// The list never carries a token or its hash.
	body := ts.raw(http.MethodGet, "/api/sessions", "", nil).Body.String()
	for _, secret := range []string{id1, id2, hashSession(id1), hashSession(id2)} {
		if strings.Contains(body, secret) {
			t.Error("the signed-in list leaks a token or its hash")
		}
	}
	// Revocation by the opaque id: the older session dies, this one lives.
	other := list.Sessions[0]
	if code := ts.do(http.MethodDelete, "/api/sessions/"+other.ID, nil, nil); code != http.StatusOK {
		t.Fatalf("delete: %d", code)
	}
	ts.session = id1
	if rec := ts.raw(http.MethodGet, "/api/sessions", "", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("a revoked session still works: %d", rec.Code)
	}
	// An unknown id is a 404, never a silent success.
	ts.session = id2
	if code := ts.do(http.MethodDelete, "/api/sessions/nosuchid", nil, nil); code != http.StatusNotFound {
		t.Errorf("unknown id: %d", code)
	}
	// The remote listener does not carry the list at all.
	srv, hub := testRemote(t, nil)
	pairCode, _, err := hub.newPairCode()
	if err != nil {
		t.Fatal(err)
	}
	rep := doRemote(t, srv, "POST", "/api/pair", `{"code":"`+pairCode+`","name":"Pixel"}`, nil)
	if rep.code != http.StatusOK {
		t.Fatalf("pair: %d", rep.code)
	}
	var tok struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rep.body, &tok); err != nil {
		t.Fatal(err)
	}
	// The remote face's device allowlist does not carry the list at all:
	// an unknown device path is a 404, as every other one is.
	rep = doRemote(t, srv, "GET", "/api/sessions", "", map[string]string{sessionHeader: tok.Token})
	if rep.code != http.StatusNotFound {
		t.Errorf("remote sessions: %d, want 404", rep.code)
	}
}
