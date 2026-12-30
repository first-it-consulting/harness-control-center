//go:build unix

package control

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/first-it-consulting/harness-control-center/internal/budget"
	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
)

// startSettingsRunner starts a runner on a socket whose runner.yaml (the
// user's own, as on the Mac) it serves the settings of.
func startSettingsRunner(t *testing.T, provider uiProvider) (sock, config string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hcc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	config = filepath.Join(dir, "runner.yaml")
	cfgText := "# the user's own\ntarget: local\nmaxConcurrent: 1\nrunnerUser: me\nsocket: " + dir + "/r.sock\nstateDir: " + dir + "/state\ntoolsDenyFile: " + dir + "/tools-deny\nprovider: vz\n" +
		"vz: {stagingDir: " + dir + "/staging, imageRoot: " + dir + "/images}\n" +
		"images: {base: {kernel: " + dir + "/images/Image, rootfs: " + dir + "/images/base.ext4}}\n"
	if err := os.WriteFile(config, []byte(cfgText), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := runnerd.LoadConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	state := filepath.Join(dir, "state")
	r, err := runner.New(runner.Config{Provider: provider, Images: []string{"base", "claude-code"}, MaxConcurrent: 1,
		Console: runnerd.ConsoleFunc(state, log), Results: runnerd.ResultsFunc(state),
		ToolsDenyFile: cfg.ToolsDenyFile})
	if err != nil {
		t.Fatal(err)
	}
	sock = filepath.Join(dir, "r.sock")
	l, err := runnerd.Listen(sock, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	srv := runnerd.NewServer(r, state, log)
	srv.EnableSettings(config, cfg)
	go func() { _ = srv.Serve(ctx, l); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return sock, config
}

func TestSettingsThroughTheUI(t *testing.T) {
	ts := newTestServer(t)
	sock, config := startSettingsRunner(t, uiProvider{})
	restarts := 0
	ts.s.local = &localRunner{restart: func(context.Context) error { restarts++; return nil }, config: config}
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "mac", Socket: sock}, nil); code != http.StatusCreated {
		t.Fatalf("add runner: %d", code)
	}
	var v runnerd.SettingsView
	if code := ts.do(http.MethodGet, "/api/runners/mac/settings", nil, &v); code != http.StatusOK {
		t.Fatalf("GET: %d", code)
	}
	if v.Config != "" || v.Settings.MaxConcurrent != 1 || v.Bounds.MaxConcurrent < 1 || v.Bounds.ContactTimeoutOff {
		t.Fatalf("view = %+v", v)
	}

	s := v.Settings
	s.ApprovalTimeout = "2h"
	s.Pricing = map[string]budget.Price{"local-model": {}}
	rec := ts.rawJSON(http.MethodPut, "/api/runners/mac/settings", map[string]any{"settings": s})
	if rec.Code != http.StatusOK || restarts != 1 {
		t.Fatalf("PUT: %d %s (restarts %d)", rec.Code, rec.Body.String(), restarts)
	}
	data, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "approvalTimeout: 2h") || !strings.Contains(string(data), "local-model") || !strings.Contains(string(data), "# the user's own") {
		t.Errorf("runner.yaml:\n%s", data)
	}

	// Refused, with the file left alone: past the bounds, "off", unknown
	// fields, unknown runners.
	for name, body := range map[string]any{
		"past the bound": map[string]any{"settings": withField(s, "maxConcurrent", v.Bounds.MaxConcurrent+1)},
		"contact off":    map[string]any{"settings": withField(s, "contactTimeout", "off")},
		"unknown field":  map[string]any{"settings": s, "configPath": "/etc/passwd"},
	} {
		if rec := ts.rawJSON(http.MethodPut, "/api/runners/mac/settings", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if rec := ts.rawJSON(http.MethodPut, "/api/runners/nope/settings", map[string]any{"settings": s}); rec.Code != http.StatusNotFound {
		t.Errorf("unknown runner: %d", rec.Code)
	}
	if after, _ := os.ReadFile(config); string(after) != string(data) {
		t.Errorf("a refused change wrote the file:\n%s", after)
	}
	if restarts != 1 {
		t.Errorf("restarts = %d", restarts)
	}

	// Another runner's file, as its socket names it, is not written.
	ts.s.local.config = config + ".other"
	if rec := ts.rawJSON(http.MethodPut, "/api/runners/mac/settings", map[string]any{"settings": s}); rec.Code != http.StatusBadRequest {
		t.Errorf("not this computer's runner: %d %s", rec.Code, rec.Body.String())
	}
	ts.s.local.config = config

	// A failed restart says the settings are saved but not applied.
	ts.s.local.restart = func(context.Context) error { return errors.New("launchctl: no") }
	rec = ts.rawJSON(http.MethodPut, "/api/runners/mac/settings", map[string]any{"settings": s})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "saved") {
		t.Errorf("failed restart: %d %s", rec.Code, rec.Body.String())
	}
}

// TestPricesPushedToTheRunner is ADR-0030's push end to end: the table the
// catalog and the last listings resolve is written into the runner's own
// file, a price the runner held that the table does not carry is dropped,
// a free model wears a price of nothing, and the runner's view wears the
// table. A price push restarts nothing - the settings channel that seeds
// the old price restarts, the push must not add one - and a second push
// of a table the runner already wears is a no-op, down to the file's own
// modification time. The runner is put into the config directly rather
// than through POST /api/runners: adding a runner pushes in the
// background, and this test wants the push it asks for.
func TestPricesPushedToTheRunner(t *testing.T) {
	ts := newTestServer(t)
	sock, config := startSettingsRunner(t, uiProvider{})
	restarts := 0
	ts.s.local = &localRunner{restart: func(context.Context) error { restarts++; return nil }, config: config}
	ts.s.mu.Lock()
	ts.s.cfg = &Config{Runners: append(ts.s.cfg.Runners, RunnerRef{Name: "mac", Socket: sock})}
	ts.s.mu.Unlock()

	// The runner holds a price the Control Center does not know yet.
	var v runnerd.SettingsView
	if code := ts.do(http.MethodGet, "/api/runners/mac/settings", nil, &v); code != http.StatusOK {
		t.Fatalf("GET: %d", code)
	}
	v.Settings.Pricing = map[string]budget.Price{"old-model": {InputPerMTok: 1, OutputPerMTok: 2}}
	if code := ts.do(http.MethodPut, "/api/runners/mac/settings", map[string]any{"settings": v.Settings}, nil); code != http.StatusOK {
		t.Fatalf("PUT: %d", code)
	}

	// The catalog gains an override and a free connection, whose last
	// listing says which models are its own.
	cat := Catalog{Providers: []Provider{
		{Name: "one", Type: "other", URL: "https://one.example", Prices: map[string]budget.Price{"priced": {InputPerMTok: 3, OutputPerMTok: 15}}},
		{Name: "free", Type: "ollama", URL: "http://free.lan:11434", Free: true},
	}}
	data, err := yaml.Marshal(&cat)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ts.s.modelsPath(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	ts.s.rememberPrices("free", []ProviderModel{{ID: "local-model"}}, nil)

	// The seed went through the settings channel, which restarts; the
	// price push must not add a restart of its own.
	seeded := restarts
	ts.s.pushPrices(context.Background())

	body, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if !strings.Contains(text, "priced") || !strings.Contains(text, "local-model") || strings.Contains(text, "old-model") {
		t.Errorf("runner.yaml after the push:\n%s", text)
	}
	if restarts != seeded {
		t.Errorf("a price push restarted the runner: restarts %d -> %d", seeded, restarts)
	}
	// The runner's view wears the pushed table, free model and all.
	var w runnerd.SettingsView
	if code := ts.do(http.MethodGet, "/api/runners/mac/settings", nil, &w); code != http.StatusOK {
		t.Fatalf("GET settings: %d", code)
	}
	want := map[string]budget.Price{"priced": {InputPerMTok: 3, OutputPerMTok: 15}, "local-model": {}}
	if len(w.Settings.Pricing) != len(want) {
		t.Fatalf("the view wears %+v, want %+v", w.Settings.Pricing, want)
	}
	for m, p := range want {
		if w.Settings.Pricing[m] != p {
			t.Errorf("the view's price of %s = %+v, want %+v", m, w.Settings.Pricing[m], p)
		}
	}

	// The heartbeat's next beat finds the table already worn: a no-op,
	// down to the file's own modification time.
	fi, err := os.Stat(config)
	if err != nil {
		t.Fatal(err)
	}
	ts.s.pushPrices(context.Background())
	after, err := os.Stat(config)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(fi.ModTime()) {
		t.Error("an unchanged table wrote the runner's file again")
	}
	if restarts != seeded {
		t.Errorf("the no-op push restarted the runner: restarts %d -> %d", seeded, restarts)
	}
}

// TestSettingsToolsDenyThroughTheUI is the admin's brake end to end: the
// list is set from the Control Center, the runner refuses a job that asks
// for a listed tool, and clearing the list lets it through again.
func TestSettingsToolsDenyThroughTheUI(t *testing.T) {
	ts := newTestServer(t)
	sock, config := startSettingsRunner(t, uiProvider{})
	ts.s.local = &localRunner{restart: func(context.Context) error { return nil }, config: config}
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "mac", Socket: sock}, nil); code != http.StatusCreated {
		t.Fatalf("add runner: %d", code)
	}
	denyFile := filepath.Join(filepath.Dir(config), "tools-deny")
	var v runnerd.SettingsView
	if code := ts.do(http.MethodGet, "/api/runners/mac/settings", nil, &v); code != http.StatusOK {
		t.Fatalf("GET: %d", code)
	}
	if len(v.Settings.ToolsDeny) != 0 {
		t.Fatalf("a fresh runner refuses %v", v.Settings.ToolsDeny)
	}

	// A job asking for jq gets as far as the runner and is stopped there.
	wants := strings.Replace(okHarness, "prompt: hi", "prompt: hi\n  sandbox: {image: claude-code}\n  permissions: {tools: {install: [jq]}}", 1)
	submit := func() int {
		var out map[string]any
		return ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "mac", YAML: wants, Confirmed: true}, &out)
	}
	if code := submit(); code == http.StatusCreated {
		t.Fatal("a job was started before anything was refused")
	}

	// Set it from the UI.
	v.Settings.ToolsDeny = []string{"jq"}
	if rec := ts.rawJSON(http.MethodPut, "/api/runners/mac/settings", map[string]any{"settings": v.Settings}); rec.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body.String())
	}
	data, err := os.ReadFile(denyFile)
	if err != nil || strings.TrimSpace(string(data)) != "jq" {
		t.Fatalf("deny file = %q, %v", data, err)
	}
	// The runner reads the file again for every job, so the refusal is
	// there now, with no restart in between.
	var rec2 = ts.rawJSON(http.MethodPost, "/api/runs", runRequest{Runner: "mac", YAML: wants, Confirmed: true})
	if rec2.Code == http.StatusCreated || !strings.Contains(rec2.Body.String(), "is blocked on this runner") {
		t.Errorf("after setting the brake: %d %s", rec2.Code, rec2.Body.String())
	}

	// A name that is not a package name is refused, and the file is left.
	rec3 := ts.rawJSON(http.MethodPut, "/api/runners/mac/settings",
		map[string]any{"settings": withField(v.Settings, "toolsDeny", []string{"jq; rm -rf /"})})
	if rec3.Code != http.StatusBadRequest {
		t.Errorf("an invalid name: %d %s", rec3.Code, rec3.Body.String())
	}
	if after, _ := os.ReadFile(denyFile); strings.TrimSpace(string(after)) != "jq" {
		t.Errorf("a refused change wrote the deny file: %q", after)
	}

	// Clear it: the brake is gone and the job is no longer refused for that
	// reason (it still cannot boot: this test runner has no real sandbox).
	v.Settings.ToolsDeny = nil
	if rec := ts.rawJSON(http.MethodPut, "/api/runners/mac/settings", map[string]any{"settings": v.Settings}); rec.Code != http.StatusOK {
		t.Fatalf("clearing: %d %s", rec.Code, rec.Body.String())
	}
	if data, err := os.ReadFile(denyFile); err != nil || strings.TrimSpace(string(data)) != "" {
		t.Errorf("deny file after clearing = %q, %v", data, err)
	}
	if body := ts.rawJSON(http.MethodPost, "/api/runs", runRequest{Runner: "mac", YAML: wants, Confirmed: true}).Body.String(); strings.Contains(body, "is blocked on this runner") {
		t.Errorf("still refused after clearing: %s", body)
	}
}

func TestSettingsWaitForJobs(t *testing.T) {
	ts := newTestServer(t)
	sock, config := startSettingsRunner(t, uiProvider{})
	ts.s.local = &localRunner{restart: func(context.Context) error { t.Error("restarted with a job running"); return nil }, config: config}
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "mac", Socket: sock}, nil); code != http.StatusCreated {
		t.Fatalf("add runner: %d", code)
	}
	// uiProvider keeps a job with 256 MiB running until it is stopped.
	long := strings.Replace(okHarness, "prompt: hi", "prompt: hi\n  sandbox: {memoryMiB: 256}", 1)
	var started map[string]any
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "mac", YAML: long, Confirmed: true}, &started); code != http.StatusCreated {
		t.Fatalf("run: %d %v", code, started)
	}
	before, _ := os.ReadFile(config)
	var v runnerd.SettingsView
	ts.do(http.MethodGet, "/api/runners/mac/settings", nil, &v)
	rec := ts.rawJSON(http.MethodPut, "/api/runners/mac/settings", map[string]any{"settings": v.Settings})
	if rec.Code != http.StatusConflict {
		t.Errorf("with a job running: %d %s", rec.Code, rec.Body.String())
	}
	if after, _ := os.ReadFile(config); string(after) != string(before) {
		t.Error("the file changed")
	}
}

func TestSettingsOverSSH(t *testing.T) {
	dir := t.TempDir()
	script := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o700); err != nil { //nolint:gosec // test programs must be executable
			t.Fatal(err)
		}
	}
	script("ssh", "while [ \"$1\" != -- ]; do shift; done\nshift 2\nexec sh -c \"$1\"\n")
	script("sudo", "[ \"$1\" = -n ] && shift 2 && exec \"$@\"\nexit 2\n")
	script("hcc", "printf '%s\\n' \"$@\" >\"$FAKE/args\"; cat >\"$FAKE/stdin\"\n")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("FAKE", dir)

	ts := newTestServer(t)
	s := runnerd.Settings{MaxConcurrent: 3, RetentionAge: "720h"}
	if err := ts.s.settingsOverSSH(context.Background(), "server", settingsChange{Settings: s}); err != nil {
		t.Fatal(err)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	if got := strings.Fields(string(args)); strings.Join(got, " ") != "runner settings set --config /etc/hcc/runner.yaml --restart" {
		t.Errorf("args = %q", got)
	}
	var sent runnerd.Settings
	stdin, _ := os.ReadFile(filepath.Join(dir, "stdin"))
	if err := json.Unmarshal(stdin, &sent); err != nil || sent.MaxConcurrent != 3 || sent.RetentionAge != "720h" {
		t.Errorf("stdin = %s (%v)", stdin, err)
	}
}

// withField returns s as a JSON object with one field changed.
func withField(s runnerd.Settings, field string, value any) map[string]any {
	b, _ := json.Marshal(s)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	m[field] = value
	return m
}

// A runner older than the settings API is asked to be updated, not
// reported as a bare 404.
func TestSettingsOfAnOlderRunner(t *testing.T) {
	ts := newTestServer(t)
	sock := startRunner(t) // serves no /v1/settings
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "old", Socket: sock}, nil); code != http.StatusCreated {
		t.Fatalf("add runner: %d", code)
	}
	var out map[string]any
	if code := ts.do(http.MethodGet, "/api/runners/old/settings", nil, &out); code != http.StatusConflict || out["needUpdate"] != true ||
		!strings.Contains(out["error"].(string), "update the runner") {
		t.Errorf("GET: %d %v", code, out)
	}
}
