package control

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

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
