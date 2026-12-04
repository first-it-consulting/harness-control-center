//go:build unix

package control

// The start paths that need a runner to answer: the fake runner listens
// on a Unix socket, so these run where the other runner tests run.

import (
	"net/http"
	"strings"
	"testing"
)

func TestOffConnectionRefusesEveryStartPath(t *testing.T) {
	ts := newTestServer(t)
	sock, r := startSessionRunnerJob(t)
	ts.addRunner(t, "loc", sock)
	ts.setProviders(t, offProviders)

	// The check says it before anyone confirms.
	var c Check
	if code := ts.do(http.MethodPost, "/api/check", yamlBody{YAML: atEndpoint("worker", "http://lab.lan:11434")}, &c); code != http.StatusOK {
		t.Fatalf("check: %d", code)
	}
	if c.OffConnection != "lab" || !strings.Contains(c.OffWhy, "switched off") {
		t.Errorf("the check stayed silent about the off connection: %+v", c)
	}
	if !strings.Contains(c.OffWhy, "edit the agent to use another connection") {
		t.Errorf("the sentence lost its way out: %q", c.OffWhy)
	}

	// A run is refused with the sentence, before the runner sees it.
	var out map[string]any
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "loc", YAML: atEndpoint("worker", "http://lab.lan:11434"), Confirmed: true}, &out); code != http.StatusConflict {
		t.Fatalf("run at an off connection: %d %v", code, out)
	}
	if got, _ := out["error"].(string); !strings.Contains(got, "worker uses the connection lab, which is switched off") {
		t.Errorf("run refused with %q", got)
	}
	if len(r.List()) != 0 {
		t.Errorf("the refused run reached the runner: %+v", r.List())
	}

	// The same harness at the connection that is on starts.
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "loc", YAML: atEndpoint("sibling", "https://api.anthropic.com"), Confirmed: true}, &out); code != http.StatusCreated {
		t.Fatalf("run at an on connection: %d %v", code, out)
	}

	// Adding a schedule is a start too.
	doc := atEndpoint("worker", "http://lab.lan:11434") + "  trigger: {schedule: '0 4 * * *'}\n"
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "loc", YAML: doc, Confirmed: true}, &out); code != http.StatusConflict {
		t.Errorf("schedule at an off connection: %d %v", code, out)
	}
	if _, ok := r.GetSchedule("any"); ok {
		t.Error("a schedule was added for an off connection")
	}

	// The phone's run-now names a saved harness and lands in s.run,
	// where the refusal lives: the stored harness is the refused one.
	if code := ts.do(http.MethodPut, "/api/harnesses", saveBody{YAML: atEndpoint("worker", "http://lab.lan:11434")}, nil); code != http.StatusOK {
		t.Fatalf("save: %d", code)
	}
	var hg struct{ Check Check }
	if code := ts.do(http.MethodGet, "/api/harnesses/worker", nil, &hg); code != http.StatusOK || hg.Check.OffConnection != "lab" {
		t.Errorf("the stored harness's check hides the off connection: %d %+v", code, hg)
	}
}

func TestOffConnectionSupervisorBundleRefused(t *testing.T) {
	ts := newTestServer(t)
	sock, r := startSessionRunnerJob(t)
	ts.addRunner(t, "loc", sock)
	ts.setProviders(t, offProviders)
	// The supervisor runs at the connection that is on; its member does
	// not. The bundle is refused as a whole - the supervisor's prompt
	// names its agents, so dropping one would start a different run.
	if code := ts.do(http.MethodPut, "/api/harnesses", saveBody{YAML: supHarness}, nil); code != http.StatusOK {
		t.Fatalf("save boss: %d", code)
	}
	member := strings.Replace(supAgent, "endpoint: 'https://api.anthropic.com'", "endpoint: 'http://lab.lan:11434'", 1)
	member = strings.Replace(member, "host: api.anthropic.com", "host: lab.lan, ports: [11434]", 1)
	member = strings.Replace(member, "network: {egress:", "network: {allowPrivateNetworks: true, egress:", 1)
	if code := ts.do(http.MethodPut, "/api/harnesses", saveBody{YAML: member}, nil); code != http.StatusOK {
		t.Fatalf("save worker: %d", code)
	}
	var c Check
	ts.do(http.MethodPost, "/api/check", yamlBody{YAML: supHarness}, &c)
	if c.OffConnection != "lab" || !strings.Contains(c.OffWhy, "worker") {
		t.Errorf("the supervisor's check does not name the member: %+v", c)
	}
	var out map[string]any
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "loc", YAML: supHarness, Confirmed: true, Supervises: &[]string{"worker"}}, &out); code != http.StatusConflict {
		t.Fatalf("supervisor with an off member: %d %v", code, out)
	}
	if got, _ := out["error"].(string); !strings.Contains(got, "worker uses the connection lab") {
		t.Errorf("refused with %q, want it to name the member", got)
	}
	if len(r.List()) != 0 {
		t.Errorf("the refused bundle reached the runner: %+v", r.List())
	}
	// A supervisor whose own model sits at the off connection is refused
	// for itself, named as itself.
	own := strings.Replace(supHarness, "endpoint: 'https://api.anthropic.com'", "endpoint: 'http://lab.lan:11434'", 1)
	own = strings.Replace(own, "host: api.anthropic.com", "host: lab.lan, ports: [11434]", 1)
	own = strings.Replace(own, "network: {egress:", "network: {allowPrivateNetworks: true, egress:", 1)
	if code := ts.do(http.MethodPost, "/api/runs", runRequest{Runner: "loc", YAML: own, Confirmed: true, Supervises: &[]string{"worker"}}, &out); code != http.StatusConflict {
		t.Fatalf("supervisor at an off connection: %d %v", code, out)
	}
	if got, _ := out["error"].(string); !strings.Contains(got, "boss uses the connection lab") {
		t.Errorf("refused with %q, want it to name the supervisor", got)
	}
}
