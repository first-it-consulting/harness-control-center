package control

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

// addRunner registers a runner with the Control Center.
func addRunner(t *testing.T, ts *testServer, name, sock string) {
	t.Helper()
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: name, Socket: sock}, nil); code != http.StatusCreated {
		t.Fatalf("add runner %s: %d", name, code)
	}
}

// getTools asks the picker's endpoint and reads the runner's answer.
func getTools(t *testing.T, ts *testServer, path string) (int, runnerd.ToolsAvailable) {
	t.Helper()
	rec := ts.rawJSON(http.MethodGet, path, nil)
	var out runnerd.ToolsAvailable
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decoding %s: %v", rec.Body, err)
		}
	}
	return rec.Code, out
}

// TestToolsAvailableThroughTheUI: the picker's search is relayed to the
// runner, which is the only place that knows what it can offer. The Control
// Center keeps no list of its own, so what comes back is what the runner
// said.
func TestToolsAvailableThroughTheUI(t *testing.T) {
	ts := newTestServer(t)
	cat, err := tools.Parse(strings.NewReader("git 2.47-r0 git-2.47-r0.apk\nmake 4.4-r2 make-4.4-r2.apk\n"))
	if err != nil {
		t.Fatal(err)
	}
	sock := startRunnerTuned(t, func(c runner.Config) runner.Config {
		c.Tools = map[string]*tools.Catalog{"base": cat}
		return c
	})
	addRunner(t, ts, "mac", sock)

	code, got := getTools(t, ts, "/api/runners/mac/tools/available")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	// No mirror is configured, so the runner says so rather than failing.
	if got.Mirror != runner.MirrorNone {
		t.Errorf("mirror = %q, want %q", got.Mirror, runner.MirrorNone)
	}
	if strings.Join(got.Names, ",") != "git,make" {
		t.Errorf("names = %v, want the image's own catalog", got.Names)
	}
	// The search reaches the runner: a prefix narrows the list there.
	if _, got := getTools(t, ts, "/api/runners/mac/tools/available?q=ma"); strings.Join(got.Names, ",") != "make" {
		t.Errorf("q=ma gave %v, want make alone", got.Names)
	}
	// So does the image.
	if code, got := getTools(t, ts, "/api/runners/mac/tools/available?image=other"); code != http.StatusOK || len(got.Names) != 0 {
		t.Errorf("image=other gave %d %v, want 200 and no names", code, got.Names)
	}
}

// TestToolsAvailableDenied: the two ways a search fails need different
// words in the form. A runner that was never added is a name to fix; a
// runner that will not answer is a runner to start, and saying "no tools"
// would send the owner looking in the wrong place.
func TestToolsAvailableDenied(t *testing.T) {
	ts := newTestServer(t)
	addRunner(t, ts, "mac", startRunner(t))

	if code, _ := getTools(t, ts, "/api/runners/nope/tools/available"); code != http.StatusNotFound {
		t.Errorf("unknown runner: %d, want 404", code)
	}
	// A socket nothing listens on.
	addRunner(t, ts, "down", "/nonexistent/hcc.sock")
	rec := ts.rawJSON(http.MethodGet, "/api/runners/down/tools/available", nil)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("runner down: %d, want 502", rec.Code)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["error"] == nil || out["error"] == "" {
		t.Error("a runner that is down answered with no explanation")
	}
}
