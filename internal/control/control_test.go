package control

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
	"github.com/first-it-consulting/harness-control-center/internal/version"
)

const host = "127.0.0.1:7878"

const okHarness = `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: hello, description: says hello}
spec:
  runtime: claude-code
  prompt: hi
`

// requireCredentialStore skips a test that stores a credential. The store is
// unix-only by design: internal/credentials/private_other.go answers every
// non-unix platform with "credentials are only supported on Linux and macOS", so the
// PUT answers 400 on Windows and a test that seeds one cannot run there.
func requireCredentialStore(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the credential store is unix-only (internal/credentials/private_other.go)")
	}
}

// testServer is a Control Center with a signed-in client.
type testServer struct {
	t       *testing.T
	s       *Server
	dir     string
	session string
}

// endLogs stops a server's activity writers before TempDir removes the
// directory: a write still in flight would land in a directory being deleted,
// and Windows deletes no file that somebody has open.
func endLogs(t *testing.T, s *Server) {
	t.Helper()
	t.Cleanup(func() {
		s.activityRunners.Close()
		_ = s.activity.Close()
	})
}

func newTestServer(t *testing.T) *testServer {
	t.Helper()
	dir := t.TempDir()
	cfg, lib := ConfigPaths(dir)
	s, err := NewServer(cfg, lib, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	s.auth.setHosts([]string{host, "localhost:7878"})
	// Tests' ssh runners must never be dialed for real.
	s.installs.activeJobs = unreachable
	s.installs.holdImage = func(context.Context, string, string) error { return errUnreachable }
	s.installs.imageHold = func(context.Context, string, string) (runner.ImageHold, error) {
		return runner.ImageHold{}, errUnreachable
	}
	s.installs.releaseImage = func(context.Context, string, string) error { return errUnreachable }
	ts := &testServer{t: t, s: s, dir: dir}
	endLogs(t, s)
	rec := ts.raw(http.MethodGet, "/login?token="+s.auth.loginToken, "", nil)
	loc := rec.Header().Get("Location")
	session, ok := strings.CutPrefix(loc, "/#session=")
	if rec.Code != http.StatusSeeOther || !ok || len(session) != 64 {
		t.Fatalf("login: %d %q", rec.Code, loc)
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Error("login set a cookie: cookies reach every port of 127.0.0.1")
	}
	ts.session = session
	return ts
}

func (ts *testServer) raw(method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://"+host+path, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	if _, set := hdr[sessionHeader]; !set && ts.session != "" {
		req.Header.Set(sessionHeader, ts.session)
	}
	rec := httptest.NewRecorder()
	ts.s.ServeHTTP(rec, req)
	return rec
}

// do sends an API call the way the UI does and decodes the answer.
func (ts *testServer) do(method, path string, body, out any) int {
	ts.t.Helper()
	var b []byte
	if body != nil {
		b, _ = json.Marshal(body)
	}
	hdr := map[string]string{"Origin": "http://" + host}
	if body != nil {
		hdr["Content-Type"] = "application/json"
	}
	rec := ts.raw(method, path, string(b), hdr)
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			ts.t.Fatalf("%s %s: %d %q: %v", method, path, rec.Code, rec.Body.String(), err)
		}
	}
	return rec.Code
}

func TestAuth(t *testing.T) {
	ts := newTestServer(t)
	anon := &testServer{t: t, s: ts.s}

	if rec := anon.raw(http.MethodGet, "/api/jobs", "", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("no session: %d", rec.Code)
	}
	if rec := anon.raw(http.MethodGet, "/login?token=wrong", "", nil); rec.Code != http.StatusForbidden {
		t.Errorf("wrong login token: %d", rec.Code)
	}
	// DNS rebinding: a page on evil.example resolving to 127.0.0.1.
	req := httptest.NewRequest(http.MethodGet, "http://evil.example:7878/api/jobs", nil)
	req.Header.Set(sessionHeader, ts.session)
	rec := httptest.NewRecorder()
	ts.s.ServeHTTP(rec, req)
	if rec.Code != http.StatusMisdirectedRequest {
		t.Errorf("foreign Host: %d", rec.Code)
	}
	body := `{"yaml":"x"}`
	for name, tc := range map[string]struct {
		hdr  map[string]string
		code int
	}{
		"no session":    {map[string]string{"Content-Type": "application/json", "Origin": "http://" + host, sessionHeader: ""}, http.StatusUnauthorized},
		"wrong session": {map[string]string{"Content-Type": "application/json", "Origin": "http://" + host, sessionHeader: "x"}, http.StatusUnauthorized},
		"no origin":     {map[string]string{"Content-Type": "application/json"}, http.StatusForbidden},
		"cross origin":  {map[string]string{"Content-Type": "application/json", "Origin": "http://evil.example"}, http.StatusForbidden},
	} {
		if rec := ts.raw(http.MethodPost, "/api/check", body, tc.hdr); rec.Code != tc.code {
			t.Errorf("%s: %d, want %d", name, rec.Code, tc.code)
		}
	}
	// A form post (what another site could make the browser send) is
	// not JSON.
	if rec := ts.raw(http.MethodPost, "/api/check", "yaml=x", map[string]string{
		"Content-Type": "application/x-www-form-urlencoded", "Origin": "http://" + host,
	}); rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("form post: %d", rec.Code)
	}
	var out map[string]any
	if code := ts.do(http.MethodPost, "/api/logout", map[string]string{}, &out); code != http.StatusOK {
		t.Fatalf("logout: %d", code)
	}
	if rec := ts.raw(http.MethodGet, "/api/jobs", "", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("after logout: %d", rec.Code)
	}
}

// TestAccountName pins the sidebar's name setting: empty until the owner
// sets one, stored in its own file, and a name too long to be a name is
// refused.
func TestAccountName(t *testing.T) {
	ts := newTestServer(t)
	var out struct{ Name string }
	if code := ts.do(http.MethodGet, "/api/account", nil, &out); code != http.StatusOK {
		t.Fatalf("account: %d", code)
	}
	if out.Name != "" {
		t.Errorf("fresh Control Center has a name: %q", out.Name)
	}
	if code := ts.do(http.MethodPut, "/api/account", map[string]string{"name": "HW"}, &out); code != http.StatusOK {
		t.Fatalf("put: %d", code)
	}
	if out.Name != "HW" {
		t.Errorf("put answered %q", out.Name)
	}
	if code := ts.do(http.MethodGet, "/api/account", nil, &out); code != http.StatusOK || out.Name != "HW" {
		t.Errorf("get after put: %d %q", code, out.Name)
	}
	// The name survives a restart: a second Control Center on the same
	// directory reads the same file.
	dir := ts.dir
	cfg, lib := ConfigPaths(dir)
	again, err := NewServer(cfg, lib, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	endLogs(t, again)
	again.auth.setHosts([]string{host})
	rec := again2Get(t, again)
	if rec != "HW" {
		t.Errorf("after a restart the name is %q", rec)
	}
	if code := ts.do(http.MethodPut, "/api/account", map[string]string{"name": strings.Repeat("n", 61)}, &out); code != http.StatusBadRequest {
		t.Errorf("a 61-character name: %d", code)
	}
}

// again2Get reads the account name from a second server on the same dir.
func again2Get(t *testing.T, s *Server) string {
	t.Helper()
	// The second server has no session of its own: log in as its owner, the
	// way newTestServer does, on the same host the guard accepts.
	lrec := httptest.NewRecorder()
	s.ServeHTTP(lrec, httptest.NewRequest(http.MethodGet, "http://"+host+"/login?token="+s.auth.loginToken, nil))
	session, ok := strings.CutPrefix(lrec.Header().Get("Location"), "/#session=")
	if !ok {
		t.Fatalf("second login: %d %q", lrec.Code, lrec.Header().Get("Location"))
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/account", nil)
	req.Header.Set(sessionHeader, session)
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("account after restart: %d %q", rec.Code, rec.Body.String())
	}
	var out struct{ Name string }
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("account: %v", err)
	}
	return out.Name
}

// TestVersionEndpoint pins the badge's source: the brand's version badge
// reads the Control Center's own build version from here, and a browser
// without a session does not get it.
func TestVersionEndpoint(t *testing.T) {
	ts := newTestServer(t)
	var out struct{ Version string }
	if code := ts.do(http.MethodGet, "/api/version", nil, &out); code != http.StatusOK {
		t.Fatalf("version: %d", code)
	}
	if out.Version != version.Version {
		t.Errorf("version: got %q, want %q", out.Version, version.Version)
	}
	anon := &testServer{t: t, s: ts.s}
	if rec := anon.raw(http.MethodGet, "/api/version", "", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("no session: %d", rec.Code)
	}
}

func TestDownloadTickets(t *testing.T) {
	ts := newTestServer(t)
	anon := &testServer{t: t, s: ts.s}
	if rec := anon.raw(http.MethodGet, "/download/"+strings.Repeat("a", 64), "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("unknown ticket: %d", rec.Code)
	}
	id := ts.s.auth.newTicket("r/job-1")
	ts.s.auth.now = func() time.Time { return time.Now().Add(2 * ticketTTL) }
	if _, ok := ts.s.auth.redeem(id); ok {
		t.Error("an expired ticket was redeemed")
	}
}

func TestSessionsExpire(t *testing.T) {
	ts := newTestServer(t)
	ts.s.auth.now = func() time.Time { return time.Now().Add(SessionTTL + time.Minute) }
	if rec := ts.raw(http.MethodGet, "/api/jobs", "", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("expired session: %d", rec.Code)
	}
}

func TestStaticFilesAndHeaders(t *testing.T) {
	ts := newTestServer(t)
	for path, ctype := range map[string]string{"/": "text/html", "/app.js": "javascript", "/dashboard.js": "javascript", "/local.js": "javascript", "/credentials.js": "javascript", "/settings.js": "javascript", "/models.js": "javascript", "/harness-form.js": "javascript", "/network.js": "javascript", "/shell.js": "javascript", "/states.js": "javascript", "/agents.js": "javascript", "/agent.js": "javascript", "/session.js": "javascript", "/home.js": "javascript", "/eye.svg": "image/svg+xml", "/eye-off.svg": "image/svg+xml", "/style.css": "text/css", "/icon.svg": "image/svg+xml", "/manifest.webmanifest": "manifest+json"} {
		rec := ts.raw(http.MethodGet, path, "", nil)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), ctype) {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Header().Get("Content-Type"))
		}
		csp := rec.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "manifest-src 'self'") ||
			!strings.Contains(csp, "frame-ancestors 'none'") || strings.Contains(csp, "unsafe") {
			t.Errorf("%s: CSP %q", path, csp)
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: no nosniff", path)
		}
	}
}

// The UI shows agent-written text; it must never be parsed as HTML.
func TestWebNeverParsesHTML(t *testing.T) {
	forbidden := regexp.MustCompile(`innerHTML|outerHTML|insertAdjacentHTML|document\.write|\beval\(|new Function|DOMParser|createContextualFragment|srcdoc`)
	entries, err := webFS.ReadDir("web")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		data, _ := webFS.ReadFile("web/" + e.Name())
		if strings.HasSuffix(e.Name(), ".js") && forbidden.Match(data) {
			t.Errorf("%s uses %q", e.Name(), forbidden.Find(data))
		}
		if strings.HasSuffix(e.Name(), ".html") {
			if regexp.MustCompile(`<script(?:\s[^>]*)?>\s*[^<\s]`).Match(data) || regexp.MustCompile(`\son[a-z]+=|\sstyle=`).Match(data) {
				t.Errorf("%s has inline script, handlers or styles (the CSP forbids them)", e.Name())
			}
		}
	}
}

// A checkbox inside a label sits beside its words: the CSS that does it
// is label.check, and a plain label stacks (the field below its name,
// which is wrong for a checkbox - the box then floats above its words,
// the bug the user reported on the "Start the Control Center with this
// Mac" row). A view's checkbox is built with type: "checkbox"; the
// label that wraps it must carry class "check".
func TestWebCheckboxesUseTheCheckLabel(t *testing.T) {
	entries, err := webFS.ReadDir("web")
	if err != nil {
		t.Fatal(err)
	}
	checkbox := regexp.MustCompile(`type:\s*"checkbox"`)
	// Every h("label", …, X pattern, with the class captured so the
	// plain ones can be named. X is the identifier a view names its
	// box with (box, ok, confirmBox, reads, requests, local, priv,
	// trust, free).
	label := regexp.MustCompile(`h\("label",\s*\{([^}]*)\},\s*(ok|confirmBox|box|reads|requests|local|priv|trust|free)`)
	// A switch is a checkbox that is its own control: no label wraps it,
	// so it is not a box that could float above words.
	switchBox := regexp.MustCompile(`class:\s*"switch"`)
	seen := 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".js") {
			continue
		}
		data, _ := webFS.ReadFile("web/" + e.Name())
		text := string(data)
		n := len(checkbox.FindAllString(text, -1)) - len(switchBox.FindAllString(text, -1))
		seen += n
		if n == 0 {
			continue
		}
		for _, m := range label.FindAllStringSubmatch(text, -1) {
			if !strings.Contains(m[1], "check") {
				t.Errorf("%s: a checkbox goes into a plain label (%q); it needs class \"check\"", e.Name(), m[0])
			}
		}
		if got := len(label.FindAllString(text, -1)); got < n {
			t.Errorf("%s: %d checkboxes but only %d labels the test can see; a box the test cannot follow may float above its words",
				e.Name(), n, got)
		}
	}
	if seen < 5 {
		t.Fatalf("only %d checkboxes found; the pattern is wrong", seen)
	}
}

// A badge's colour class says how urgent something looks, not what it is, so
// a caller that passes one has to say which meaning the badge carries. A key
// that is not in the vocabulary would mean a badge with no sentence at all,
// and a key that is in it by accident (a colour borrowed for a different
// thing) means a badge that explains itself wrongly - which is worse.
func TestBadgeMeaningKeysExist(t *testing.T) {
	states, err := webFS.ReadFile("web/states.js")
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]bool{}
	for _, m := range regexp.MustCompile(`\["([a-z-]+)", "`).FindAllStringSubmatch(string(states), -1) {
		known[m[1]] = true
	}
	if len(known) < 20 {
		t.Fatalf("only %d explanation keys found; the pattern is wrong", len(known))
	}
	entries, err := webFS.ReadDir("web")
	if err != nil {
		t.Fatal(err)
	}
	call := regexp.MustCompile(`badge\(([^()]*)\)`)
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".js") {
			continue
		}
		data, _ := webFS.ReadFile("web/" + e.Name())
		for _, m := range call.FindAllStringSubmatch(string(data), -1) {
			args := strings.Split(m[1], ",")
			if len(args) < 3 {
				continue
			}
			key := strings.Trim(strings.TrimSpace(args[2]), "\"")
			if !strings.HasPrefix(strings.TrimSpace(args[2]), "\"") {
				continue // a computed key: checked where it is built
			}
			if !known[key] {
				t.Errorf("%s: badge explains itself with %q, which the vocabulary does not know", e.Name(), key)
			}
		}
	}
}

// The login link "hcc control serve" prints is the first thing a person
// opens, so the page it hands them has to be the front page. The session
// bootstrap once dropped everyone on the agent list, from before there was a
// front page at all.
func mustReadWeb(t *testing.T, name string) string {
	t.Helper()
	b, err := webFS.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestLoginLandsOnTheFrontPage(t *testing.T) {
	app, err := webFS.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	text := string(app)
	if !strings.Contains(text, `history.replaceState(null, "", "/#/")`) {
		t.Error("after the login link the page must land on the front page")
	}
	// The bare hash reaches home through router.js: the table's empty-part
	// branch there, and the app's binding of that entry to homePage here.
	// TestRouterDispatch drives the decision itself.
	if !regexp.MustCompile(`parts\[0\] === ""\)\s*return views\.home\(\)`).MatchString(mustReadWeb(t, "web/router.js")) {
		t.Error(`"#/" must route to the home page`)
	}
	if !strings.Contains(text, `home: () => homePage()`) {
		t.Error("the home entry must be the front page")
	}
}

// The agent page shows what a run may reach and may spend. The web UI must
// not re-read the explanation prose to get that, so the check carries it.
func TestCheckReportsWhatTheAgentMayReach(t *testing.T) {
	ts := newTestServer(t)
	const withNet = `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: fetcher}
spec:
  runtime: claude-code
  prompt: hi
  permissions:
    network:
      egress:
        - {host: api.example.com, ports: [443]}
        - {host: "*.files.example.com"}
      allowPrivateNetworks: true
  budget: {maxCostUSD: 2.5, maxTokens: 40000}
`
	var saved map[string]any
	if code := ts.do(http.MethodPut, "/api/harnesses", map[string]string{"yaml": withNet}, &saved); code != http.StatusOK {
		t.Fatalf("save: %d %v", code, saved)
	}
	var got struct {
		Check Check `json:"check"`
	}
	ts.do(http.MethodGet, "/api/harnesses/fetcher", nil, &got)
	c := got.Check
	if !c.Valid {
		t.Fatalf("harness refused: %v", c.Errors)
	}
	// What is reported is what the runner will enforce, defaults included: a
	// rule with no ports means 443, and a harness that names no budget still
	// has one. Showing the written text instead would promise more than the
	// sandbox gives.
	if len(c.Reach.Hosts) != 2 || c.Reach.Hosts[0].Host != "api.example.com" ||
		len(c.Reach.Hosts[0].Ports) != 1 || c.Reach.Hosts[0].Ports[0] != 443 ||
		c.Reach.Hosts[1].Host != "*.files.example.com" ||
		len(c.Reach.Hosts[1].Ports) != 1 || c.Reach.Hosts[1].Ports[0] != spec.DefaultEgressPort {
		t.Errorf("reach = %+v", c.Reach.Hosts)
	}
	if !c.Reach.Private {
		t.Error("allowPrivateNetworks is not reported")
	}
	if c.MaxCostUSD != 2.5 || c.MaxTokens != 40000 {
		t.Errorf("budget = %v %v", c.MaxCostUSD, c.MaxTokens)
	}

	// A harness that asks for no network gets none: no hosts, no private
	// names. The budget shows the default limit it is held to anyway.
	if code := ts.do(http.MethodPut, "/api/harnesses", map[string]string{"yaml": okHarness}, &saved); code != http.StatusOK {
		t.Fatalf("save plain: %d %v", code, saved)
	}
	var plain struct {
		Check Check `json:"check"`
	}
	ts.do(http.MethodGet, "/api/harnesses/hello", nil, &plain)
	if len(plain.Check.Reach.Hosts) != 0 || plain.Check.Reach.Private {
		t.Errorf("a harness with no network reports %+v", plain.Check.Reach)
	}
	if plain.Check.MaxCostUSD != spec.DefaultMaxCostUSD || plain.Check.MaxTokens != spec.DefaultMaxTokens {
		t.Errorf("a harness with no budget of its own reports %v %v, want the defaults",
			plain.Check.MaxCostUSD, plain.Check.MaxTokens)
	}
}

func TestLibrary(t *testing.T) {
	ts := newTestServer(t)
	var saved map[string]any
	if code := ts.do(http.MethodPut, "/api/harnesses", map[string]string{"yaml": okHarness}, &saved); code != http.StatusOK || saved["name"] != "hello" {
		t.Fatalf("save: %d %v", code, saved)
	}
	if fi, err := os.Stat(filepath.Join(ts.dir, "harnesses", "hello.yaml")); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600) {
		t.Errorf("saved file: %v %v", fi, err)
	}
	var bad map[string]any
	if code := ts.do(http.MethodPut, "/api/harnesses", map[string]string{"yaml": "kind: Nope"}, &bad); code != http.StatusBadRequest || bad["check"] == nil {
		t.Errorf("invalid harness saved: %d %v", code, bad)
	}
	// A broken file put there by hand is listed with its problem.
	_ = os.WriteFile(filepath.Join(ts.dir, "harnesses", "broken.yaml"), []byte("nope: ["), 0o600)
	var list []Entry
	ts.do(http.MethodGet, "/api/harnesses", nil, &list)
	if len(list) != 2 || list[0].Name != "broken" || list[0].Error == "" || list[1].Risk != "safe" || list[1].Description != "says hello" {
		t.Errorf("list = %+v", list)
	}
	var got struct {
		YAML  string `json:"yaml"`
		Check Check  `json:"check"`
	}
	ts.do(http.MethodGet, "/api/harnesses/hello", nil, &got)
	if got.YAML != okHarness || !got.Check.Valid || len(got.Check.Explain) == 0 {
		t.Errorf("get = %+v", got)
	}
	for _, name := range []string{"..%2Fcontrol", "Hello", "a_b"} {
		if code := ts.do(http.MethodGet, "/api/harnesses/"+name, nil, &map[string]any{}); code == http.StatusOK {
			t.Errorf("name %q accepted", name)
		}
	}
	if code := ts.do(http.MethodDelete, "/api/harnesses/hello", nil, &map[string]any{}); code != http.StatusOK {
		t.Errorf("delete: %d", code)
	}
	if code := ts.do(http.MethodDelete, "/api/harnesses/hello", nil, &map[string]any{}); code != http.StatusNotFound {
		t.Errorf("delete again: %d", code)
	}
}

// TestCheckSaysWhatToFix covers what a person in the web UI actually reads:
// the sentence about their own file comes first, and the library's own words
// follow on a second line for anyone reporting a bug.
func TestCheckSaysWhatToFix(t *testing.T) {
	ts := newTestServer(t)
	var c Check
	bad := strings.Replace(okHarness, "prompt: hi", "prompt: hi\n  model:\n    name: m\n    endpoint: https://a.example\n    contextWindow: 256k", 1)
	ts.do(http.MethodPost, "/api/check", map[string]string{"yaml": bad}, &c)
	if c.Valid || len(c.Errors) != 1 {
		t.Fatalf("check = %+v", c)
	}
	first, rest, _ := strings.Cut(c.Errors[0], "\n")
	if !strings.Contains(first, "contextWindow") || !strings.Contains(first, "must be a whole number") {
		t.Errorf("the UI is handed the library's words: %q", first)
	}
	if !strings.Contains(rest, "cannot construct") {
		t.Errorf("the library's own words were dropped: %q", c.Errors[0])
	}
}

func TestCheck(t *testing.T) {
	ts := newTestServer(t)
	var c Check
	ts.do(http.MethodPost, "/api/check", map[string]string{"yaml": okHarness}, &c)
	if !c.Valid || c.Name != "hello" || c.Risk != "safe" || c.Target != "local" {
		t.Errorf("check = %+v", c)
	}
	ts.do(http.MethodPost, "/api/check", map[string]string{"yaml": strings.Replace(okHarness, "prompt: hi", "prompt: hi\n  bogus: 1", 1)}, &c)
	if c.Valid || len(c.Errors) == 0 {
		t.Errorf("unknown field accepted: %+v", c)
	}
	var e map[string]any
	if code := ts.do(http.MethodPost, "/api/check", map[string]any{"yaml": okHarness, "extra": 1}, &e); code != http.StatusBadRequest {
		t.Errorf("unknown request field: %d", code)
	}
}

// The agent page names the model before there is a run to report one, so the
// check carries the model the harness itself names - and carries none when it
// names none.
func TestCheckCarriesTheModelName(t *testing.T) {
	ts := newTestServer(t)
	var c Check
	withModel := strings.Replace(okHarness, "prompt: hi",
		"prompt: hi\n  model:\n    name: ddalcu/Qwen4-35B-A3B\n    endpoint: http://mac.home:11234\n"+
			"  permissions:\n    network:\n      egress:\n        - host: mac.home\n          ports: [11234]", 1)
	ts.do(http.MethodPost, "/api/check", map[string]string{"yaml": withModel}, &c)
	if !c.Valid {
		t.Fatalf("check = %+v", c)
	}
	if c.Model != "ddalcu/Qwen4-35B-A3B" {
		t.Errorf("the check does not carry the model name: %q", c.Model)
	}
	var none Check
	ts.do(http.MethodPost, "/api/check", map[string]string{"yaml": okHarness}, &none)
	if none.Model != "" {
		t.Errorf("an agent that names no model carries one: %q", none.Model)
	}
}

func TestConfig(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "control.yaml")
	c, err := LoadConfig(p)
	if err != nil || len(c.Runners) != 0 {
		t.Fatalf("missing file: %+v, %v", c, err)
	}
	bad := []Config{
		{Runners: []RunnerRef{{Name: "a"}}},
		{Runners: []RunnerRef{{Name: "a", SSH: "h", Socket: "/s"}}},
		{Runners: []RunnerRef{{Name: "a", SSH: "-oProxyCommand=x"}}},
		{Runners: []RunnerRef{{Name: "a", Socket: "rel/sock"}}},
		{Runners: []RunnerRef{{Name: "a", SSH: "h"}, {Name: "a", SSH: "g"}}},
		{Runners: []RunnerRef{{Name: "A", SSH: "h"}}},
		{Runners: []RunnerRef{{Name: "a", SSH: "h", RemoteSocket: "/x;rm"}}},
	}
	for _, b := range bad {
		if err := SaveConfig(p, &b); err == nil {
			t.Errorf("saved %+v", b)
		}
	}
	good := &Config{Runners: []RunnerRef{{Name: "dev", SSH: "hcc-dev"}}}
	if runtime.GOOS != "windows" { // runners are Unix; from Windows they are reached over ssh
		good.Runners = append(good.Runners, RunnerRef{Name: "local", Socket: "/run/hcc/runner.sock"})
	}
	if err := SaveConfig(p, good); err != nil {
		t.Fatal(err)
	}
	c, err = LoadConfig(p)
	if err != nil || len(c.Runners) != len(good.Runners) || c.Runners[0].SSH != "hcc-dev" {
		t.Errorf("reloaded %+v, %v", c, err)
	}
	_ = os.WriteFile(p, []byte("runners: []\nextra: 1\n"), 0o600)
	if _, err := LoadConfig(p); err == nil {
		t.Error("unknown field accepted")
	}
}

func TestListenLoopbackOnly(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:0", "192.168.1.5:0", "localhost:0", ":0"} {
		if l, err := ListenLoopback(addr); err == nil {
			_ = l.Close()
			t.Errorf("%s accepted", addr)
		}
	}
	l, err := ListenLoopback("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
}

// --- against a real runner daemon ---

type uiProvider struct{}

func (uiProvider) Name() string { return "test" }

func (uiProvider) Run(ctx context.Context, s sandbox.Spec, console io.Writer) (sandbox.Result, error) {
	_, _ = io.WriteString(console, "hello \x1b]0;pwned\x07\u202e\n")
	if s.MemoryMiB == 256 {
		<-ctx.Done()
		return sandbox.Result{Outcome: sandbox.OutcomeKilled}, nil
	}
	if s.Collect != nil {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		_ = tw.WriteHeader(&tar.Header{Name: "out.txt", Typeflag: tar.TypeReg, Size: 2, Mode: 0o644})
		_, _ = tw.Write([]byte("ok"))
		_ = tw.Close()
		if err := s.Collect(&buf); err != nil {
			return sandbox.Result{}, err
		}
	}
	return sandbox.Result{Outcome: sandbox.OutcomeExited}, nil
}

func startRunner(t *testing.T) string {
	t.Helper()
	return startRunnerTuned(t, func(c runner.Config) runner.Config { return c })
}

// startRunnerTuned starts a runner daemon the plain way and then hands its
// configuration to tune, so a test can give one runner a catalog, a mirror
// or nothing at all without restating the rest. It returns the socket.
func startRunnerTuned(t *testing.T, tune func(runner.Config) runner.Config) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Unix sockets")
	}
	dir, err := os.MkdirTemp("/tmp", "hcc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "r.sock")
	startRunnerDaemon(t, dir, sock, tune)
	return sock
}

// startRunnerOn starts a runner daemon on a socket path the test chose,
// so a test can register the runner before its daemon exists: an
// unreachable runner that comes back later.
func startRunnerOn(t *testing.T, sock string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Unix sockets")
	}
	dir, err := os.MkdirTemp("/tmp", "hcc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	startRunnerDaemon(t, dir, sock, func(c runner.Config) runner.Config { return c })
}

// startRunnerDaemon runs the daemon itself: state, the empty credential
// store of the user's, as on the Mac, and the server on the socket.
func startRunnerDaemon(t *testing.T, dir, sock string, tune func(runner.Config) runner.Config) {
	t.Helper()
	log := slog.New(slog.DiscardHandler)
	state := filepath.Join(dir, "state")
	cfg := tune(runner.Config{Provider: uiProvider{}, Images: []string{"base", "claude-code"}, MaxConcurrent: 2,
		Console: runnerd.ConsoleFunc(state, log), Results: runnerd.ResultsFunc(state)})
	r, err := runner.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	l, err := runnerd.Listen(sock, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	store := filepath.Join(dir, "credentials.yaml")
	if err := os.WriteFile(store, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := runnerd.NewServer(r, state, log)
	srv.EnableCredentials(store)
	go func() { _ = srv.Serve(ctx, l); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

// A target that pins a local runner reaches that runner and only that one:
// the same document on another local runner is refused with the plain
// words, and the pinned runner starts it under the plain "local" target.
func TestPinnedLocalTargetReachesItsRunner(t *testing.T) {
	ts := newTestServer(t)
	p1 := startSessionRunner(t)
	p2 := startSessionRunner(t)
	var ref map[string]any
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "p1", Socket: p1}, &ref); code != http.StatusCreated {
		t.Fatalf("add p1: %d %v", code, ref)
	}
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "p2", Socket: p2}, &ref); code != http.StatusCreated {
		t.Fatalf("add p2: %d %v", code, ref)
	}
	pinned := strings.Replace(okHarness, "prompt: hi", "prompt: hi\n  target: local:p2", 1)
	var started map[string]string
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "p2", YAML: pinned, Confirmed: true}, &started); code != http.StatusCreated {
		t.Fatalf("the pinned run did not reach p2: %d %v", code, started)
	}
	ts.do(http.MethodPost, "/api/runners/p2/jobs/"+started["id"]+"/cancel", nil, nil)
	var out map[string]any
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "p1", YAML: pinned, Confirmed: true}, &out); code != http.StatusBadRequest ||
		!strings.Contains(out["error"].(string), "pinned to the local runner") {
		t.Errorf("the pinned run reached p1: %d %v", code, out)
	}
	// A schedule of the same agent lands on the runner it was pinned to,
	// and never on another local runner: the schedule lives on that
	// runner, so it cannot wander to a second one later.
	triggered := strings.Replace(pinned, "target: local:p2", "target: local:p2\n  trigger: {schedule: '0 2 * * *'}", 1)
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "p1", YAML: triggered, Confirmed: true}, &out); code != http.StatusBadRequest ||
		!strings.Contains(out["error"].(string), "pinned to the local runner") {
		t.Errorf("the pinned schedule reached p1: %d %v", code, out)
	}
	var sched map[string]string
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "p2", YAML: triggered, Confirmed: true}, &sched); code != http.StatusCreated || sched["schedule"] == "" {
		t.Errorf("the pinned schedule did not land on p2: %d %v", code, sched)
	}
}

// pinnedMember is a library agent under the supervisor "boss", on the target
// it is given ("" leaves the target at its default).
func pinnedMember(target string) string {
	line := ""
	if target != "" {
		line = "  target: " + target + "\n"
	}
	return "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: mem, description: a member}\nspec:\n  runtime: claude-code\n  prompt: hi\n" +
		"  model: {name: m, endpoint: 'https://api.anthropic.com'}\n  permissions: {network: {egress: [{host: api.anthropic.com}]}}\n  supervisor: boss\n" + line
}

// pinnedBoss is the supervisor "boss" that watches its members, pinned to the
// local runner p1.
func pinnedBoss() string {
	return "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: boss, description: the boss}\nspec:\n  runtime: claude-code\n  prompt: hi\n" +
		"  model: {name: m, endpoint: 'https://api.anthropic.com'}\n  permissions: {network: {egress: [{host: api.anthropic.com}]}}\n  session: {idleTimeout: 5m}\n  target: local:p1\n  supervise: {maxStarts: 2}\n"
}

// A supervisor whose member is pinned to another local runner is refused at
// save and at run with the plain words; a member pinned to the supervisor's
// own runner carries the plain "local" in the bundle.
func TestSupervisorPins(t *testing.T) {
	ts := newTestServer(t)
	p1 := startRunner(t)
	p2 := startRunner(t)
	var ref map[string]any
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "p1", Socket: p1}, &ref); code != http.StatusCreated {
		t.Fatalf("add p1: %d", code)
	}
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "p2", Socket: p2}, &ref); code != http.StatusCreated {
		t.Fatalf("add p2: %d", code)
	}
	member := pinnedMember
	put := func(yaml string) (int, map[string]any) {
		var out map[string]any
		code := ts.do(http.MethodPut, "/api/harnesses", map[string]any{"yaml": yaml}, &out)
		return code, out
	}

	// Save refuses a member pinned elsewhere.
	if code := ts.do(http.MethodPut, "/api/harnesses", map[string]any{"yaml": member("local:p2")}, &ref); code != http.StatusOK {
		t.Fatalf("save member: %d", code)
	}
	code, out := put(pinnedBoss())
	if code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "member mem is pinned to p2, but this supervisor runs on p1") {
		t.Errorf("save did not refuse the mismatched pins: %d %v", code, out)
	}

	// The same pin saves, and the member's document in the bundle carries
	// the plain "local".
	if code, _ = put(member("local:p1")); code != http.StatusOK {
		t.Fatalf("save member on p1: %d", code)
	}
	if code, _ = put(pinnedBoss()); code != http.StatusOK {
		t.Fatalf("save boss on p1: %d", code)
	}
	bundled := ts.s.memberDoc(member("local:p1"))
	if !strings.Contains(bundled, "target: local\n") || strings.Contains(bundled, "local:p1") {
		t.Errorf("the bundle's member does not carry the plain local:\n%s", bundled)
	}

	// A member re-pinned after the save is refused at run, not silently
	// left out of the bundle.
	if code, _ = put(member("local:p2")); code != http.StatusOK {
		t.Fatalf("re-pin member: %d", code)
	}
	var refused map[string]any
	if c := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "p1", YAML: pinnedBoss(), Confirmed: true}, &refused); c != http.StatusBadRequest ||
		!strings.Contains(fmt.Sprint(refused["error"]), "member mem is pinned to p2, but this supervisor runs on p1") {
		t.Errorf("run did not refuse the re-pinned member: %d %v", c, refused)
	}
}

// A supervisor pinned to a local runner travels with the agents pinned to the
// same one. The pin is settled where the runner is known and the document the
// runner receives carries the plain "local", so the member selection has to
// see the pin and not the unwound target: dropping the member would start a
// different run than the one the person confirmed.
func TestPinnedSupervisorKeepsItsPinnedMember(t *testing.T) {
	ts := newTestServer(t)
	sock, r := startSessionRunnerJob(t)
	var ref map[string]any
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "p1", Socket: sock}, &ref); code != http.StatusCreated {
		t.Fatalf("add runner: %d", code)
	}
	for _, doc := range []string{pinnedMember("local:p1"), pinnedBoss()} {
		if code := ts.do(http.MethodPut, "/api/harnesses", saveBody{YAML: doc}, &ref); code != http.StatusOK {
			t.Fatalf("save: %d %v", code, ref)
		}
	}
	shown := []string{"mem"}
	var started map[string]string
	if code := ts.do(http.MethodPost, "/api/runs",
		runRequest{Runner: "p1", YAML: pinnedBoss(), Confirmed: true, Supervises: &shown}, &started); code != http.StatusCreated {
		t.Fatalf("run: %d %v", code, started)
	}
	if got := strings.Join(r.Supervised(started["id"]), ","); got != "mem" {
		t.Errorf("the supervisor job holds %q, want the member pinned to the same runner", got)
	}
}

func TestRunThroughTheUI(t *testing.T) {
	ts := newTestServer(t)
	sock := startRunner(t)
	var ref map[string]any
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "local", Socket: sock}, &ref); code != http.StatusCreated {
		t.Fatalf("add runner: %d %v", code, ref)
	}
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "local", Socket: sock}, &ref); code != http.StatusConflict {
		t.Errorf("duplicate runner: %d", code)
	}
	var runners []RunnerView
	ts.do(http.MethodGet, "/api/runners", nil, &runners)
	if len(runners) != 1 || runners[0].Status == nil || runners[0].Status.Target != "local" {
		t.Fatalf("runners = %+v", runners)
	}

	var out map[string]any
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "local", YAML: okHarness}, &out); code != http.StatusBadRequest {
		t.Errorf("unconfirmed run: %d %v", code, out)
	}
	other := strings.Replace(okHarness, "prompt: hi", "prompt: hi\n  target: server:elsewhere", 1)
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "local", YAML: other, Confirmed: true}, &out); code != http.StatusBadRequest ||
		!strings.Contains(out["error"].(string), "meant for") {
		t.Errorf("target mismatch: %d %v", code, out)
	}
	var started map[string]string
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "local", YAML: okHarness, Confirmed: true}, &started); code != http.StatusCreated {
		t.Fatalf("run: %d %v", code, started)
	}
	id := started["id"]
	jobPath := "/api/runners/local/jobs/" + id
	var j JobView
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ts.do(http.MethodGet, jobPath, nil, &j)
		if j.State.Terminal() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if j.State != runner.StateSucceeded || j.Results == nil || j.Results.Files != 1 {
		t.Fatalf("job = %+v", j)
	}
	var list struct {
		Jobs   []JobView         `json:"jobs"`
		Errors map[string]string `json:"errors"`
	}
	ts.do(http.MethodGet, "/api/jobs", nil, &list)
	if len(list.Jobs) != 1 || list.Jobs[0].Runner != "local" || len(list.Errors) != 0 {
		t.Errorf("jobs = %+v", list)
	}
	// The prompt travels with the single job, not with the lists: a prompt
	// can be 256 KB and every open page polls the lists every second.
	var rawList struct {
		Jobs []map[string]any `json:"jobs"`
	}
	ts.do(http.MethodGet, "/api/jobs", nil, &rawList)
	if len(rawList.Jobs) != 1 {
		t.Fatalf("jobs = %+v", rawList)
	}
	if _, ok := rawList.Jobs[0]["prompt"]; ok {
		t.Errorf("the job list wears a prompt: %v", rawList.Jobs[0])
	}
	var rawOne map[string]any
	ts.do(http.MethodGet, jobPath, nil, &rawOne)
	if rawOne["prompt"] != "hi" {
		t.Errorf("the single job wears prompt = %v, want %q", rawOne["prompt"], "hi")
	}
	var console map[string]string
	ts.do(http.MethodGet, jobPath+"/console", nil, &console)
	if strings.ContainsAny(console["text"], "\x1b\x07\u202e") || !strings.Contains(console["text"], `^[]0;pwned^G\u202e`) {
		t.Errorf("console not neutralized: %q", console["text"])
	}
	var ticket map[string]string
	ts.do(http.MethodPost, jobPath+"/download", map[string]string{}, &ticket)
	if !strings.HasPrefix(ticket["url"], "/download/") {
		t.Fatalf("ticket = %v", ticket)
	}
	anon := &testServer{t: t, s: ts.s}
	rec := anon.raw(http.MethodGet, ticket["url"], "", nil) // a link carries no session
	if again := anon.raw(http.MethodGet, ticket["url"], "", nil); again.Code != http.StatusNotFound {
		t.Errorf("a ticket worked twice: %d", again.Code)
	}
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/octet-stream" ||
		!strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Errorf("results download: %d %v", rec.Code, rec.Header())
	}
	if h, err := tar.NewReader(rec.Body).Next(); err != nil || h.Name != "out.txt" {
		t.Errorf("archive: %+v %v", h, err)
	}

	// Kill switch on every runner, then resume.
	var killed []RunnerView
	ts.do(http.MethodPost, "/api/kill", map[string]string{}, &killed)
	if len(killed) != 1 || killed[0].Error != "" {
		t.Errorf("kill all = %+v", killed)
	}
	ts.do(http.MethodGet, "/api/runners", nil, &runners)
	if !runners[0].Status.Killed {
		t.Error("runner not stopped")
	}
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "local", YAML: okHarness, Confirmed: true}, &out); code == http.StatusCreated {
		t.Error("started a job while the kill switch was engaged")
	}
	ts.do(http.MethodPost, "/api/runners/local/resume", map[string]string{}, &out)
	ts.do(http.MethodGet, "/api/runners", nil, &runners)
	if runners[0].Status.Killed {
		t.Error("not resumed")
	}
	if code := ts.do(http.MethodDelete, "/api/runners/local", nil, &out); code != http.StatusOK {
		t.Errorf("remove runner: %d", code)
	}
}

func TestRunnerOneByOne(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix sockets")
	}
	ts := newTestServer(t)
	sock := startRunner(t)
	var out map[string]any
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "up", Socket: sock}, &out)
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "down", Socket: "/nonexistent/hcc.sock"}, &out)

	var list []RunnerView
	if code := ts.do(http.MethodGet, "/api/runners?status=false", nil, &list); code != http.StatusOK ||
		len(list) != 2 || list[0].Name != "up" || list[0].Status != nil || list[1].Error != "" {
		t.Errorf("list only: %d %+v", code, list)
	}
	// The quick list knows of an update that is going on: a page opened
	// during one offered it again, and the refusal read as a failed update.
	ts.s.installs.mu.Lock()
	ts.s.installs.states["down"] = &runnerInstallState{Running: true, Log: []string{"== image"}}
	ts.s.installs.mu.Unlock()
	list = nil
	if ts.do(http.MethodGet, "/api/runners?status=false", nil, &list); len(list) != 2 || list[0].Installing != nil || list[1].Installing == nil || list[1].Installing.Step != "== image" {
		t.Errorf("list during an update: %+v", list)
	}
	ts.s.installs.mu.Lock()
	delete(ts.s.installs.states, "down")
	ts.s.installs.mu.Unlock()
	var up, down RunnerView
	if code := ts.do(http.MethodGet, "/api/runners/up", nil, &up); code != http.StatusOK || up.Status == nil || up.Status.Target != "local" || up.Error != "" {
		t.Errorf("up: %d %+v", code, up)
	}
	if code := ts.do(http.MethodGet, "/api/runners/down", nil, &down); code != http.StatusOK || down.Status != nil || down.Error == "" {
		t.Errorf("down: %d %+v", code, down)
	}
	if code := ts.do(http.MethodGet, "/api/runners/nope", nil, &out); code != http.StatusNotFound {
		t.Errorf("unknown runner: %d", code)
	}
	if code := ts.do(http.MethodGet, "/api/runners", nil, &list); code != http.StatusOK || len(list) != 2 || list[0].Status == nil || list[1].Error == "" {
		t.Errorf("all with status: %d %+v", code, list)
	}
}

// TestRunnerKeepsLastContactInMemory checks the Control Center's memory of
// when a runner last answered: a runner that answered and then stopped
// answering still reports its last time, and a runner never heard from
// reports none. The memory is in memory only, so the test reaches it the
// way the list does: point the runner at a socket that is not there.
func TestRunnerKeepsLastContactInMemory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix sockets")
	}
	ts := newTestServer(t)
	sock := startRunner(t)
	var out map[string]any
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "up", Socket: sock}, &out)
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "never", Socket: "/nonexistent/hcc.sock"}, &out)

	var list []RunnerView
	if code := ts.do(http.MethodGet, "/api/runners", nil, &list); code != http.StatusOK || len(list) != 2 ||
		list[0].Status == nil || list[0].LastContact == nil {
		t.Fatalf("first list: %d %+v", code, list)
	}
	// "up" stops answering: its socket is replaced by one that is not there.
	if code := ts.do(http.MethodPut, "/api/runners/up", RunnerRef{Name: "up", Socket: "/nonexistent/hcc.sock"}, &out); code != http.StatusOK {
		t.Fatalf("edit: %d %v", code, out)
	}
	// A fresh slice: decoding into the first one would leave the pointers
	// the omitted fields carried, and the test would read the first list.
	var after []RunnerView
	if code := ts.do(http.MethodGet, "/api/runners", nil, &after); code != http.StatusOK || len(after) != 2 {
		t.Fatalf("second list: %d %+v", code, after)
	}
	var up, never RunnerView
	for i := range after {
		if after[i].Name == "up" {
			up = after[i]
		} else {
			never = after[i]
		}
	}
	if up.Status != nil || up.Error == "" {
		t.Errorf("up should not answer now: %+v", up)
	}
	if up.LastContact == nil {
		t.Errorf("a runner that answered then failed lost its last contact: %+v", up)
	}
	if never.LastContact != nil {
		t.Errorf("a runner never seen reports a last contact: %+v", never)
	}
}

func TestEditRunner(t *testing.T) {
	ts := newTestServer(t)
	dir := t.TempDir()
	sock := func(name string) string { return filepath.Join(dir, name) } // absolute on every OS
	var out map[string]any
	for _, ref := range []RunnerRef{{Name: "a", SSH: "host-a"}, {Name: "b", SSH: "host-b", RemoteSocket: "/run/hcc/other.sock"}, {Name: "c", Socket: sock("c.sock")}} {
		if code := ts.do(http.MethodPost, "/api/runners", ref, &out); code != http.StatusCreated {
			t.Fatalf("add %s: %d %v", ref.Name, code, out)
		}
	}
	// Rename and change how it is reached; its place in the list stays.
	if code := ts.do(http.MethodPut, "/api/runners/b", RunnerRef{Name: "b2", Socket: sock("b.sock")}, &out); code != http.StatusOK {
		t.Fatalf("edit: %d %v", code, out)
	}
	cfg, err := LoadConfig(ts.s.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	want := []RunnerRef{{Name: "a", SSH: "host-a"}, {Name: "b2", Socket: sock("b.sock")}, {Name: "c", Socket: sock("c.sock")}}
	if !slices.Equal(cfg.Runners, want) {
		t.Errorf("saved runners = %+v, want %+v", cfg.Runners, want)
	}
	for _, tc := range []struct {
		path string
		ref  RunnerRef
		code int
	}{
		{"/api/runners/a", RunnerRef{Name: "c", SSH: "host-a"}, http.StatusConflict},                 // takes another's name
		{"/api/runners/nope", RunnerRef{Name: "nope", SSH: "x"}, http.StatusNotFound},                // no such runner
		{"/api/runners/a", RunnerRef{Name: "a", SSH: "x", Socket: sock("y")}, http.StatusBadRequest}, // both ways
		{"/api/runners/a", RunnerRef{Name: "A!", SSH: "x"}, http.StatusBadRequest},                   // bad name
		{"/api/runners/a", RunnerRef{Name: "a", SSH: "-oProxyCommand=x"}, http.StatusBadRequest},
	} {
		if code := ts.do(http.MethodPut, tc.path, tc.ref, &out); code != tc.code {
			t.Errorf("PUT %s %+v: %d, want %d (%v)", tc.path, tc.ref, code, tc.code, out)
		}
	}
	if cfg2, _ := LoadConfig(ts.s.cfgPath); !slices.Equal(cfg2.Runners, want) {
		t.Errorf("a refused edit changed the config: %+v", cfg2.Runners)
	}
}

func TestUnreachableRunnerIsReported(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix sockets")
	}
	ts := newTestServer(t)
	var ref map[string]any
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "gone", Socket: "/nonexistent/hcc.sock"}, &ref)
	var list struct {
		Errors map[string]string `json:"errors"`
	}
	ts.do(http.MethodGet, "/api/jobs", nil, &list)
	if list.Errors["gone"] == "" {
		t.Errorf("errors = %v", list.Errors)
	}
	var killed []RunnerView
	ts.do(http.MethodPost, "/api/kill", map[string]string{}, &killed)
	if len(killed) != 1 || killed[0].Error == "" {
		t.Errorf("an unreachable runner must be reported by the kill switch: %+v", killed)
	}
}

// The whole server over a real loopback listener.
func TestServeOverLoopback(t *testing.T) {
	dir := t.TempDir()
	cfg, lib := ConfigPaths(dir)
	s, err := NewServer(cfg, lib, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	endLogs(t, s)
	l, err := ListenLoopback("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, l) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	}()
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(s.LoginURL(l))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.Request.URL.Path != "/" || resp.StatusCode != http.StatusOK || resp.Request.URL.RawQuery != "" {
		t.Errorf("after login: %d %s", resp.StatusCode, resp.Request.URL)
	}
	session := strings.TrimPrefix(resp.Request.Response.Header.Get("Location"), "/#session=")
	req, _ := http.NewRequest(http.MethodGet, "http://"+l.Addr().String()+"/api/jobs", nil)
	req.Header.Set(sessionHeader, session)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("api after login: %d", resp.StatusCode)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	resp, err = client.Get("http://localhost:" + port + "/")
	if err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("localhost Host: %d", resp.StatusCode)
		}
	}
}

func TestSchedulesThroughTheUI(t *testing.T) {
	ts := newTestServer(t)
	sock := startRunner(t)
	var out map[string]any
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "local", Socket: sock}, &out)
	doc := okHarness + "  trigger: {schedule: '0 4 * * *'}\n"
	var c Check
	ts.do(http.MethodPost, "/api/check", map[string]string{"yaml": doc}, &c)
	// A schedule alone is low: it runs unattended, but it can reach
	// nothing else (ADR-0028).
	if c.Trigger != "schedule" || c.Risk != "low" {
		t.Errorf("check = %+v", c)
	}
	var added map[string]string
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "local", YAML: doc, Confirmed: true}, &added); code != http.StatusCreated || added["schedule"] == "" {
		t.Fatalf("schedule: %d %v", code, added)
	}
	var list struct {
		Schedules []ScheduleView    `json:"schedules"`
		Errors    map[string]string `json:"errors"`
	}
	ts.do(http.MethodGet, "/api/schedules", nil, &list)
	if len(list.Schedules) != 1 || list.Schedules[0].Runner != "local" || list.Schedules[0].Cron != "0 4 * * *" || list.Schedules[0].Document != nil {
		t.Fatalf("schedules = %+v", list)
	}
	path := "/api/runners/local/schedules/" + added["schedule"]
	if code := ts.do(http.MethodPost, path+"/pause", map[string]string{}, &out); code != http.StatusOK {
		t.Errorf("pause: %d %v", code, out)
	}
	if code := ts.do(http.MethodPost, path+"/explode", map[string]string{}, &out); code != http.StatusNotFound {
		t.Errorf("unknown action: %d", code)
	}
	ts.do(http.MethodGet, "/api/schedules", nil, &list)
	if list.Schedules[0].State != runner.SchedulePaused {
		t.Errorf("after pause: %+v", list.Schedules[0])
	}
	if code := ts.do(http.MethodDelete, path, nil, &out); code != http.StatusOK {
		t.Errorf("delete: %d %v", code, out)
	}
	ts.do(http.MethodGet, "/api/schedules", nil, &list)
	if len(list.Schedules) != 0 {
		t.Errorf("after delete: %+v", list.Schedules)
	}
}

// Stop all, then Resume all: every runner accepts jobs again, the
// schedules Stop all paused come back, and a hand pause stays paused.
func TestResumeAllThroughTheUI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix sockets")
	}
	ts := newTestServer(t)
	var out map[string]any
	for _, name := range []string{"one", "two", "three"} {
		sock := startRunner(t)
		if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: name, Socket: sock}, &out); code != http.StatusCreated && code != http.StatusOK {
			t.Fatalf("add runner %s: %d", name, code)
		}
	}
	add := func(runner, cron string) string {
		t.Helper()
		var added map[string]string
		doc := okHarness + "  trigger: {schedule: '" + cron + "'}\n"
		if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: runner, YAML: doc, Confirmed: true}, &added); code != http.StatusCreated || added["schedule"] == "" {
			t.Fatalf("schedule on %s: %d %v", runner, code, added)
		}
		return added["schedule"]
	}
	s1 := add("one", "0 4 * * *")
	s2 := add("one", "0 5 * * *")
	s3 := add("two", "0 6 * * *")
	if code := ts.do(http.MethodPost, "/api/runners/one/schedules/"+s2+"/pause", map[string]string{}, &out); code != http.StatusOK {
		t.Fatalf("hand pause: %d", code)
	}
	// byID decodes into a fresh struct every call: the response order
	// varies (runners answer in parallel) and omitempty fields absent
	// from one answer would otherwise carry the previous one's values.
	byID := func(id string) ScheduleView {
		t.Helper()
		var list struct {
			Schedules []ScheduleView    `json:"schedules"`
			Errors    map[string]string `json:"errors"`
		}
		ts.do(http.MethodGet, "/api/schedules", nil, &list)
		for _, sc := range list.Schedules {
			if sc.ID == id {
				return sc
			}
		}
		t.Fatalf("schedule %s missing: %+v", id, list)
		return ScheduleView{}
	}
	// Stop all: every runner refuses, and the schedules it paused say so.
	var killed []RunnerView
	ts.do(http.MethodPost, "/api/kill", map[string]string{}, &killed)
	if len(killed) != 3 {
		t.Fatalf("kill all = %+v", killed)
	}
	for _, v := range killed {
		if v.Error != "" {
			t.Errorf("kill %s: %s", v.Name, v.Error)
		}
	}
	if sc := byID(s1); sc.State != runner.SchedulePaused || sc.PausedBy != runner.PausedByStopAll {
		t.Errorf("after kill: %+v", sc)
	}
	if sc := byID(s2); sc.State != runner.SchedulePaused || sc.PausedBy != "" {
		t.Errorf("after kill, the hand pause: %+v", sc)
	}
	// Resume all: the runners and the marked schedules come back in one
	// click; the hand pause waits for a person.
	var resumed []resumeAllView
	if code := ts.do(http.MethodPost, "/api/resume", nil, &resumed); code != http.StatusOK {
		t.Fatalf("resume all: %d %v", code, resumed)
	}
	counts := map[string]int{}
	for _, v := range resumed {
		if v.Error != "" {
			t.Errorf("resume %s: %s", v.Runner, v.Error)
		}
		counts[v.Runner] = v.Schedules
	}
	if counts["one"] != 1 || counts["two"] != 1 || counts["three"] != 0 {
		t.Errorf("resumed schedule counts = %+v", counts)
	}
	var runners []RunnerView
	ts.do(http.MethodGet, "/api/runners", nil, &runners)
	for _, v := range runners {
		if v.Status == nil || v.Status.Killed {
			t.Errorf("runner %s still stopped: %+v", v.Name, v.Status)
		}
	}
	for _, id := range []string{s1, s3} {
		if sc := byID(id); sc.State != runner.ScheduleActive || sc.PausedBy != "" {
			t.Errorf("after resume: %+v", sc)
		}
	}
	if sc := byID(s2); sc.State != runner.SchedulePaused || sc.PausedBy != "" {
		t.Errorf("Resume all touched a hand pause: %+v", sc)
	}
	// With the schedules checkbox off, the runners come back and the
	// marked schedules stay paused, ready for the next Resume all.
	ts.do(http.MethodPost, "/api/kill", map[string]string{}, &killed)
	if code := ts.do(http.MethodPost, "/api/resume?schedules=false", nil, &resumed); code != http.StatusOK {
		t.Fatalf("resume runners only: %d", code)
	}
	for _, v := range resumed {
		if v.Error != "" || v.Schedules != 0 {
			t.Errorf("resume %s: %+v", v.Runner, v)
		}
	}
	if sc := byID(s1); sc.State != runner.SchedulePaused || sc.PausedBy != runner.PausedByStopAll {
		t.Errorf("schedules=false resumed a schedule: %+v", sc)
	}
}

// A runner Resume-all could not reach accepts jobs the next time the
// Control Center talks to it: "they resume when they answer".
func TestResumeAllUnreachableResumesOnContact(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix sockets")
	}
	ts := newTestServer(t)
	// A short path: unix socket paths are limited, and t.TempDir's is not.
	dir, err := os.MkdirTemp("/tmp", "hcc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "late.sock")
	var out map[string]any
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "late", Socket: sock}, &out); code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("add runner: %d", code)
	}
	var killed []RunnerView
	ts.do(http.MethodPost, "/api/kill", map[string]string{}, &killed)
	if len(killed) != 1 || killed[0].Error == "" {
		t.Fatalf("kill all = %+v", killed)
	}
	var resumed []resumeAllView
	ts.do(http.MethodPost, "/api/resume", nil, &resumed)
	if len(resumed) != 1 || resumed[0].Error == "" {
		t.Fatalf("resume all = %+v", resumed)
	}
	ts.s.pendingMu.Lock()
	withSchedules, listed := ts.s.pendingResume["late"]
	ts.s.pendingMu.Unlock()
	if !listed || !withSchedules {
		t.Fatalf("late not remembered as pending: %v", ts.s.pendingResume)
	}
	// The daemon comes up on the socket the Control Center already knows.
	startRunnerOn(t, sock)
	var runners []RunnerView
	ts.do(http.MethodGet, "/api/runners", nil, &runners)
	if len(runners) != 1 || runners[0].Error != "" || runners[0].Status == nil {
		t.Fatalf("late after it answered: %+v", runners)
	}
	ts.s.pendingMu.Lock()
	_, still := ts.s.pendingResume["late"]
	ts.s.pendingMu.Unlock()
	if still {
		t.Error("a pending resume stayed pending after the runner answered")
	}
}

// A killed runner's refusal reaches the person as the sentence that says
// where accepting jobs again happens, never as runner jargon.
func TestKilledRunnerRefusalsSayWhereToResume(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix sockets")
	}
	ts := newTestServer(t)
	sock := startRunner(t)
	var out map[string]any
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "local", Socket: sock}, &out)
	var added map[string]string
	doc := okHarness + "  trigger: {schedule: '0 4 * * *'}\n"
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "local", YAML: doc, Confirmed: true}, &added); code != http.StatusCreated {
		t.Fatalf("schedule: %d %v", code, added)
	}
	var killed []RunnerView
	ts.do(http.MethodPost, "/api/kill", map[string]string{}, &killed)
	var body map[string]string
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "local", YAML: okHarness, Confirmed: true}, &body); code != http.StatusBadGateway ||
		!strings.Contains(body["error"], "accept jobs again on the Runners page") {
		t.Errorf("run while killed: %d %v", code, body)
	}
	path := "/api/runners/local/schedules/" + added["schedule"] + "/resume"
	if code := ts.do(http.MethodPost, path, map[string]string{}, &body); code != http.StatusBadGateway ||
		!strings.Contains(body["error"], "accept jobs again on the Runners page") {
		t.Errorf("schedule resume while killed: %d %v", code, body)
	}
}

func TestApprovalsThroughTheUI(t *testing.T) {
	ts := newTestServer(t)
	sock := startRunner(t)
	var out map[string]any
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "local", Socket: sock}, &out)
	var list struct {
		Approvals []ApprovalView    `json:"approvals"`
		Errors    map[string]string `json:"errors"`
	}
	ts.do(http.MethodGet, "/api/approvals", nil, &list)
	if len(list.Approvals) != 0 || len(list.Errors) != 0 {
		t.Errorf("approvals = %+v", list)
	}
	if code := ts.do(http.MethodPost, "/api/runners/local/approvals/apr-1", map[string]any{}, &out); code != http.StatusBadRequest {
		t.Errorf("decision without approve: %d", code)
	}
	if code := ts.do(http.MethodPost, "/api/runners/local/approvals/apr-1", map[string]any{"approve": true}, &out); code != http.StatusNotFound {
		t.Errorf("unknown approval: %d %v", code, out)
	}
}

// Browsers compile a pattern attribute with the "v" flag, where a literal
// "-" or "/" (and ( ) [ ] { } |) in a character class must be escaped;
// an invalid pattern is ignored, so the field is not checked at all.
func TestWebPatternsAreValidForBrowsers(t *testing.T) {
	attr := regexp.MustCompile(`pattern: "((?:[^"\\]|\\.)*)"`)
	entries, err := webFS.ReadDir("web")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".js") {
			continue
		}
		data, _ := webFS.ReadFile("web/" + e.Name())
		for _, m := range attr.FindAllSubmatch(data, -1) {
			var pat string
			if err := json.Unmarshal([]byte(`"`+string(m[1])+`"`), &pat); err != nil {
				t.Fatalf("%s: %s: %v", e.Name(), m[1], err)
			}
			n++
			if msg := vFlagClassProblem(pat); msg != "" {
				t.Errorf("%s: pattern %q: %s", e.Name(), pat, msg)
			}
		}
	}
	if n == 0 {
		t.Fatal("no patterns found")
	}
	for pat, ok := range map[string]bool{`[a-z0-9-]`: false, `[a-z0-9\-]`: true, `[a/b]`: false, `[a\/b]`: true, `a-b`: true} {
		if got := vFlagClassProblem(pat) == ""; got != ok {
			t.Errorf("vFlagClassProblem(%q) ok = %v, want %v", pat, got, ok)
		}
	}
}

// vFlagClassProblem says why a character class in pat is invalid with
// the v flag ("" if none): an unescaped literal hyphen, or a reserved
// character. Ranges (a-z) are fine.
func vFlagClassProblem(pat string) string {
	in := false
	var prev rune // the class's previous atom, 0 at its start
	rs := []rune(pat)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		if c == '\\' {
			i++
			prev = 'x'
			continue
		}
		if !in {
			if c == '[' {
				in, prev = true, 0
			}
			continue
		}
		switch {
		case c == ']':
			in = false
		case c == '-':
			if prev == 0 || i+1 >= len(rs) || rs[i+1] == ']' {
				return "unescaped literal '-' in a character class"
			}
			i++ // the range's end
			prev = 'x'
		case strings.ContainsRune("()[{}/|", c):
			return "unescaped " + strconv.QuoteRune(c) + " in a character class"
		default:
			prev = c
		}
	}
	return ""
}

// Saving never replaces another harness by accident: the editor says
// which harness it opened, and a different name that is taken is refused.
func TestSaveHarnessRefusesReplacingAnother(t *testing.T) {
	ts := newTestServer(t)
	put := func(body map[string]any) (int, map[string]any) {
		var out map[string]any
		return ts.do(http.MethodPut, "/api/harnesses", body, &out), out
	}
	if code, out := put(map[string]any{"yaml": okHarness, "replaces": ""}); code != http.StatusOK {
		t.Fatalf("new harness: %d %v", code, out)
	}
	// A new harness (or a copy) under a taken name.
	if code, out := put(map[string]any{"yaml": okHarness, "replaces": ""}); code != http.StatusConflict || out["exists"] != "hello" {
		t.Errorf("replaced another harness: %d %v", code, out)
	}
	if code, out := put(map[string]any{"yaml": okHarness, "replaces": "other"}); code != http.StatusConflict {
		t.Errorf("renamed onto another harness: %d %v", code, out)
	}
	// Saving the harness that was opened, or replacing after confirming.
	if code, out := put(map[string]any{"yaml": okHarness, "replaces": "hello"}); code != http.StatusOK {
		t.Errorf("saving the opened harness: %d %v", code, out)
	}
	// Callers that do not say (the API before replaces) still replace.
	if code, out := put(map[string]any{"yaml": okHarness}); code != http.StatusOK {
		t.Errorf("without replaces: %d %v", code, out)
	}
	// An invalid harness is still reported as invalid, not as a conflict.
	if code, _ := put(map[string]any{"yaml": "kind: Nope", "replaces": ""}); code != http.StatusBadRequest {
		t.Errorf("invalid harness: %d", code)
	}
}

// --- live sessions (ADR-0022) ---

const sessionHarness = `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: live}
spec:
  runtime: claude-code
  prompt: hi
  sandbox: {memoryMiB: 256}
  model: {name: m, endpoint: 'https://api.anthropic.com'}
  permissions: {network: {egress: [{host: api.anthropic.com}]}}
  session: {idleTimeout: 5m}
`

// A session needs the egress proxy, so this runner has one.
type nopProxy struct{}

func (nopProxy) Serve(ctx context.Context, l net.Listener) error { <-ctx.Done(); return l.Close() }

func startSessionRunner(t *testing.T) string {
	t.Helper()
	sock, _ := startSessionRunnerJob(t)
	return sock
}

// startSessionRunnerJob is startSessionRunner with the runner too, for
// tests that ask it what a job ended up holding.
func startSessionRunnerJob(t *testing.T) (string, *runner.Runner) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Unix sockets")
	}
	dir, err := os.MkdirTemp("/tmp", "hcc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	log := slog.New(slog.DiscardHandler)
	state := filepath.Join(dir, "state")
	r, err := runner.New(runner.Config{Provider: uiProvider{}, Images: []string{"base", "claude-code"}, MaxConcurrent: 4,
		Console: runnerd.ConsoleFunc(state, log), Results: runnerd.ResultsFunc(state),
		Egress: func(runner.EgressJob) (sandbox.Proxy, error) { return nopProxy{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "r.sock")
	l, err := runnerd.Listen(sock, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	srv := runnerd.NewServer(r, state, log)
	go func() { _ = srv.Serve(ctx, l); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return sock, r
}

// waitForState waits until the job at base has one of the given states.
func waitForState(t *testing.T, ts *testServer, base string, want ...string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var j JobView
		if code := ts.do(http.MethodGet, base, nil, &j); code != http.StatusOK {
			t.Fatalf("get %s: %d", base, code)
		}
		for _, w := range want {
			if string(j.State) == w {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("job at %s is %s, never became one of %v", base, j.State, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSessionThroughTheUI(t *testing.T) {
	ts := newTestServer(t)
	var ref map[string]any
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "loc", Socket: startSessionRunner(t)}, &ref); code != http.StatusCreated {
		t.Fatalf("add runner: %d %v", code, ref)
	}
	var started map[string]string
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "loc", YAML: sessionHarness, Confirmed: true}, &started); code != http.StatusCreated {
		t.Fatalf("run: %d %v", code, started)
	}
	id := started["id"]
	base := "/api/runners/loc/jobs/" + id
	waitForState(t, ts, base, "running")

	// The Sessions page is built from the job list, so it needs the flag.
	var list struct {
		Jobs   []JobView         `json:"jobs"`
		Errors map[string]string `json:"errors"`
	}
	if code := ts.do(http.MethodGet, "/api/jobs", nil, &list); code != http.StatusOK {
		t.Fatalf("jobs: %d", code)
	}
	jobs := list.Jobs
	if len(list.Errors) != 0 {
		t.Fatalf("runner errors: %v", list.Errors)
	}
	if len(jobs) != 1 || !jobs[0].Session {
		t.Fatalf("the job list does not say this is a session: %+v", jobs)
	}

	// An empty message is refused, so the UI never sends one by accident.
	if code := ts.do(http.MethodPost, base+"/messages", map[string]string{"text": "  "}, &ref); code != http.StatusBadRequest {
		t.Errorf("an empty message: %d %v, want 400", code, ref)
	}
	// A message is stored, and its text comes back neutralized: the
	// conversation is the agent's and the user's text, shown in the browser.
	const msg = "look \x1b[31mred\u202e"
	if code := ts.do(http.MethodPost, base+"/messages", map[string]string{"text": msg}, nil); code != http.StatusNoContent {
		t.Fatalf("send message: %d %v", code, ref)
	}
	var evs struct {
		Events []runner.SessionEvent `json:"events"`
	}
	if code := ts.do(http.MethodGet, base+"/session", nil, &evs); code != http.StatusOK {
		t.Fatalf("session: %d %v", code, evs)
	}
	if len(evs.Events) != 1 || evs.Events[0].Kind != "message" || evs.Events[0].Author != "user" {
		t.Fatalf("events = %+v, want the one message", evs.Events)
	}
	if evs.Events[0].Text == msg {
		t.Errorf("the escape sequence reached the browser untouched: %q", evs.Events[0].Text)
	}
	if !strings.Contains(evs.Events[0].Text, "look") {
		t.Errorf("neutralizing lost the text: %q", evs.Events[0].Text)
	}
	// The Sessions page dates its rows from the job list, not from reading
	// every conversation: the list carries when the session last spoke.
	if code := ts.do(http.MethodGet, "/api/jobs", nil, &list); code != http.StatusOK ||
		len(list.Jobs) != 1 || list.Jobs[0].LastEvent.IsZero() {
		t.Errorf("the job list does not carry the session's last event: %d %+v", code, list.Jobs)
	}

	// A viewer continues from the last sequence number it saw.
	var none struct {
		Events []runner.SessionEvent `json:"events"`
	}
	if code := ts.do(http.MethodGet, base+"/session?after="+strconv.FormatInt(evs.Events[0].Seq, 10), nil, &none); code != http.StatusOK || len(none.Events) != 0 {
		t.Errorf("session?after=%d: %d %+v, want nothing new", evs.Events[0].Seq, code, none.Events)
	}

	if code := ts.do(http.MethodPost, base+"/end", nil, nil); code != http.StatusNoContent {
		t.Fatalf("end: %d %v", code, ref)
	}
	// The test guest has no relay, so nothing closes the agent: end the job
	// the way a person would with Cancel, and check what an ended session
	// answers.
	if code := ts.do(http.MethodPost, base+"/cancel", map[string]string{}, &ref); code < 200 || code > 299 {
		t.Fatalf("cancel: %d %v", code, ref)
	}
	waitForState(t, ts, base, "cancelled")
	// Ended: nothing can be sent, and the UI must be able to say so.
	if code := ts.do(http.MethodPost, base+"/messages", map[string]string{"text": "too late"}, &ref); code != http.StatusConflict {
		t.Errorf("message to an ended session: %d %v, want 409", code, ref)
	}
	if code := ts.do(http.MethodPost, base+"/end", nil, &ref); code != http.StatusConflict {
		t.Errorf("end twice: %d %v, want 409", code, ref)
	}
	// Its conversation stays readable.
	if code := ts.do(http.MethodGet, base+"/session", nil, &evs); code != http.StatusOK || len(evs.Events) == 0 {
		t.Errorf("session of an ended job: %d %+v, want its events", code, evs.Events)
	}
}

// A job that is not a session has no session at all, and the UI needs to
// tell that apart from a session that ended.
func TestSessionRoutesOnPlainJobs(t *testing.T) {
	ts := newTestServer(t)
	var ref map[string]any
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "loc", Socket: startSessionRunner(t)}, &ref); code != http.StatusCreated {
		t.Fatalf("add runner: %d %v", code, ref)
	}
	var started map[string]string
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "loc", YAML: okHarness, Confirmed: true}, &started); code != http.StatusCreated {
		t.Fatalf("run: %d %v", code, started)
	}
	base := "/api/runners/loc/jobs/" + started["id"]
	for _, path := range []string{"/messages", "/end"} {
		if code := ts.do(http.MethodPost, base+path, map[string]string{"text": "hi"}, &ref); code != http.StatusNotFound {
			t.Errorf("POST %s on a plain job: %d %v, want 404", path, code, ref)
		}
	}
	if code := ts.do(http.MethodGet, base+"/session", nil, &ref); code != http.StatusNotFound {
		t.Errorf("GET session on a plain job: %d %v, want 404", code, ref)
	}
	// An unknown job is not a session either, and an unknown runner is not
	// a runner.
	if code := ts.do(http.MethodGet, "/api/runners/loc/jobs/job-nope/session", nil, &ref); code != http.StatusNotFound {
		t.Errorf("session of an unknown job: %d %v, want 404", code, ref)
	}
	if code := ts.do(http.MethodGet, "/api/runners/nope/jobs/job-1/session", nil, &ref); code != http.StatusNotFound {
		t.Errorf("session on an unknown runner: %d %v, want 404", code, ref)
	}
}

// A supervisor runs with the agents it was given: the Control Center
// collects them from the library - the ones that name it and fit this
// runner - so the person confirms one document that travels with exactly
// those agents.

const supHarness = `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: boss}
spec:
  runtime: claude-code
  prompt: watch over them
  model: {name: m, endpoint: 'https://api.anthropic.com'}
  permissions: {network: {egress: [{host: api.anthropic.com}]}}
  session: {idleTimeout: 5m}
  supervise: {maxStarts: 2}
`

const supAgent = `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: worker}
spec:
  runtime: claude-code
  prompt: work
  model: {name: m, endpoint: 'https://api.anthropic.com'}
  permissions: {network: {egress: [{host: api.anthropic.com}]}}
  supervisor: boss
`

// saveSupLibrary fills the library with the supervisor, its agent, an agent
// that names a different supervisor, and an agent meant for another runner.
func saveSupLibrary(t *testing.T, ts *testServer) {
	t.Helper()
	drifter := strings.Replace(supAgent, "supervisor: boss", "supervisor: someone-else", 1)
	drifter = strings.Replace(drifter, "name: worker", "name: drifter", 1)
	docs := []string{supHarness, supAgent, drifter,
		strings.Replace(supAgent, "name: worker", "name: stray", 1) + "  target: server:other\n"}
	for _, doc := range docs {
		var out map[string]string
		if code := ts.do(http.MethodPut, "/api/harnesses", saveBody{YAML: doc}, &out); code != http.StatusOK {
			t.Fatalf("save: %d %v", code, out)
		}
	}
}

func TestRunSendsTheSupervisorsBundle(t *testing.T) {
	ts := newTestServer(t)
	sock, r := startSessionRunnerJob(t)
	var ref map[string]any
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "loc", Socket: sock}, &ref); code != http.StatusCreated {
		t.Fatalf("add runner: %d", code)
	}
	saveSupLibrary(t, ts)
	var started map[string]string
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "loc", YAML: supHarness, Confirmed: true}, &started); code != http.StatusCreated {
		t.Fatalf("run: %d %v", code, started)
	}
	if got := strings.Join(r.Supervised(started["id"]), ","); got != "worker" {
		t.Errorf("the supervisor job holds %q, want the library's worker and nobody else", got)
	}
}

func TestScheduleSendsTheSupervisorsBundle(t *testing.T) {
	ts := newTestServer(t)
	sock, r := startSessionRunnerJob(t)
	var ref map[string]any
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "loc", Socket: sock}, &ref); code != http.StatusCreated {
		t.Fatalf("add runner: %d", code)
	}
	saveSupLibrary(t, ts)
	doc := supHarness + "  trigger: {schedule: '0 2 * * *'}\n"
	var added map[string]string
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "loc", YAML: doc, Confirmed: true}, &added); code != http.StatusCreated || added["schedule"] == "" {
		t.Fatalf("schedule: %d %v", code, added)
	}
	sc, ok := r.GetSchedule(added["schedule"])
	if !ok {
		t.Fatal("the schedule did not come back")
	}
	if !strings.Contains(string(sc.Document), "name: worker") {
		t.Errorf("the stored schedule lost the agent it was made with:\n%s", sc.Document)
	}
	if strings.Contains(string(sc.Document), "someone-else") || strings.Contains(string(sc.Document), "stray") {
		t.Errorf("the schedule carries agents that do not belong to it:\n%s", sc.Document)
	}
}

// The confirm dialog has to name the agents before the person says yes:
// "this supervisor will watch worker" is part of what they approve.
func TestCheckNamesTheAgentsASupervisorWillWatch(t *testing.T) {
	ts := newTestServer(t)
	saveSupLibrary(t, ts)
	var chk Check
	if code := ts.do(http.MethodPost, "/api/check", yamlBody{YAML: supHarness}, &chk); code != http.StatusOK {
		t.Fatalf("check: %d", code)
	}
	if strings.Join(chk.Supervises, ",") != "worker" {
		t.Errorf("check says it supervises %q, want just the library's worker", chk.Supervises)
	}
	// An ordinary harness says nothing about supervising.
	var plain Check
	if code := ts.do(http.MethodPost, "/api/check", yamlBody{YAML: okHarness}, &plain); code != http.StatusOK {
		t.Fatalf("check: %d", code)
	}
	if len(plain.Supervises) != 0 {
		t.Errorf("an ordinary harness claims agents: %v", plain.Supervises)
	}
}

// "Take away approving" is a button on the supervisor's page: the Control
// Center passes it to the runner, and the runner remembers it for as long
// as the job lives.
func TestRevokeApproveThroughTheControlCenter(t *testing.T) {
	ts := newTestServer(t)
	sock, r := startSessionRunnerJob(t)
	var ref map[string]any
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "loc", Socket: sock}, &ref); code != http.StatusCreated {
		t.Fatalf("add runner: %d", code)
	}
	saveSupLibrary(t, ts)
	var started map[string]string
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "loc", YAML: supHarness, Confirmed: true}, &started); code != http.StatusCreated {
		t.Fatalf("run: %d %v", code, started)
	}
	var out map[string]any
	if code := ts.do(http.MethodPost, "/api/runners/loc/jobs/"+started["id"]+"/revoke-approve", nil, &out); code != http.StatusOK {
		t.Fatalf("revoke: %d %v", code, out)
	}
	j, ok := r.Get(started["id"])
	if !ok {
		t.Fatal("the supervisor job is not there")
	}
	if j.Supervise == nil || !j.Supervise.ApproveRevoked {
		t.Errorf("the runner did not take approving away: %+v", j.Supervise)
	}
}

// The Approvals page shows who decided what: the decisions of every runner,
// with the runner's name on each one.
func TestDecisionsFanOutToTheApprovalsPage(t *testing.T) {
	ts := newTestServer(t)
	sock, _ := startSessionRunnerJob(t)
	var ref map[string]any
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "loc", Socket: sock}, &ref); code != http.StatusCreated {
		t.Fatalf("add runner: %d", code)
	}
	var got struct {
		Decisions []map[string]any  `json:"decisions"`
		Errors    map[string]string `json:"errors"`
	}
	if code := ts.do(http.MethodGet, "/api/approvals/decisions", nil, &got); code != http.StatusOK {
		t.Fatalf("decisions: %d %v", code, got)
	}
	if len(got.Decisions) != 0 {
		t.Errorf("a fresh runner has decisions: %v", got.Decisions)
	}
	if len(got.Errors) != 0 {
		t.Errorf("the live runner answered with errors: %v", got.Errors)
	}
}

// The explanation is where the person reads what supervision means for the
// harness in front of them: a supervisor names the agents it takes, an
// agent names the supervisor that may act on it. A supervisor that is not
// in the library is not invented.
func TestCheckExplainsTheSupervision(t *testing.T) {
	ts := newTestServer(t)
	saveSupLibrary(t, ts)
	var chk Check
	if code := ts.do(http.MethodPost, "/api/check", yamlBody{YAML: supHarness}, &chk); code != http.StatusOK {
		t.Fatalf("check: %d", code)
	}
	joined := strings.Join(chk.Explain, "\n")
	if !strings.Contains(joined, "Supervises 1 agents: worker.") {
		t.Errorf("the supervisor's explanation does not name its agent:\n%s", joined)
	}
	var ag Check
	if code := ts.do(http.MethodPost, "/api/check", yamlBody{YAML: supAgent}, &ag); code != http.StatusOK {
		t.Fatalf("check agent: %d", code)
	}
	joined = strings.Join(ag.Explain, "\n")
	if !strings.Contains(joined, "Supervised by boss:") {
		t.Errorf("the agent's explanation does not name its supervisor:\n%s", joined)
	}
	var orph Check
	doc := strings.Replace(supAgent, "supervisor: boss", "supervisor: ghost", 1)
	doc = strings.Replace(doc, "name: worker", "name: orphan", 1)
	if code := ts.do(http.MethodPost, "/api/check", yamlBody{YAML: doc}, &orph); code != http.StatusOK {
		t.Fatalf("check orphan: %d", code)
	}
	for _, l := range orph.Explain {
		if strings.Contains(l, "Supervised by ghost") {
			t.Errorf("the explanation invents a supervisor the library does not hold: %q", l)
		}
	}
}

// The confirm dialog names the agents a supervisor takes. The run refuses
// when the library no longer holds exactly those: what starts is what was
// read, or nothing.
func TestRunRefusesWhenTheSupervisorsAgentsChanged(t *testing.T) {
	ts := newTestServer(t)
	sock, _ := startSessionRunnerJob(t)
	var ref map[string]any
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "loc", Socket: sock}, &ref); code != http.StatusCreated {
		t.Fatalf("add runner: %d", code)
	}
	saveSupLibrary(t, ts)
	seen := []string{"worker"}
	req := runRequest{Runner: "loc", YAML: supHarness, Confirmed: true, Supervises: &seen}
	var started map[string]string
	if code := ts.do(http.MethodPost, "/api/runs", req, &started); code != http.StatusCreated {
		t.Fatalf("run: %d %v", code, started)
	}
	var out map[string]string
	late := strings.Replace(supAgent, "name: worker", "name: late", 1)
	if code := ts.do(http.MethodPut, "/api/harnesses", saveBody{YAML: late}, &out); code != http.StatusOK {
		t.Fatalf("save late: %d %v", code, out)
	}
	var fail map[string]any
	if code := ts.do(http.MethodPost, "/api/runs", req, &fail); code != http.StatusConflict {
		t.Fatalf("run after the library changed = %d, want 409: %v", code, fail)
	}
	if got := fmt.Sprint(fail["supervises"]); got != "[late worker]" {
		t.Errorf("the refusal does not say what it would take now: %v", fail["supervises"])
	}
}

// A runner joining, changing or leaving writes the same file the remote
// listener's address and the device list live in, so it must keep them: a
// phone that stops working because someone added a runner is a bug nobody
// would guess, and the listener is simply off after the next start.
func TestRunnerSavesKeepTheRemoteSettings(t *testing.T) {
	ts := newTestServer(t)
	if code := ts.do(http.MethodPut, "/api/remote", map[string]any{"listen": "127.0.0.1:0", "hosts": []string{"hcc.test"}}, nil); code != http.StatusOK {
		t.Fatalf("remote: %d", code)
	}
	// A paired device, so the device list is in the file too: the hub
	// writes it through the server's own save.
	hubPairDevice(t, ts, "Pixel")
	addRunner(t, ts, "local", filepath.Join(t.TempDir(), "hcc.sock"))
	ts.do(http.MethodPut, "/api/runners/local", RunnerRef{Name: "local", Socket: "/tmp/other.sock"}, nil)
	ts.do(http.MethodDelete, "/api/runners/local", nil, nil)
	data, err := os.ReadFile(filepath.Join(ts.dir, "control.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"listen:", "hcc.test", "Pixel"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("control.yaml lost %q once the runner was saved:\n%s", want, data)
		}
	}
}
