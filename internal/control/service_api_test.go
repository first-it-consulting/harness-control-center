package control

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// fakeStayUp stands for launchd: it records, it does not touch the Mac.
type fakeStayUp struct{ loaded bool }

func (f *fakeStayUp) Running(context.Context) bool { return f.loaded }

func (f *fakeStayUp) Install(_ context.Context, exe, dir string) (bool, error) {
	if exe == "" || dir == "" {
		return false, context.DeadlineExceeded
	}
	f.loaded = true
	return true, nil
}

func (f *fakeStayUp) Uninstall(context.Context) error { f.loaded = false; return nil }

// The Settings switch "Start the Control Center with this Mac" installs and
// undoes the agent through these routes.
func TestServiceToggleDesktop(t *testing.T) {
	ts := newTestServer(t)
	fake := &fakeStayUp{}
	ts.s.stayUpOK = true
	ts.s.stayUp = fake
	rec := ts.raw(http.MethodGet, "/api/service", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET: %d %s", rec.Code, rec.Body.String())
	}
	var st struct {
		Supported bool `json:"supported"`
		Installed bool `json:"installed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.Supported || st.Installed {
		t.Errorf("state %v", st)
	}
	rec = ts.raw(http.MethodPost, "/api/service", `{"on":true}`, map[string]string{"Origin": "http://" + host, "Content-Type": "application/json"})
	if rec.Code != http.StatusOK || !fake.loaded || !strings.Contains(rec.Body.String(), `"installed":true`) {
		t.Fatalf("install: %d %s loaded %v", rec.Code, rec.Body.String(), fake.loaded)
	}
	rec = ts.raw(http.MethodPost, "/api/service", `{"on":false}`, map[string]string{"Origin": "http://" + host, "Content-Type": "application/json"})
	if rec.Code != http.StatusOK || fake.loaded {
		t.Fatalf("uninstall: %d loaded %v", rec.Code, fake.loaded)
	}
	// The body is strict like everywhere else.
	if rec := ts.raw(http.MethodPost, "/api/service", `{"on":true,"dir":"/elsewhere"}`, map[string]string{"Origin": "http://" + host, "Content-Type": "application/json"}); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown field: %d", rec.Code)
	}
}

// Where hcc cannot install a service the switch is off, and asking for it
// says so plainly instead of half-doing something.
func TestServiceToggleUnsupported(t *testing.T) {
	ts := newTestServer(t)
	ts.s.stayUpOK = false
	ts.s.stayUp = nil
	rec := ts.raw(http.MethodGet, "/api/service", "", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"supported":false`) {
		t.Fatalf("GET: %d %s", rec.Code, rec.Body.String())
	}
	rec = ts.raw(http.MethodPost, "/api/service", `{"on":true}`, map[string]string{"Origin": "http://" + host, "Content-Type": "application/json"})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "hcc control install") {
		t.Errorf("POST: %d %s", rec.Code, rec.Body.String())
	}
}
