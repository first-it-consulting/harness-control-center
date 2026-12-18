package plugins

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

// shim plays hcc-guest plugin-shim with an echo server: it answers every
// request with a result naming the method.
func shim(t *testing.T, s *session, stop <-chan struct{}) {
	t.Helper()
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			resp, err := http.Get(srv.URL + "/hcc/v1/plugin/in")
			if err != nil {
				return
			}
			if resp.StatusCode == http.StatusGone {
				_ = resp.Body.Close()
				return
			}
			sc := bufio.NewScanner(resp.Body)
			var out strings.Builder
			for sc.Scan() {
				line := sc.Text()
				if !strings.Contains(line, `"id"`) {
					continue // a notification
				}
				id := line[strings.Index(line, `"id":`)+5 : strings.Index(line, `,"method"`)]
				out.WriteString(`{"jsonrpc":"2.0","id":` + id + `,"result":{"echo":true}}` + "\n")
			}
			_ = resp.Body.Close()
			if out.Len() > 0 {
				r, err := http.Post(srv.URL+"/hcc/v1/plugin/out", "application/x-ndjson", strings.NewReader("garbage\n"+out.String()))
				if err == nil {
					_ = r.Body.Close()
				}
			}
		}
	}()
}

func TestSessionRelaysRequestsAndResponses(t *testing.T) {
	s := newSession()
	stop := make(chan struct{})
	defer close(stop)
	shim(t, s, stop)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.Send([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"1", `"two"`} {
		resp, err := s.Call(ctx, id, []byte(`{"jsonrpc":"2.0","id":`+id+`,"method":"tools/list"}`))
		if err != nil || !strings.Contains(string(resp), `"id":`+id+`,"result"`) {
			t.Fatalf("Call(%s) = %s, %v", id, resp, err)
		}
	}
	// When the plugin stops, callers learn it.
	s.end(io.EOF)
	if _, err := s.Call(ctx, "3", []byte(`{"jsonrpc":"2.0","id":3,"method":"x"}`)); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Errorf("Call after the end = %v", err)
	}
}

func TestSessionPollTimesOutEmpty(t *testing.T) {
	s := newSession()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hcc/v1/plugin/in", nil).WithContext(ctx))
	if w.Body.Len() != 0 {
		t.Errorf("poll with nothing waiting returned %q", w.Body)
	}
	w = httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hcc/v1/agents", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("other path = %d", w.Code)
	}
}

// StartInline runs the synthetic plugin without a store lookup: the store
// stays empty, the guest still gets its bundle drive (an archive with no
// files, because an inline server has none), and the task carries the
// server's command.
func TestStartInlineRunsTheSyntheticPlugin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file modes")
	}
	store := NewStore(filepath.Join(t.TempDir(), "plugins"))
	cat, err := tools.Parse(strings.NewReader("python3 3.12.8-r1 python3-3.12.8-r1.apk\n"))
	if err != nil {
		t.Fatal(err)
	}
	prov := &recProvider{exit: "0"}
	m := NewManager(Config{Store: store, Provider: prov, Images: []string{"claude-code"}, Target: "server:r1",
		Tools:  map[string]*tools.Catalog{"claude-code": cat},
		Egress: func(runner.EgressJob) (sandbox.Proxy, error) { return nil, nil }})
	p, err := spec.InlinePlugin(spec.MCPServer{Name: "notes", Command: "python3", Args: []string{"server.py"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := m.StartInline(ctx, "job-1", p); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the inline server's sandbox", func() bool { return len(prov.runs()) == 1 })
	s := prov.runs()[0]
	if len(s.Bundle) == 0 {
		t.Error("the guest got no bundle drive")
	}
	for _, c := range s.Bundle {
		if c != 0 {
			t.Fatal("the bundle holds files; an inline server has none")
		}
	}
	var task pluginTask
	if err := json.Unmarshal(s.Task, &task); err != nil {
		t.Fatal(err)
	}
	if task.Runtime != "plugin" || task.Plugin.Name != "inline-notes" || task.Plugin.Type != "mcp-server" ||
		!slices.Equal(task.Plugin.Command, []string{"python3", "server.py"}) {
		t.Errorf("task = %+v", task)
	}
	if s.Network == nil || !s.Tools || s.MemoryMiB != spec.DefaultPluginMemoryMiB || !strings.HasPrefix(s.ID, "plg-") {
		t.Errorf("sandbox = %+v", s)
	}
}

// lockedBuf is a buffer several goroutines write and read.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// deliverProvider records the sandbox it is given and writes one console
// line before it ends: the test puts a secret value in that line, to see
// the console mask at work.
type deliverProvider struct {
	mu    sync.Mutex
	specs []sandbox.Spec
	line  string
}

func (p *deliverProvider) Name() string { return "deliver" }

func (p *deliverProvider) Run(_ context.Context, s sandbox.Spec, console io.Writer) (sandbox.Result, error) {
	p.mu.Lock()
	p.specs = append(p.specs, s)
	line := p.line
	p.mu.Unlock()
	_, _ = io.WriteString(console, line+"\nHCC-RESULT-END exit=0\n")
	return sandbox.Result{Outcome: sandbox.OutcomeExited}, nil
}

func (p *deliverProvider) runs() []sandbox.Spec {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]sandbox.Spec(nil), p.specs...)
}

// The secret value below is a test value, never a real secret.
const testSecretValue = "tok-value-1234"

// An inline server's env secret and its plain values reach the plugin's
// task; the console shows the value masked; no log line carries it.
func TestStartInlineDeliversSecretsAndEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file modes")
	}
	cat, err := tools.Parse(strings.NewReader("python3 3.12.8-r1 python3-3.12.8-r1.apk\n"))
	if err != nil {
		t.Fatal(err)
	}
	prov := &deliverProvider{line: "leak " + testSecretValue}
	var con, logs lockedBuf
	m := NewManager(Config{
		Provider: prov, Images: []string{"claude-code"}, Target: "server:r1",
		Tools: map[string]*tools.Catalog{"claude-code": cat},
		Secrets: func(*spec.Harness) (map[string]string, error) {
			return map[string]string{"github-pat": testSecretValue}, nil
		},
		Console: func(string) io.Writer { return &con },
		Log:     slog.New(slog.NewTextHandler(&logs, nil)),
		Egress:  func(runner.EgressJob) (sandbox.Proxy, error) { return nil, nil },
	})
	p, err := spec.InlinePlugin(spec.MCPServer{
		Name: "notes", Command: "python3", Args: []string{"server.py"},
		Env: map[string]spec.EnvValue{
			"GITHUB_PERSONAL_ACCESS_TOKEN": {Secret: "github-pat"},
			"LOG_LEVEL":                    {Value: "debug"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := m.StartInline(ctx, "job-1", p); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the plugin's sandbox", func() bool { return len(prov.runs()) == 1 })
	var task pluginTask
	if err := json.Unmarshal(prov.runs()[0].Task, &task); err != nil {
		t.Fatal(err)
	}
	if len(task.Secrets) != 1 || task.Secrets[0].Name != "github-pat" ||
		task.Secrets[0].Env != "GITHUB_PERSONAL_ACCESS_TOKEN" || task.Secrets[0].Value != testSecretValue {
		t.Errorf("task secrets = %+v", task.Secrets)
	}
	if task.Env["LOG_LEVEL"] != "debug" || len(task.Env) != 1 {
		t.Errorf("task env = %v", task.Env)
	}
	if got := con.String(); !strings.Contains(got, runner.Masked) || strings.Contains(got, testSecretValue) {
		t.Errorf("console = %q", got)
	}
	if strings.Contains(logs.String(), testSecretValue) {
		t.Errorf("the log carries the value: %q", logs.String())
	}
}

// mcpSecretsManifest is an installed mcp-server plugin that names one
// secret; installMCPSecretsPlugin puts it in the store.
//
//nolint:gosec // a secret NAME in a test manifest, not a secret value
const mcpSecretsManifest = `apiVersion: hcc/v1alpha1
kind: Plugin
metadata:
  name: gh-mcp
  version: 0.1.0
spec:
  type: mcp-server
  command: [./server.sh]
  permissions:
    secrets:
      - {name: github-pat, env: GITHUB_PERSONAL_ACCESS_TOKEN}
`

func installMCPSecretsPlugin(t *testing.T, s *Store) {
	t.Helper()
	b, err := Pack(pluginDir(t, map[string]string{ManifestName: mcpSecretsManifest, "server.sh": "#!/bin/sh\nexit 0\n"}))
	if err != nil {
		t.Fatal(err)
	}
	_, _, pv, err := Check(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Install(bytes.NewReader(b), pv.SHA256); err != nil {
		t.Fatal(err)
	}
}

// An installed plugin's secret reaches its task the same way.
func TestStartMCPDeliversSecrets(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file modes")
	}
	store := NewStore(filepath.Join(t.TempDir(), "plugins"))
	installMCPSecretsPlugin(t, store)
	prov := &recProvider{exit: "0"}
	m := NewManager(Config{Store: store, Provider: prov, Images: []string{"claude-code"}, Target: "server:r1",
		Secrets: func(*spec.Harness) (map[string]string, error) {
			return map[string]string{"github-pat": testSecretValue}, nil
		},
		Egress: func(runner.EgressJob) (sandbox.Proxy, error) { return nil, nil }})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := m.StartMCP(ctx, "job-1", "gh-mcp"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the plugin's sandbox", func() bool { return len(prov.runs()) == 1 })
	var task pluginTask
	if err := json.Unmarshal(prov.runs()[0].Task, &task); err != nil {
		t.Fatal(err)
	}
	if len(task.Secrets) != 1 || task.Secrets[0].Name != "github-pat" ||
		task.Secrets[0].Env != "GITHUB_PERSONAL_ACCESS_TOKEN" || task.Secrets[0].Value != testSecretValue {
		t.Errorf("task secrets = %+v", task.Secrets)
	}
}

// A secret the runner does not have fails the start - for both plugin
// kinds - naming the secret and the runner, never a value, and the sandbox
// never runs.
func TestMissingSecretFailsTheStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file modes")
	}
	cat, err := tools.Parse(strings.NewReader("python3 3.12.8-r1 python3-3.12.8-r1.apk\n"))
	if err != nil {
		t.Fatal(err)
	}
	inline, err := spec.InlinePlugin(spec.MCPServer{Name: "notes", Command: "python3", Args: []string{"server.py"},
		Env: map[string]spec.EnvValue{"GITHUB_PERSONAL_ACCESS_TOKEN": {Secret: "github-pat"}}})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		secrets func(*spec.Harness) (map[string]string, error)
		want    string
	}{
		{"a resolver that returns no value", func(*spec.Harness) (map[string]string, error) {
			return map[string]string{"other": "x"}, nil
		}, "secret github-pat is not on runner server:r1"},
		{"the store's own refusal", func(*spec.Harness) (map[string]string, error) {
			return nil, fmt.Errorf("credentials: secret %q does not exist on this runner", "github-pat")
		}, `secret "github-pat" does not exist on this runner`},
		{"no resolver at all", nil, "keeps no secrets"},
	}
	for _, tt := range tests {
		for _, kind := range []string{"inline", "installed"} {
			t.Run(tt.name+"/"+kind, func(t *testing.T) {
				prov := &recProvider{exit: "0"}
				cfg := Config{Provider: prov, Images: []string{"claude-code"}, Target: "server:r1",
					Tools:   map[string]*tools.Catalog{"claude-code": cat},
					Secrets: tt.secrets,
					Egress:  func(runner.EgressJob) (sandbox.Proxy, error) { return nil, nil }}
				if kind == "installed" {
					cfg.Store = NewStore(filepath.Join(t.TempDir(), "plugins"))
					installMCPSecretsPlugin(t, cfg.Store)
				}
				m := NewManager(cfg)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var conn runner.MCPConn
				if kind == "inline" {
					conn, err = m.StartInline(ctx, "job-1", inline)
				} else {
					conn, err = m.StartMCP(ctx, "job-1", "gh-mcp")
				}
				if err != nil {
					t.Fatal(err)
				}
				callCtx, cancelCall := context.WithTimeout(ctx, 5*time.Second)
				defer cancelCall()
				if _, err := conn.Call(callCtx, "1", []byte(`{"jsonrpc":"2.0","id":"1","method":"tools/list"}`)); err == nil ||
					!strings.Contains(err.Error(), tt.want) {
					t.Errorf("Call = %v, want it to say %q", err, tt.want)
				}
				if n := len(prov.runs()); n != 0 {
					t.Errorf("the sandbox ran (%d times) without its secret", n)
				}
			})
		}
	}
}
