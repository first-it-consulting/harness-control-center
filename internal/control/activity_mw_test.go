package control

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/activity"
)

// flushRecorder is a ResponseWriter that also implements http.Flusher, so a test
// can see whether a flush made it through the middleware's wrapper.
type flushRecorder struct {
	header  http.Header
	flushed bool
	status  int
}

func (f *flushRecorder) Header() http.Header {
	if f.header == nil {
		f.header = http.Header{}
	}
	return f.header
}
func (f *flushRecorder) Write(b []byte) (int, error) { return len(b), nil }
func (f *flushRecorder) WriteHeader(c int)           { f.status = c }
func (f *flushRecorder) Flush()                      { f.flushed = true }

func stream(t *testing.T) *activity.Stream {
	t.Helper()
	s, err := activity.New(activity.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// The wrapper must not break a live stream: a handler that flushes must still be
// able to, through it.
func TestActivityMiddlewareKeepsFlusher(t *testing.T) {
	s := &Server{activity: stream(t)}
	inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		f, ok := w.(http.Flusher)
		if !ok {
			t.Error("the wrapper dropped http.Flusher")
			return
		}
		f.Flush()
	})
	rec := &flushRecorder{}
	s.activityMiddleware(inner).ServeHTTP(rec, httptest.NewRequest("GET", "http://"+host+"/api/jobs", nil))
	if !rec.flushed {
		t.Error("a flush did not reach the underlying writer")
	}
}

// An unmatched /api/ path logs "unknown route", never the raw path.
func TestActivityMiddlewareUnknownRoute(t *testing.T) {
	st := stream(t)
	s := &Server{activity: st}
	inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	s.activityMiddleware(inner).ServeHTTP(httptest.NewRecorder(),
		httptest.NewRequest("GET", "http://"+host+"/api/secret-page/12345", nil))
	evs := st.Snapshot(0, false, 0)
	if len(evs) != 1 {
		t.Fatalf("got %d events, want 1", len(evs))
	}
	if !strings.Contains(evs[0].Sentence, "unknown route") {
		t.Errorf("event did not say unknown route: %q", evs[0].Sentence)
	}
	if strings.Contains(evs[0].Sentence, "secret-page") || strings.Contains(evs[0].Sentence, "12345") {
		t.Errorf("the raw path leaked: %q", evs[0].Sentence)
	}
}

// A client can send any word as a method; it folds to OTHER, not free text.
func TestActivityMiddlewareMethodFold(t *testing.T) {
	st := stream(t)
	s := &Server{activity: st}
	inner := http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {})
	s.activityMiddleware(inner).ServeHTTP(httptest.NewRecorder(),
		httptest.NewRequest("SECRET-123", "http://"+host+"/api/jobs", nil))
	evs := st.Snapshot(0, false, 0)
	if len(evs) != 1 {
		t.Fatalf("got %d events, want 1", len(evs))
	}
	if fieldOf(evs[0], "method") != "OTHER" {
		t.Errorf("method = %q, want OTHER", fieldOf(evs[0], "method"))
	}
}

func fieldOf(ev activity.Event, name string) string {
	for _, f := range ev.Fields {
		if f.Name == name {
			return f.Value
		}
	}
	return ""
}

// A successful poll is hidden by default (its own ring) and not filed.
func TestActivityMiddlewarePollHidden(t *testing.T) {
	ts := newTestServer(t)
	// The login went through /login (not logged); the ring starts empty.
	if n := len(ts.s.activity.Snapshot(0, false, 0)); n != 0 {
		t.Fatalf("ring started with %d events, want 0", n)
	}
	if code := ts.do(http.MethodGet, "/api/jobs", nil, nil); code != http.StatusOK {
		t.Fatalf("jobs: %d", code)
	}
	if n := len(ts.s.activity.Snapshot(0, false, 0)); n != 0 {
		t.Errorf("a successful poll entered the real ring (%d), want hidden", n)
	}
	if n := len(ts.s.activity.Snapshot(0, true, 0)); n != 1 {
		t.Errorf("withPoll snapshot has %d, want the 1 poll", n)
	}
}

// The secrets test (ADR-0034): a sentinel in a request body and in a query
// string must appear in NONE of the ring, the file, or the API answer - the
// middleware reads only method, route pattern, status and who.
func TestActivityNeverCarriesARequestSecret(t *testing.T) {
	ts := newTestServer(t)
	const pwSentinel = "SECRETPW_ZZZ_not_a_real_password"
	const qSentinel = "QUERYTOKEN_ZZZ_not_a_real_token"

	// A wrong sign-in: the typed password is in the body.
	ts.do(http.MethodPost, "/api/signin", map[string]any{"password": pwSentinel}, nil)
	// A poll with a token in the query.
	ts.do(http.MethodGet, "/api/jobs?token="+qSentinel, nil, nil)

	// The API answer.
	var feed struct {
		Events []activity.Event `json:"events"`
	}
	if code := ts.do(http.MethodGet, "/api/activity", nil, &feed); code != http.StatusOK {
		t.Fatalf("activity: %d", code)
	}
	// The ring (with polls, to be thorough).
	ring := ts.s.activity.Snapshot(0, true, 0)

	// The file.
	_ = ts.s.activity.Close()
	file, err := os.ReadFile(filepath.Join(ts.dir, "activity.jsonl"))
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}

	checks := map[string]string{
		"api":   string(mustJSON(t, feed.Events)),
		"ring":  string(mustJSON(t, ring)),
		"file":  string(file),
		"whole": string(file) + string(mustJSON(t, ring)),
	}
	for name, blob := range checks {
		for _, s := range []string{pwSentinel, qSentinel} {
			if strings.Contains(blob, s) {
				t.Errorf("the %s leaked the sentinel %q", name, s)
			}
		}
	}
	// And the sign-in event is really there (so the test is not vacuous).
	if !strings.Contains(string(file), "sign-in failed") {
		t.Errorf("expected the failed sign-in in the file, got: %s", file)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
