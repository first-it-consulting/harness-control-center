package control

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"path/filepath"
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

// TestToolCacheThroughTheUI: the runner page shows what the runner's tool
// cache holds. The Control Center has no cache of its own and keeps no
// numbers of its own, so the status it serves is the runner's, unchanged.
func TestToolCacheThroughTheUI(t *testing.T) {
	ts := newTestServer(t)
	cache, err := tools.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	apk := []byte("a package file, as far as this test is concerned")
	// The cache keys an entry by the index's C: value, which is "Q1" plus
	// base64 of the SHA-1. Nothing here checks those bytes against the file;
	// the report counts what the manifest holds.
	cValue := "Q1" + base64.StdEncoding.EncodeToString(make([]byte, 20))
	if err := cache.Add(tools.IndexPkg{Name: "jq", Version: "1.7.1-r0", Checksum: cValue}, apk); err != nil {
		t.Fatal(err)
	}
	sock := startRunnerTuned(t, func(c runner.Config) runner.Config {
		c.ToolCache = cache
		return c
	})
	addRunner(t, ts, "mac", sock)

	var views []RunnerView
	if code := ts.do(http.MethodGet, "/api/runners", nil, &views); code != http.StatusOK {
		t.Fatalf("runners: %d", code)
	}
	if len(views) != 1 || views[0].Status == nil || views[0].Status.ToolCache == nil {
		t.Fatalf("runners = %+v, want one with a tool cache", views)
	}
	got := *views[0].Status.ToolCache
	if got.Packages != 1 || got.Bytes != int64(len(apk)) {
		t.Errorf("cache = %+v, want 1 package of %d bytes", got, len(apk))
	}
	if strings.Join(got.Held, ",") != "jq@1.7.1-r0" {
		t.Errorf("held = %v, want jq@1.7.1-r0", got.Held)
	}
	if got.Cap != tools.DefaultTotalCache {
		t.Errorf("cap = %d, want the runner's %d", got.Cap, tools.DefaultTotalCache)
	}
	// No mirror is configured on this runner, so it says none.
	if got.Mirror != runner.MirrorNone {
		t.Errorf("mirror = %q, want %q", got.Mirror, runner.MirrorNone)
	}
}

// TestToolCacheWhenTheRunnerIsDown: a runner that does not answer has no
// status, and therefore no cache to show. The page must read that as "this
// runner is not answering" and not as "its cache is empty", which would send
// the owner looking at the wrong machine.
func TestToolCacheWhenTheRunnerIsDown(t *testing.T) {
	ts := newTestServer(t)
	// A path that is absolute and clean on every platform but never exists,
	// so the runner reads as down: "/nonexistent/..." is not absolute on
	// Windows and the Control Center would reject it before it could be down.
	addRunner(t, ts, "down", filepath.Join(t.TempDir(), "hcc.sock"))

	var views []RunnerView
	if code := ts.do(http.MethodGet, "/api/runners", nil, &views); code != http.StatusOK {
		t.Fatalf("runners: %d", code)
	}
	if len(views) != 1 {
		t.Fatalf("runners = %+v, want one", views)
	}
	if views[0].Status != nil {
		t.Errorf("a runner that is down reported a status: %+v", views[0].Status)
	}
	if views[0].Error == "" {
		t.Error("a runner that is down reported no explanation")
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
