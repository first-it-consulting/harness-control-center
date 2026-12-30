package control

import (
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/activity"
)

// Every route that changes something has a sentence for the Activity page: a
// new one without words fails here instead of showing its address to a person.
func TestEveryChangingRouteHasWords(t *testing.T) {
	route := regexp.MustCompile(`HandleFunc\("([A-Z]+ /(?:api|v1)/[^"]*)"`)
	seen := 0
	for _, dir := range []string{".", "../runnerd"} {
		err := fs.WalkDir(os.DirFS(dir), ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			src, err := fs.ReadFile(os.DirFS(dir), p)
			if err != nil {
				return err
			}
			for _, m := range route.FindAllStringSubmatch(string(src), -1) {
				seen++
				method, path, _ := strings.Cut(m[1], " ")
				ok := activity.HasWords(m[1])
				if strings.HasPrefix(path, "/v1/") {
					ok = activity.CallHasWords(method, activity.Route(path))
				}
				if !ok {
					t.Errorf("%s: %q changes something and has no words in internal/activity/words.go", p, m[1])
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if seen < 100 {
		t.Errorf("only %d routes found: the test reads the wrong place", seen)
	}
}

func sentences(ts *testServer, routine bool) []string {
	var out []string
	for _, e := range ts.s.activity.Snapshot(0, routine, 0) {
		out = append(out, e.Sentence)
	}
	return out
}

// A row says in words what happened and to what; the names come from what the
// Control Center used, and a refused request's own words stay out.
func TestActivitySaysWhatHappened(t *testing.T) {
	ts := newTestServer(t)
	yaml := "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata:\n  name: demo\nspec:\n  runtime: claude-code\n  prompt: my-secret-prompt\n"
	if code := ts.do(http.MethodPut, "/api/harnesses", map[string]any{"yaml": yaml}, nil); code != http.StatusOK {
		t.Fatal(code)
	}
	ts.do(http.MethodGet, "/api/harnesses/demo", nil, nil)
	ts.do(http.MethodDelete, "/api/harnesses/demo", nil, nil)
	ts.do(http.MethodDelete, "/api/harnesses/sk-typed-by-mistake", nil, nil) // looks like a name, is none
	ts.do(http.MethodPut, "/api/variables/a%20b", map[string]any{"value": "x"}, nil)

	got := strings.Join(sentences(ts, false), "\n")
	for _, want := range []string{"Saved an agent: demo.", "Deleted an agent: demo.", "Could not delete an agent (not found).", "Could not save a variable (not valid)."} {
		if !strings.Contains(got, want) {
			t.Errorf("the log lacks %q:\n%s", want, got)
		}
	}
	for _, no := range []string{"sk-typed", "secret-prompt", "GET", "Read "} {
		if strings.Contains(got, no) {
			t.Errorf("the log holds %q:\n%s", no, got)
		}
	}
	if all := strings.Join(sentences(ts, true), "\n"); !strings.Contains(all, "Read /api/harnesses/{name}.") {
		t.Errorf("the read is not among the routine checks:\n%s", all)
	}
	for _, e := range ts.s.activity.Snapshot(0, false, 0) {
		if e.Sentence == "Saved an agent: demo." && e.Agent != "demo" {
			t.Errorf("the agent cannot be linked: %+v", e)
		}
	}
}

// Refusals are never folded together, and one actor's failures do not hide
// another's.
func TestActivityKeepsEveryRefusal(t *testing.T) {
	st := stream(t)
	s := &Server{activity: st}
	status, who := http.StatusForbidden, "device:Pixel"
	h := s.activityMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		setWho(w, who)
		w.WriteHeader(status)
	}))
	ask := func() {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "http://"+host+"/api/credentials", nil))
	}
	for range 5 {
		ask()
	}
	if n := len(st.Snapshot(0, true, 0)); n != 5 {
		t.Errorf("%d of 5 refusals are in the log", n)
	}
	status = http.StatusInternalServerError
	ask()
	who = "device:Tablet"
	ask()
	ask()
	if n := len(st.Snapshot(0, true, 0)); n != 7 {
		t.Errorf("two devices with the same failure wrote %d lines, want one each", n-5)
	}
}

// A page that asks every two seconds for something that fails writes one line a
// minute, not thirty.
func TestActivityFailingReadIsSaidOnce(t *testing.T) {
	ts := newTestServer(t)
	for range 20 {
		ts.do(http.MethodGet, "/api/harnesses/gone", nil, nil)
	}
	n := 0
	for _, s := range sentences(ts, true) {
		if strings.Contains(s, "/api/harnesses/{name}") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d lines for one failing read, want 1:\n%s", n, strings.Join(sentences(ts, true), "\n"))
	}
}

// One act, one line: a sign-in writes its own, and the request does not stand
// beside it as a second.
func TestSignInIsOneLine(t *testing.T) {
	ts := newTestServer(t)
	anon := &testServer{t: t, s: ts.s}
	before := len(ts.s.activity.Snapshot(0, true, 0))
	anon.raw(http.MethodPost, "/api/signin", `{"password":"wrong-on-purpose"}`,
		map[string]string{"Content-Type": "application/json", "Origin": "http://" + host})
	evs := ts.s.activity.Snapshot(0, true, 0)[before:]
	if len(evs) != 1 || evs[0].Kind != "signin" {
		t.Errorf("a wrong password wrote %+v, want its one line", evs)
	}
}

// What a flood still owes is written although nobody asks for anything more.
func TestOwedSummaryNeedsNoRequest(t *testing.T) {
	st := stream(t)
	now := time.Unix(6000, 0)
	mk := func() *anonLimiter {
		l := newAnonLimiter()
		l.now = func() time.Time { return now }
		return l
	}
	s := &Server{activity: st, anon: mk(), remoteAnon: mk()}
	for _, l := range []*anonLimiter{s.anon, s.remoteAnon} {
		for range anonIPPerMinute + 5 {
			l.allow("192.0.2.7")
		}
	}
	s.rollAnonOnce()
	if n := len(st.Snapshot(0, true, 0)); n != 0 {
		t.Fatalf("%d summaries before the minute was over", n)
	}
	now = now.Add(time.Minute)
	s.rollAnonOnce()
	s.rollAnonOnce()
	if n := len(st.Snapshot(0, true, 0)); n != 2 {
		t.Errorf("%d summaries, want one for each listener", n)
	}
}

// The end of a sign-in is noticed in one place, for every page: a page that
// handled its own errors stood there and went on asking. app.js cannot be
// loaded in a test, so its wiring is pinned here; hack/handover looks at it live.
func TestEveryPageNoticesTheEndOfASignIn(t *testing.T) {
	b, err := os.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"if (resp.status === 401 && startedApp && !ANSWERS_401.test(path)) fail(err);",
		"if (startedApp) return resumeApp();",
		"if (signedOut) return;\n    // The session is gone",
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("app.js no longer has %q", want)
		}
	}
}

// A pairing that worked is written by name although the one who pairs is not
// signed in yet, and although the budget for such requests is spent.
func TestPairingIsWrittenInAFlood(t *testing.T) {
	st := stream(t)
	hub, _ := testHub()
	lim := newAnonLimiter()
	for range anonIPPerMinute + 1 {
		lim.allow("127.0.0.1")
	}
	rl := &remoteListener{hub: hub, hosts: []string{"127.0.0.1"}, api: http.NewServeMux(), log: slog.New(slog.DiscardHandler), act: st, anon: lim}
	srv := httptest.NewTLSServer(emitRequests(rl.act, rl.anon, rl.handler()))
	defer srv.Close()
	code, _, err := hub.newPairCode()
	if err != nil {
		t.Fatal(err)
	}
	if rep := doRemote(t, srv, http.MethodPost, "/api/pair", `{"code":"`+code+`","name":"Pixel"}`, nil); rep.code != http.StatusOK {
		t.Fatalf("pair: %d %s", rep.code, rep.body)
	}
	evs := st.Snapshot(0, true, 0)
	if len(evs) != 1 || evs[0].Kind != "pairing" || evs[0].Sentence != "Paired a device: Pixel." {
		t.Errorf("a pairing wrote %+v", evs)
	}
}

// A changed setting is one line, says who changed it, and can be found under
// settings; a change that was refused is a plain request.
func TestASettingIsOneLine(t *testing.T) {
	ts := newTestServer(t)
	for _, tt := range []struct {
		body any
		kind string
	}{
		{map[string]string{"name": "Kim"}, "settings"},
		{map[string]int{"nonsense": 1}, "request"},
	} {
		before := len(ts.s.activity.Snapshot(0, false, 0))
		ts.do(http.MethodPut, "/api/account", tt.body, nil)
		evs := ts.s.activity.Snapshot(0, false, 0)[before:]
		if len(evs) != 1 || evs[0].Kind != tt.kind || fieldOf(evs[0], "who") != "owner" {
			t.Errorf("%v wrote %+v, want one line of kind %s", tt.body, evs, tt.kind)
		}
	}
}

// Every kind of event has a choice of its own in the page's filter: one that is
// missing could be read but never looked for.
func TestEveryKindCanBeFiltered(t *testing.T) {
	js, err := os.ReadFile("web/activity.js")
	if err != nil {
		t.Fatal(err)
	}
	_, list, ok := strings.Cut(string(js), "const KINDS = [")
	if !ok {
		t.Fatal("activity.js has no KINDS")
	}
	list, _, _ = strings.Cut(list, "];")
	files, err := filepath.Glob("../activity/*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no sources: %v", err)
	}
	kind := regexp.MustCompile(`(?:Kind: |runnerEvent\(runner, (?:agent|""), )"([a-z-]+)"`)
	seen := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range kind.FindAllStringSubmatch(string(b), -1) {
			seen[m[1]] = true
		}
	}
	if len(seen) < 6 {
		t.Fatalf("only %d kinds found: %v", len(seen), seen)
	}
	for k := range seen {
		if !strings.Contains(list, `"`+k+`"`) {
			t.Errorf("the page's Kind filter does not know %q", k)
		}
	}
}
