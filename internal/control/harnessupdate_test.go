package control

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
)

// httptestServer answers body to every registry request.
func httptestServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The two sums the update packument carries: the one the runner already has
// and the one the registry names as newest.
var (
	oldSum = "sha512-" + "C" + strings.Repeat("D", 85) + "=="
	newSum = "sha512-" + "A" + strings.Repeat("B", 85) + "=="
)

// updatePackument is a packument with two releases: 2.1.353 (the one an
// image carries) and 2.1.354 (the newest), each with its own integrity.
var updatePackument = `{"dist-tags":{"latest":"2.1.354"},"time":{"2.1.354":"2026-12-20T10:00:00.000Z"},` +
	`"versions":{"2.1.353":{"dist":{"integrity":"` + oldSum + `"}},"2.1.354":{"dist":{"integrity":"` + newSum + `"}}}}`

// A server: is a Linux/KVM host, whose images install-runner.sh builds over
// ssh; anything else updates over the runner's own API.
func TestHarnessUpdateRoute(t *testing.T) {
	for target, want := range map[string]string{
		"server:hcc-dev":  "ssh",
		"server:agent-01": "ssh",
		"":                "api",
		"mac":             "api",
		"serverx:hcc-dev": "api",
	} {
		if got := harnessUpdateRoute(target); got != want {
			t.Errorf("target %q routes to %q, want %q", target, got, want)
		}
	}
}

// The endpoint is a mutating call: it takes the harness, the runner and the
// action, and refuses everything else before anything runs.
func TestHarnessCatalogUpdateValidation(t *testing.T) {
	ts := newTestServer(t)
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "agent", SSH: "host"}, nil)
	for _, tc := range []struct {
		name string
		body any
		code int
	}{
		{"unknown harness", map[string]any{"runner": "agent", "action": "update"}, http.StatusNotFound},
		{"unknown runner", map[string]any{"runner": "nope", "action": "update"}, http.StatusNotFound},
		{"no runner named", map[string]any{"action": "update"}, http.StatusNotFound},
		{"bad action", map[string]any{"runner": "agent", "action": "sideways"}, http.StatusBadRequest},
		{"no action", map[string]any{"runner": "agent"}, http.StatusBadRequest},
		{"an unknown field", map[string]any{"runner": "agent", "action": "update", "url": "https://evil.example"}, http.StatusBadRequest},
	} {
		path := "/api/harness-catalog/claude-code/update"
		if tc.name == "unknown harness" {
			path = "/api/harness-catalog/nope/update"
		}
		if code := ts.do(http.MethodPost, path, tc.body, nil); code != tc.code {
			t.Errorf("%s: %d, want %d", tc.name, code, tc.code)
		}
	}
	// The same guards as every other mutating call: a request from another
	// origin, and one that is not JSON.
	rec := ts.raw(http.MethodPost, "/api/harness-catalog/claude-code/update", `{"runner":"agent","action":"update"}`, map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusForbidden {
		t.Errorf("no Origin: %d, want 403", rec.Code)
	}
	rec = ts.raw(http.MethodPost, "/api/harness-catalog/claude-code/update", `{"runner":"agent","action":"update"}`, map[string]string{"Origin": "http://" + host})
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("no Content-Type: %d, want 415", rec.Code)
	}
}

// An update over ssh runs the runner's own install-runner.sh in its update
// mode: the image, the version and the integrity the registry named, and
// the guest the image carries. A rollback builds nothing.
func TestHarnessUpdateOverSSH(t *testing.T) {
	srv := httptestServer(t, updatePackument)
	pointRegistry(t, srv.URL+"/")

	ts := newTestServer(t)
	fake := &fakeInstallCommands{}
	ts.s.installs.findSource = func() (string, error) { return "/src/hcc", nil }
	ts.s.installs.runCommand = fake.run
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "agent", SSH: "host"}, nil)

	var out runnerInstallState
	if code := ts.do(http.MethodPost, "/api/harness-catalog/claude-code/update", map[string]any{"runner": "agent", "action": "update"}, &out); code != http.StatusAccepted {
		t.Fatalf("update: %d %v", code, out)
	}
	st := waitRunnerInstall(t, ts, "agent")
	if st.Error != "" {
		t.Fatalf("the update failed: %s", st.Error)
	}
	remote := updateRemoteCommand(fake.all())
	for _, want := range []string{"HCC_UPDATE_IMAGE=claude-code", "CC_VERSION=2.1.354", "CC_INTEGRITY=" + newSum, "HCC_GUEST_BIN=./hcc-guest-linux-amd64", "install-runner.sh"} {
		if !strings.Contains(remote, want) {
			t.Errorf("the remote command lacks %q: %s", want, remote)
		}
	}
	if strings.Contains(remote, "HCC_ROLLBACK") {
		t.Errorf("an update asks for a rollback: %s", remote)
	}
	var guest, uploaded int
	for _, c := range fake.all() {
		if c.name == "go" && len(c.args) > 0 && c.args[len(c.args)-1] == "./cmd/hcc-guest" {
			guest++
		}
		// The build reads the image's own files, so they go with it.
		if c.name == "scp" && strings.Contains(strings.Join(c.args, " "), filepath.Join("deploy", "images")) {
			uploaded++
		}
	}
	if guest != 1 || uploaded != 1 {
		t.Errorf("the guest was built %d times and the image files uploaded %d times, want 1 and 1", guest, uploaded)
	}

	// A rollback builds nothing, so it is watched with a fresh recorder.
	rollbackFake := &fakeInstallCommands{}
	ts.s.installs.runCommand = rollbackFake.run
	if code := ts.do(http.MethodPost, "/api/harness-catalog/claude-code/update", map[string]any{"runner": "agent", "action": "rollback"}, &out); code != http.StatusAccepted {
		t.Fatalf("rollback: %d %v", code, out)
	}
	if st := waitRunnerInstall(t, ts, "agent"); st.Error != "" {
		t.Fatalf("the rollback failed: %s", st.Error)
	}
	remote = updateRemoteCommand(rollbackFake.all())
	for _, want := range []string{"HCC_UPDATE_IMAGE=claude-code", "HCC_ROLLBACK=1"} {
		if !strings.Contains(remote, want) {
			t.Errorf("the rollback command lacks %q: %s", want, remote)
		}
	}
	if strings.Contains(remote, "CC_VERSION") || strings.Contains(remote, "CC_INTEGRITY") {
		t.Errorf("a rollback names a version: %s", remote)
	}
	for _, c := range rollbackFake.all() {
		if c.name == "go" {
			t.Errorf("a rollback built something: %v", c.args)
		}
	}

	// Without the checkout there is no script to run, and the update says
	// so instead of running something else.
	ts.s.installs.findSource = func() (string, error) { return "", errors.New("needs the hcc source checkout") }
	if code := ts.do(http.MethodPost, "/api/harness-catalog/claude-code/update", map[string]any{"runner": "agent", "action": "update"}, &out); code != http.StatusAccepted {
		t.Fatalf("start: %d %v", code, out)
	}
	if st := waitRunnerInstall(t, ts, "agent"); !strings.Contains(st.Error, "no install script") {
		t.Errorf("state = %+v", st)
	}
}

// updateRemoteCommand is the remote script the installer ran, if any.
func updateRemoteCommand(cmds []recordedCommand) string {
	for _, c := range cmds {
		if a := strings.Join(c.args, " "); c.name == "ssh" && strings.Contains(a, "install-runner.sh") {
			return a
		}
	}
	return ""
}

// A runner reached over its API updates there: the Control Center sends the
// registry's version and integrity, and a runner that cannot build an image
// says so instead of answering as if it had.
func TestHarnessUpdateOverAPI(t *testing.T) {
	srv := httptestServer(t, updatePackument)
	pointRegistry(t, srv.URL+"/")

	ts := newTestServer(t)
	sock := startRunnerTuned(t, func(c runner.Config) runner.Config {
		c.HarnessBuilder = func(string, string, string, bool) ([]runner.HarnessVersion, string, error) {
			return []runner.HarnessVersion{{Name: "claude-code", Version: "2.1.354"}}, "staging", nil
		}
		c.HarnessSwap = func(string, string) error { return nil }
		c.Harnesses = map[string][]runner.HarnessVersion{"claude-code": {{Name: "claude-code", Version: "2.1.353"}}}
		return c
	})
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "mac", Socket: sock}, nil)

	var out map[string]any
	// The rollback comes first: the runner carries 2.1.353, and the update
	// below would leave it carrying the newest release instead.
	if code := ts.do(http.MethodPost, "/api/harness-catalog/claude-code/update", map[string]any{"runner": "mac", "action": "rollback"}, &out); code != http.StatusAccepted {
		t.Fatalf("rollback: %d %v", code, out)
	}
	if out["version"] != "2.1.353" {
		t.Errorf("the rollback names %v, want the version the runner carries", out["version"])
	}
	if code := ts.do(http.MethodPost, "/api/harness-catalog/claude-code/update", map[string]any{"runner": "mac", "action": "update"}, &out); code != http.StatusAccepted {
		t.Fatalf("update: %d %v", code, out)
	}
	if out["state"] != runner.HarnessUpdateBuilding || out["version"] != "2.1.354" {
		t.Errorf("the answer is %+v", out)
	}
}

// A runner that reports no version cannot be rolled back: the Control
// Center says so instead of guessing one.
func TestHarnessUpdateRollbackWithoutAVersion(t *testing.T) {
	srv := httptestServer(t, updatePackument)
	pointRegistry(t, srv.URL+"/")

	ts := newTestServer(t)
	sock := startRunner(t)
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "mac", Socket: sock}, nil)
	var out map[string]any
	if code := ts.do(http.MethodPost, "/api/harness-catalog/claude-code/update", map[string]any{"runner": "mac", "action": "rollback"}, &out); code != http.StatusConflict {
		t.Fatalf("rollback without a version: %d %v", code, out)
	}
	// The same runner updates over its API only if it can build: one that
	// cannot says 501, the runner's own answer.
	if code := ts.do(http.MethodPost, "/api/harness-catalog/claude-code/update", map[string]any{"runner": "mac", "action": "update"}, &out); code != http.StatusNotImplemented {
		t.Fatalf("update without a builder: %d %v", code, out)
	}
}

func TestRegistryIntegrityFor(t *testing.T) {
	srv := httptestServer(t, updatePackument)
	pointRegistry(t, srv.URL+"/")
	got, err := registryIntegrityFor("@anthropic-ai/claude-code", "2.1.353")
	if err != nil || got != oldSum {
		t.Fatalf("integrity of 2.1.353: %q %v", got, err)
	}
	if _, err := registryIntegrityFor("@anthropic-ai/claude-code", "9.9.9"); err == nil {
		t.Error("a version the registry does not have answers an integrity")
	}
}
