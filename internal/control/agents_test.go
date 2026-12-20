//go:build unix

package control

import (
	"encoding/json"
	"io"
	stdlog "log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/budget"
	"github.com/first-it-consulting/harness-control-center/internal/runner"
)

// harnessNamed is okHarness with another name and description.
func harnessNamed(name, desc string) string {
	return strings.Replace(okHarness, "{name: hello, description: says hello}",
		"{name: "+name+", description: "+desc+"}", 1)
}

// harnessOnTarget is a harness meant for one named runner.
func harnessOnTarget(name, target string) string {
	return strings.Replace(harnessNamed(name, "lives on "+target), "  prompt: hi\n",
		"  prompt: hi\n  target: server:"+target+"\n", 1)
}

// fakeRunner answers the few runner endpoints /api/agents reads, so a test
// can show the Control Center agents in states a real run reaches only
// slowly, or never on its own: a session waiting for a person, an approval
// nobody decided, a schedule not yet due.
func fakeRunner(t *testing.T, jobs []runner.Job, scheds []runner.Schedule, approvals []runner.Approval) string {
	t.Helper()
	// A short path: a unix socket name is limited, and t.TempDir()'s is not.
	dir, err := os.MkdirTemp("/tmp", "hcct")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "f.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	send := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(v); err != nil {
			t.Error(err)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/jobs", func(w http.ResponseWriter, _ *http.Request) { send(w, jobs) })
	mux.HandleFunc("GET /v1/schedules", func(w http.ResponseWriter, _ *http.Request) {
		// A schedule's document is a harness: prompt, model, secret
		// names. It stays on the runner - the fake answers without it,
		// as the real list endpoint does for anyone but the Control
		// Center's own reading (which goes through Schedules, documents
		// included, and stops there).
		out := make([]runner.Schedule, len(scheds))
		copy(out, scheds)
		for i := range out {
			out[i].Document = nil
		}
		send(w, out)
	})
	mux.HandleFunc("GET /v1/approvals", func(w http.ResponseWriter, _ *http.Request) { send(w, approvals) })
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ErrorLog: stdlog.New(io.Discard, "", 0)}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

// addRunner registers a runner by socket, as the Settings page does.
func (ts *testServer) addRunner(t *testing.T, name, sock string) {
	t.Helper()
	if code := ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: name, Socket: sock}, nil); code != http.StatusCreated {
		t.Fatalf("add runner %s: %d", name, code)
	}
}

func TestAgentsEndpoint(t *testing.T) {
	ts := newTestServer(t)
	for _, name := range []struct{ name, desc string }{
		{"ask", "asks me things"}, {"busy", "works"}, {"broken", "went wrong"}, {"plain", "ran once with no target"},
	} {
		if code := ts.do(http.MethodPut, "/api/harnesses",
			map[string]string{"yaml": harnessNamed(name.name, name.desc)}, nil); code != http.StatusOK {
			t.Fatalf("save %s: %d", name.name, code)
		}
	}
	// Two agents meant for the runner that did answer: a silent runner
	// elsewhere says nothing about them.
	for _, name := range []string{"quiet", "nightly"} {
		if code := ts.do(http.MethodPut, "/api/harnesses",
			map[string]string{"yaml": harnessOnTarget(name, "local")}, nil); code != http.StatusOK {
			t.Fatalf("save %s: %d", name, code)
		}
	}
	now := time.Now().UTC()
	askJob := runner.Job{ID: "job-ask", Harness: "ask", State: runner.StateWaiting, Created: now, LastEvent: now,
		Usage: &budget.Usage{InputTokens: 100, OutputTokens: 50, CostUSD: 0.5, CostKnown: true}}
	// A helper of that run, whose usage is the same money counted again.
	helperJob := runner.Job{ID: "job-helper", Harness: "ask", Parent: "job-ask", State: runner.StateRunning,
		Created: now, Usage: &budget.Usage{InputTokens: 10, OutputTokens: 5, CostUSD: 0.25, CostKnown: true}}
	// Yesterday's run is not today's money.
	yesterday := runner.Job{ID: "job-yest", Harness: "quiet", State: runner.StateSucceeded,
		Created: now.Add(-24 * time.Hour), Finished: now.Add(-24 * time.Hour),
		Usage: &budget.Usage{CostUSD: 7, CostKnown: true}}
	busyJob := runner.Job{ID: "job-busy", Harness: "busy", State: runner.StateRunning, Created: now}
	oldOK := runner.Job{ID: "job-old", Harness: "broken", State: runner.StateSucceeded,
		Created: now.Add(-time.Hour), Finished: now.Add(-time.Hour)}
	badJob := runner.Job{ID: "job-bad", Harness: "broken", State: runner.StateFailed,
		Created: now, Finished: now, Error: "the agent left no answer"}
	quietJob := runner.Job{ID: "job-quiet", Harness: "quiet", State: runner.StateSucceeded,
		Created: now.Add(-time.Hour), Finished: now.Add(-time.Hour)}
	plainJob := runner.Job{ID: "job-plain", Harness: "plain", State: runner.StateSucceeded,
		Created: now.Add(-time.Hour), Finished: now.Add(-time.Hour)}
	jobs := []runner.Job{askJob, helperJob, yesterday, busyJob, oldOK, badJob, quietJob, plainJob}
	scheds := []runner.Schedule{{ID: "sch-1", Harness: "nightly", Cron: "0 3 * * *", State: "active",
		Created: now, NextRun: now.Add(2 * time.Hour)}}
	approvals := []runner.Approval{{ID: "ap1", JobID: "job-ask", Harness: "ask",
		Created: now, Expires: now.Add(time.Minute)}}
	ts.addRunner(t, "local", fakeRunner(t, jobs, scheds, approvals))
	// A runner that does not answer must not fail the request: what it
	// knows stays empty and the answer says it could not be read.
	if code := ts.do(http.MethodPut, "/api/harnesses",
		map[string]string{"yaml": harnessOnTarget("far", "gone")}, nil); code != http.StatusOK {
		t.Fatalf("save far: %d", code)
	}
	ts.addRunner(t, "gone", filepath.Join(t.TempDir(), "missing.sock"))

	var out struct {
		Agents []AgentView       `json:"agents"`
		Errors map[string]string `json:"errors"`
		Today  TodaySpend        `json:"today"`
	}
	if code := ts.do(http.MethodGet, "/api/agents", nil, &out); code != http.StatusOK {
		t.Fatalf("GET /api/agents: %d", code)
	}
	by := map[string]AgentView{}
	for _, a := range out.Agents {
		by[a.Name] = a
	}
	if len(out.Agents) != 7 {
		t.Errorf("agents: %d, want one per harness in the library", len(out.Agents))
	}
	if out.Errors["gone"] == "" {
		t.Errorf("the unreachable runner is not reported: %v", out.Errors)
	}
	// Home's second card asks what today cost. A helper run's usage is
	// already inside its parent's, so counting it twice would tell a person
	// they spent money they did not.
	if out.Today.CostUSD != 0.5 || !out.Today.Known {
		t.Errorf("today: %+v, want $0.50 known", out.Today)
	}

	// The library's own words come through.
	if a := by["ask"]; a.Description != "asks me things" || a.Risk == "" {
		t.Errorf("ask: %+v", a)
	}
	// What a person must act on ranks first, and says how much.
	a := by["ask"]
	if a.Status != "needs_you" || a.Runner != "local" || a.Job != "job-ask" || a.JobState != "waiting" {
		t.Errorf("ask: %+v, want needs_you on job-ask", a)
	}
	if a.Waiting != 1 || a.Approvals != 1 {
		t.Errorf("ask counts: %+v, want 1 waiting and 1 approval", a)
	}
	if s := by["busy"]; s.Status != "running" {
		t.Errorf("busy: %+v", s)
	}
	// The newest run decides: an older success does not hide a newer failure.
	// A failure is something we saw, so an unreachable runner does not undo it.
	if b := by["broken"]; b.Status != "failed" || b.Job != "job-bad" {
		t.Errorf("broken: %+v, want failed on job-bad", b)
	}
	// An agent meant for the runner that answered can be called idle while a
	// different runner is silent: the silent one could not be running it.
	if q := by["quiet"]; q.Status != "idle" {
		t.Errorf("quiet: %+v, want idle - its target runner answered", q)
	}
	// The same for a schedule that is due: the runner that would start it
	// answered, so "scheduled" is something we know.
	if n := by["nightly"]; n.Status != "scheduled" || n.NextRun.IsZero() {
		t.Errorf("nightly: %+v, want scheduled with the next run", n)
	}
	// An agent with no target could be run by any runner, so while one of
	// them is silent nobody may say it is idle.
	if q := by["plain"]; q.Status != "unknown" {
		t.Errorf("plain: %+v, want unknown - any runner could be running it", q)
	}
	// A scheduled agent that has not run yet still names the runner its
	// target points at: "local" is where it would run, and a dash would
	// leave a person guessing.
	if n := by["nightly"]; n.Runner != "local" || n.RunnerOffline {
		t.Errorf("nightly: %+v, want its target runner named and online", n)
	}
	// What was positively seen is still said: this one waits for a person
	// even while another runner is silent.
	if a := by["ask"]; a.Status != "needs_you" {
		t.Errorf("ask: %+v, want needs_you to survive an unreachable runner", a)
	}
	// An agent meant for the runner that did not answer says which runner it
	// is waiting for, rather than a dash: a runner name marked offline is a
	// fact a person can act on.
	if f := by["far"]; f.Status != "unknown" || f.Job != "" {
		t.Errorf("far: %+v, want unknown with no job", f)
	}
	if f := by["far"]; f.Runner != "gone" || !f.RunnerOffline {
		t.Errorf("far: %+v, want the runner it is meant for, marked offline", f)
	}
}

// An agent whose file is not a valid harness still shows up: it is in the
// library, and hiding it would hide the problem.
func TestAgentsEndpointKeepsBrokenHarnesses(t *testing.T) {
	ts := newTestServer(t)
	// A file edited outside the Control Center into something that is not
	// a harness: the list still shows it, with the reason.
	bad := "kind: Harness\nmetadata: {name: half}\n"
	if err := os.MkdirAll(filepath.Join(ts.dir, "harnesses"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ts.dir, "harnesses", "half.yaml"), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Agents []AgentView `json:"agents"`
	}
	if code := ts.do(http.MethodGet, "/api/agents", nil, &out); code != http.StatusOK {
		t.Fatalf("GET /api/agents: %d", code)
	}
	if len(out.Agents) != 1 || out.Agents[0].Name != "half" {
		t.Fatalf("agents: %+v", out.Agents)
	}
	if out.Agents[0].Error == "" {
		t.Errorf("the broken harness is reported as fine: %+v", out.Agents[0])
	}
}

// A model the runner has no price for makes "what did today cost?"
// unanswerable: the total has to be marked unknown rather than showing the
// part that happens to be priced.
func TestAgentsEndpointTodaySpendUnknown(t *testing.T) {
	ts := newTestServer(t)
	if code := ts.do(http.MethodPut, "/api/harnesses",
		map[string]string{"yaml": harnessNamed("free", "uses a model without a price")}, nil); code != http.StatusOK {
		t.Fatalf("save: %d", code)
	}
	now := time.Now().UTC()
	priced := runner.Job{ID: "job-p", Harness: "free", State: runner.StateSucceeded, Created: now,
		Usage: &budget.Usage{CostUSD: 1.25, CostKnown: true}}
	free := runner.Job{ID: "job-f", Harness: "free", State: runner.StateSucceeded, Created: now,
		Usage: &budget.Usage{InputTokens: 900, OutputTokens: 400, CostKnown: false}}
	ts.addRunner(t, "local", fakeRunner(t, []runner.Job{priced, free}, nil, nil))

	var out struct {
		Today TodaySpend `json:"today"`
	}
	if code := ts.do(http.MethodGet, "/api/agents", nil, &out); code != http.StatusOK {
		t.Fatalf("GET /api/agents: %d", code)
	}
	if out.Today.Known {
		t.Errorf("today: %+v, want unknown when a run has no price", out.Today)
	}
	if out.Today.Tokens == 0 {
		t.Errorf("today: %+v, want the tokens counted anyway", out.Today)
	}
}

// The sidebar groups agents under their supervisor, so the agent view
// carries who supervises it and whom a supervisor holds - read from the
// newest run, where the person's approval actually wrote them.
// The list carries the model each agent runs: the table has a column for
// it, and "which model is this?" is one of the first questions a newcomer
// asks of a list of agents. An agent without a model section says nothing
// rather than an empty string.
func TestAgentsCarryTheirModel(t *testing.T) {
	ts := newTestServer(t)
	withModel := strings.Replace(okHarness, "  prompt: hi\n",
		"  prompt: hi\n  model: {name: claude-x, endpoint: https://api.anthropic.com}\n", 1)
	for _, y := range []string{withModel, harnessNamed("plain", "no model section")} {
		if code := ts.do(http.MethodPut, "/api/harnesses", map[string]string{"yaml": y}, nil); code != http.StatusOK {
			t.Fatalf("save: %d", code)
		}
	}
	var out struct {
		Agents []AgentView `json:"agents"`
	}
	if code := ts.do(http.MethodGet, "/api/agents", nil, &out); code != http.StatusOK {
		t.Fatalf("GET /api/agents: %d", code)
	}
	if len(out.Agents) != 2 {
		t.Fatalf("agents: %+v", out.Agents)
	}
	for _, a := range out.Agents {
		switch a.Name {
		case "hello":
			if a.Model != "claude-x" {
				t.Errorf("the agent does not carry its model: %+v", a)
			}
		case "plain":
			if a.Model != "" {
				t.Errorf("an agent without a model wears one: %+v", a)
			}
		}
	}
}

// TestAgentsCarryTheirImage: the agent page says which harness version an
// image carries, so the list and the page need the image the agent runs.
// It travels with the agent, the way its model does.
func TestAgentsCarryTheirImage(t *testing.T) {
	ts := newTestServer(t)
	if code := ts.do(http.MethodPut, "/api/harnesses", map[string]string{"yaml": okHarness}, nil); code != http.StatusOK {
		t.Fatalf("save: %d", code)
	}
	// A file edited outside the Control Center into something that is not
	// a harness: no spec, no image.
	bad := "kind: Harness\nmetadata: {name: half}\n"
	if err := os.MkdirAll(filepath.Join(ts.dir, "harnesses"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ts.dir, "harnesses", "half.yaml"), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Agents []AgentView `json:"agents"`
	}
	if code := ts.do(http.MethodGet, "/api/agents", nil, &out); code != http.StatusOK {
		t.Fatalf("GET /api/agents: %d", code)
	}
	if len(out.Agents) != 2 {
		t.Fatalf("agents: %+v", out.Agents)
	}
	for _, a := range out.Agents {
		switch a.Name {
		case "hello":
			// okHarness runs runtime claude-code with no image named: the
			// default gives it the claude-code image.
			if a.Image != "claude-code" {
				t.Errorf("the agent does not carry its image: %+v", a)
			}
		case "half":
			if a.Image != "" {
				t.Errorf("a broken harness wears an image: %+v", a)
			}
		}
	}
}

func TestAgentsCarryTheirSupervision(t *testing.T) {
	ts := newTestServer(t)
	for _, name := range []struct{ name, desc string }{{"boss", "watches"}, {"worker", "works"}} {
		if code := ts.do(http.MethodPut, "/api/harnesses",
			map[string]string{"yaml": harnessNamed(name.name, name.desc)}, nil); code != http.StatusOK {
			t.Fatalf("save %s: %d", name.name, code)
		}
	}
	now := time.Now().UTC()
	jobs := []runner.Job{
		{ID: "job-boss", Harness: "boss", State: runner.StateRunning, Created: now,
			Supervise: &runner.SuperviseState{Agents: []string{"worker"}, MaxPerDay: 3}},
		{ID: "job-worker", Harness: "worker", State: runner.StateRunning, Created: now, Supervisor: "boss"},
	}
	ts.addRunner(t, "local", fakeRunner(t, jobs, nil, nil))
	var out struct {
		Agents []AgentView `json:"agents"`
	}
	if code := ts.do(http.MethodGet, "/api/agents", nil, &out); code != http.StatusOK {
		t.Fatalf("agents: %d", code)
	}
	by := map[string]AgentView{}
	for _, a := range out.Agents {
		by[a.Name] = a
	}
	if by["boss"].Supervisor != "" || strings.Join(by["boss"].Agents, ",") != "worker" {
		t.Errorf("the supervisor view says %+v, want it holding worker and nobody above it", by["boss"])
	}
	if by["worker"].Supervisor != "boss" {
		t.Errorf("the agent view says it is supervised by %q, want boss", by["worker"].Supervisor)
	}
}

// TestAgentsEndpointCarriesTools pins that the agents list tells the Tools
// page what each agent asks the runner to install, so that page needs no
// second read of every harness file.
func TestAgentsEndpointCarriesTools(t *testing.T) {
	ts := newTestServer(t)
	yaml := "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: py, description: python work}\n" +
		"spec:\n  runtime: claude-code\n  prompt: hi\n  permissions:\n    tools:\n      install: [python3, py3-pip, curl]\n"
	if code := ts.do(http.MethodPut, "/api/harnesses", map[string]string{"yaml": yaml}, nil); code != http.StatusOK {
		t.Fatalf("save py: %d", code)
	}
	var out struct {
		Agents []AgentView `json:"agents"`
	}
	if code := ts.do(http.MethodGet, "/api/agents", nil, &out); code != http.StatusOK {
		t.Fatalf("GET /api/agents: %d", code)
	}
	if len(out.Agents) != 1 || strings.Join(out.Agents[0].Tools, ",") != "python3,py3-pip,curl" {
		t.Errorf("agents: %+v, want the install list on the agent", out.Agents)
	}
}
