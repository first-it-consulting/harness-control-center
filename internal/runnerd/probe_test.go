package runnerd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/mcp"
	"github.com/first-it-consulting/harness-control-center/internal/plugins"
	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

// fakeMCP is a runner.MCPPlugins whose servers answer from a canned
// script; silent makes them never answer, so the probe's timeout is the
// only thing that ends them.
type fakeMCP struct {
	mu       sync.Mutex
	started  []string
	conns    []*fakeMCPConn
	checkErr error
	startErr error
	silent   bool
}

func (f *fakeMCP) CheckMCP(string) error { return f.checkErr }

func (f *fakeMCP) StartMCP(ctx context.Context, _, plugin string) (runner.MCPConn, error) {
	return f.start(ctx, "plugin:"+plugin)
}

func (f *fakeMCP) StartInline(ctx context.Context, _ string, p *spec.Plugin) (runner.MCPConn, error) {
	return f.start(ctx, "inline:"+p.Metadata.Name)
}

func (f *fakeMCP) start(ctx context.Context, what string) (runner.MCPConn, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return nil, f.startErr
	}
	f.started = append(f.started, what)
	c := &fakeMCPConn{ctx: ctx, silent: f.silent}
	f.conns = append(f.conns, c)
	return c, nil
}

type fakeMCPConn struct {
	ctx    context.Context
	silent bool
	mu     sync.Mutex
	sent   [][]byte
}

func (c *fakeMCPConn) Call(ctx context.Context, _ string, msg []byte) ([]byte, error) {
	c.mu.Lock()
	c.sent = append(c.sent, msg)
	c.mu.Unlock()
	if c.silent {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	m, err := mcp.Parse(msg)
	if err != nil {
		return nil, err
	}
	switch m.Method {
	case "initialize":
		return []byte(`{"jsonrpc":"2.0","id":` + m.ID + `,"result":{"protocolVersion":"2025-06-18","serverInfo":{"name":"notes","version":"9.9.9"},"capabilities":{}}}`), nil
	case "tools/list":
		return []byte(`{"jsonrpc":"2.0","id":` + m.ID + `,"result":{"tools":[{"name":"add_note","description":"stores a note"}]}}`), nil
	}
	return nil, errors.New("unexpected method " + m.Method)
}

func (c *fakeMCPConn) Send(msg []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, msg)
	return nil
}

// recordingEgress records the EgressJob a probe asked for and hands back
// a proxy that accepts one connection and closes it, so the probe fails
// fast instead of hanging on a stub that never speaks.
type recordingEgress struct {
	mu    sync.Mutex
	jobs  []runner.EgressJob
	err   error
	proxy *recordingProxy
}

func (e *recordingEgress) factory() func(runner.EgressJob) (sandbox.Proxy, error) {
	return func(job runner.EgressJob) (sandbox.Proxy, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.err != nil {
			return nil, e.err
		}
		e.jobs = append(e.jobs, job)
		if e.proxy == nil {
			e.proxy = &recordingProxy{}
		}
		return e.proxy, nil
	}
}

type recordingProxy struct{}

func (recordingProxy) Serve(ctx context.Context, l net.Listener) error {
	defer l.Close()
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-ctx.Done():
			_ = l.Close()
		case <-stop:
		}
	}()
	conn, err := l.Accept()
	if err != nil {
		return nil // the listener closed: the context ended, or the stub is done
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.ReadFull(conn, make([]byte, 1))
	_ = conn.Close()
	return nil
}

// startProbeDaemon starts a daemon whose runner can probe MCP servers:
// mcpPlugins is the fake plugin manager, egress the factory probes get,
// and probeTimeout bounds one probe.
func startProbeDaemon(t *testing.T, mcpPlugins runner.MCPPlugins, egress func(runner.EgressJob) (sandbox.Proxy, error), probeTimeout time.Duration) *testDaemon {
	t.Helper()
	dir := shortTempDir(t)
	state := filepath.Join(dir, "state")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	r, err := runner.New(runner.Config{
		Provider:      testProvider{},
		Images:        []string{"base", "claude-code"},
		MaxConcurrent: 2,
		Console:       ConsoleFunc(state, log),
		Results:       ResultsFunc(state),
		Store:         NewFileStore(state, log),
		SessionStore:  NewFileStore(state, log),
		ScheduleStore: NewFileStore(state, log),
		LastContact:   NewFileStore(state, log).LoadContact(),
		SaveContact:   NewFileStore(state, log).SaveContact,
		Egress:        egress,
		MCP:           mcpPlugins,
		ProbeTimeout:  probeTimeout,
	})
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "run", "runner.sock")
	l, err := Listen(sock, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	d := &testDaemon{socket: sock, client: NewUnixClient(sock), cancel: cancel, done: make(chan error, 1), state: state}
	srv := NewServer(r, state, log)
	go func() { d.done <- srv.Serve(ctx, l) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-d.done:
			if err != nil {
				t.Errorf("Serve: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("daemon did not shut down")
		}
	})
	return d
}

func TestProbeStdioServer(t *testing.T) {
	f := &fakeMCP{}
	d := startProbeDaemon(t, f, nil, 0)
	ans, err := d.client.Probe(context.Background(), spec.MCPServer{Name: "notes", Command: "notes-server"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ans.Tools) != 1 || ans.Tools[0].Name != "add_note" || ans.Tools[0].Description != "stores a note" {
		t.Errorf("tools = %+v", ans.Tools)
	}
	if ans.ServerInfo.Name != "notes" || ans.ServerInfo.Version != "9.9.9" {
		t.Errorf("serverInfo = %+v", ans.ServerInfo)
	}
	// The stdio server ran as the synthetic plugin, named after the server.
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.started) != 1 || f.started[0] != "inline:inline-notes" {
		t.Errorf("started = %v", f.started)
	}
	if len(f.conns) != 1 || len(f.conns[0].sent) != 3 {
		t.Errorf("the handshake sent %d messages, want 3", len(f.conns[0].sent))
	}
}

func TestProbePluginServer(t *testing.T) {
	f := &fakeMCP{}
	d := startProbeDaemon(t, f, nil, 0)
	ans, err := d.client.Probe(context.Background(), spec.MCPServer{Name: "notes", Plugin: "notes-mcp"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ans.Tools) != 1 {
		t.Errorf("tools = %+v", ans.Tools)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.started) != 1 || f.started[0] != "plugin:notes-mcp" {
		t.Errorf("started = %v", f.started)
	}
}

func TestProbeSilentServer(t *testing.T) {
	f := &fakeMCP{silent: true}
	d := startProbeDaemon(t, f, nil, 150*time.Millisecond)
	_, err := d.client.Probe(context.Background(), spec.MCPServer{Name: "notes", Command: "notes-server"})
	if err == nil {
		t.Fatal("a server that never answers was accepted")
	}
	if !strings.Contains(err.Error(), "deadline") && !strings.Contains(err.Error(), "timeout") {
		t.Errorf("error = %v, want the probe's limit", err)
	}
	// The probe's context ended with the probe: the plugin manager's slot
	// is released, not held by a dead probe.
	f.mu.Lock()
	conn := f.conns[0]
	f.mu.Unlock()
	select {
	case <-conn.ctx.Done():
	default:
		t.Error("the probe's context outlived the probe; the slot would never be released")
	}
}

func TestProbeRemoteEgress(t *testing.T) {
	e := &recordingEgress{}
	d := startProbeDaemon(t, nil, e.factory(), 2*time.Second)
	_, err := d.client.Probe(context.Background(), spec.MCPServer{Name: "github", URL: "https://api.github.com:8443/mcp"})
	if err == nil {
		t.Fatal("the stub proxy spoke; the probe should fail fast")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.jobs) != 1 {
		t.Fatalf("egress was asked %d times, want once", len(e.jobs))
	}
	h := e.jobs[0].Harness
	if h == nil {
		t.Fatal("the egress job carried no harness")
	}
	if e.jobs[0].JobID != "mcp-probe-github" {
		t.Errorf("job id = %q", e.jobs[0].JobID)
	}
	// The allowlist holds the server's own host and port, and nothing
	// else: a probe gets no wider a view than the one server.
	rules := h.Spec.Permissions.Network.Egress
	if len(rules) != 1 || rules[0].Host != "api.github.com" || len(rules[0].Ports) != 1 || rules[0].Ports[0] != 8443 {
		t.Errorf("egress = %+v, want exactly api.github.com:8443", rules)
	}
	if !h.Spec.Permissions.Network.AllowPrivateNetworks {
		t.Error("the probe harness refuses private hosts")
	}
	if len(h.Spec.MCP.Servers) != 0 {
		t.Error("the probe harness names MCP servers")
	}
}

func TestProbeRemoteNoEgress(t *testing.T) {
	d := startProbeDaemon(t, nil, nil, 0)
	_, err := d.client.Probe(context.Background(), spec.MCPServer{Name: "github", URL: "https://api.github.com/mcp"})
	if err == nil || !strings.Contains(err.Error(), "cannot test remote") {
		t.Errorf("error = %v", err)
	}
}

func TestProbeUnsupported(t *testing.T) {
	d := startProbeDaemon(t, nil, nil, 0)
	var apiErr *APIError
	_, err := d.client.Probe(context.Background(), spec.MCPServer{Name: "e", Type: "sse", URL: "https://e.example.com/sse"})
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadGateway || !strings.Contains(err.Error(), "cannot be probed") {
		t.Errorf("sse = %v (%+v)", err, apiErr)
	}
}

func TestProbeBadBody(t *testing.T) {
	d := startProbeDaemon(t, nil, nil, 0)
	resp, err := d.client.http.Post(baseURL+"/v1/mcp/probe", "application/json", strings.NewReader(`{"server":{"name":"n"},"extra":1}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want a refusal of the unknown field", resp.StatusCode)
	}
}

// TestProbeRemoteCredential checks that a remote server's credential is
// granted in the probe's harness, exactly as a run grants it: the egress
// factory then brokers the host, and the broker adds the header to the
// probe's requests.
func TestProbeRemoteCredential(t *testing.T) {
	e := &recordingEgress{}
	d := startProbeDaemon(t, nil, e.factory(), 2*time.Second)
	_, err := d.client.Probe(context.Background(), spec.MCPServer{Name: "github", URL: "https://api.github.com/mcp", Credential: "github"})
	if err == nil {
		t.Fatal("the stub proxy spoke; the probe should fail fast")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.jobs) != 1 {
		t.Fatalf("egress was asked %d times, want once", len(e.jobs))
	}
	got := e.jobs[0].Harness.Spec.Permissions.Credentials
	if len(got) != 1 || got[0] != "github" {
		t.Errorf("credentials = %v, want [github]", got)
	}
}

// taskProvider records the task a plugin sandbox is given and ends at
// once: the probe's handshake then fails with the server "stopped", which
// is fine - the task is what the test reads.
type taskProvider struct {
	mu   sync.Mutex
	task []byte
	ran  int
}

func (p *taskProvider) Name() string { return "task" }

func (p *taskProvider) Run(_ context.Context, s sandbox.Spec, console io.Writer) (sandbox.Result, error) {
	p.mu.Lock()
	p.task = s.Task
	p.ran++
	p.mu.Unlock()
	_, _ = io.WriteString(console, "HCC-RESULT-END exit=0\n")
	return sandbox.Result{Outcome: sandbox.OutcomeExited}, nil
}

func (p *taskProvider) runs() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ran
}

// probeTestSecretValue is a test value, never a real secret.
const probeTestSecretValue = "tok-value-1234"

// TestProbeStdioSecrets checks that a stdio server's env secret goes
// through the runner's resolver, exactly as a run's does: the value
// reaches the plugin's task. A secret the runner does not have fails the
// probe with the resolver's own message.
func TestProbeStdioSecrets(t *testing.T) {
	cat, err := tools.Parse(strings.NewReader("python3 3.12.8-r1 python3-3.12.8-r1.apk\n"))
	if err != nil {
		t.Fatal(err)
	}
	prov := &taskProvider{}
	var resMu sync.Mutex
	resolved := map[string]string{}
	set := func(m map[string]string) {
		resMu.Lock()
		defer resMu.Unlock()
		resolved = m
	}
	mgr := plugins.NewManager(plugins.Config{
		Store:    plugins.NewStore(filepath.Join(t.TempDir(), "plugins")),
		Provider: prov, Images: []string{"claude-code"}, Target: "local",
		Tools: map[string]*tools.Catalog{"claude-code": cat},
		Secrets: func(*spec.Harness) (map[string]string, error) {
			resMu.Lock()
			defer resMu.Unlock()
			return resolved, nil
		},
		Console: func(string) io.Writer { return io.Discard },
		Log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Egress:  func(runner.EgressJob) (sandbox.Proxy, error) { return nil, nil },
	})
	d := startProbeDaemon(t, mgr, nil, 5*time.Second)
	srv := spec.MCPServer{
		Name: "notes", Command: "python3", Args: []string{"server.py"},
		Env: map[string]spec.EnvValue{"TOKEN": {Secret: "notes-token"}},
	}
	// The secret the runner has: its value reaches the plugin's task.
	set(map[string]string{"notes-token": probeTestSecretValue})
	if _, err := d.client.Probe(context.Background(), srv); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("error = %v, want the fake server stopped after its task", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for prov.runs() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	prov.mu.Lock()
	task := prov.task
	prov.mu.Unlock()
	if len(task) == 0 {
		t.Fatal("the plugin sandbox never started")
	}
	var pt struct {
		Secrets []struct {
			Name  string `json:"name"`
			Env   string `json:"env"`
			Value string `json:"value"`
		} `json:"secrets"`
	}
	if err := json.Unmarshal(task, &pt); err != nil {
		t.Fatal(err)
	}
	if len(pt.Secrets) != 1 || pt.Secrets[0].Name != "notes-token" || pt.Secrets[0].Env != "TOKEN" || pt.Secrets[0].Value != probeTestSecretValue {
		t.Errorf("task secrets = %+v", pt.Secrets)
	}
	// The secret the runner does not have: the probe fails with the
	// resolver's own message, never a silent run without it.
	set(map[string]string{})
	if _, err := d.client.Probe(context.Background(), srv); err == nil || !strings.Contains(err.Error(), "secret notes-token is not on runner local") {
		t.Errorf("missing secret = %v", err)
	}
}
