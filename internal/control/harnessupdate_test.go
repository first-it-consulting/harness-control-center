package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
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
	sayInfo(t, ts, RunnerRef{Name: "agent", SSH: "host"})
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

// updateFake is a runner host and a runner in one: it records, in order,
// what an update does - the stages it runs over ssh and the holds it puts
// on the runner - so a test reads the sequence off it instead of guessing
// from the log.
type updateFake struct {
	mu     sync.Mutex
	events []string
	// jobs is how many jobs the runner says still boot from the image; the
	// wait records every answer that is not zero and then ends.
	jobs func() int
	// failStage is the ssh stage that fails, and exit96 makes it fail the
	// way a host whose sudo has no cached credentials does.
	failStage string
	exit96    bool
}

func (f *updateFake) record(e string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, e)
}

func (f *updateFake) all() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.events...)
}

// runCommand is the installer's runCommand: the guest build, the upload and
// each stage of the script, in the order they run.
func (f *updateFake) runCommand(_ context.Context, _, name string, args, _ []string, _ []byte, out io.Writer) error {
	joined := strings.Join(args, " ")
	switch {
	case name == "go":
		f.record("build-guest")
	case name == "ssh" && strings.Contains(joined, "mktemp"):
		_, _ = fmt.Fprintln(out, fakeRemoteDir)
	case name == "scp":
		f.record("upload")
	case name == "ssh":
		stage := updateStageOf(joined)
		f.record("stage:" + stage)
		if f.failStage != "" && stage == f.failStage {
			if f.exit96 {
				return exit96Error()
			}
			return errors.New("fake failure")
		}
	default:
		_, _ = fmt.Fprintf(out, "%s finished\n", name)
	}
	return nil
}

// updateStageOf is the stage a remote script asks for.
func updateStageOf(joined string) string {
	const key = "HCC_UPDATE_STAGE="
	i := strings.Index(joined, key)
	if i < 0 {
		return "none"
	}
	stage := joined[i+len(key):]
	if j := strings.IndexAny(stage, " \\'\""); j >= 0 {
		stage = stage[:j]
	}
	return stage
}

func (f *updateFake) hold(context.Context, string, string) error {
	f.record("hold")
	return nil
}

func (f *updateFake) state(_ context.Context, _, _ string) (runner.ImageHold, error) {
	n := 0
	if f.jobs != nil {
		n = f.jobs()
	}
	if n > 0 {
		f.record("wait")
	}
	return runner.ImageHold{Held: true, Jobs: n}, nil
}

func (f *updateFake) release(context.Context, string, string) error {
	f.record("release")
	return nil
}

// wire points a test server's installer at the fake, both the ssh side and
// the runner's hold.
// infoSocket answers the runner's /v1/info over a unix socket: a test that
// cannot spawn ssh can still tell the update the runner's architecture.
func infoSocket(t *testing.T) string {
	t.Helper()
	// A short path: the unix socket's limit is the length of its whole
	// path, and the test's temp dir is already long.
	path := filepath.Join(os.TempDir(), fmt.Sprintf("hccinf%d.sock", time.Now().UnixNano()))
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(path) })
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/info" {
			_ = json.NewEncoder(w).Encode(runner.Status{Target: "server:host", Arch: "amd64"})
			return
		}
		http.NotFound(w, r)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return path
}

// sayInfo gives an ssh runner's door a test double that answers /v1/info.
func sayInfo(t *testing.T, ts *testServer, ref RunnerRef) {
	t.Helper()
	ts.s.clients[ref] = runnerd.NewUnixClient(infoSocket(t))
}

func (f *updateFake) wire(ts *testServer) {
	ts.s.installs.findSource = func() (string, error) { return "/src/hcc", nil }
	ts.s.installs.runCommand = f.runCommand
	ts.s.installs.holdImage = f.hold
	ts.s.installs.imageHold = f.state
	ts.s.installs.releaseImage = f.release
	ts.s.installs.holdPoll = time.Millisecond
	ts.s.installs.updateTimeout = 5 * time.Second
}

// An update over ssh builds the image first, alongside any job the runner
// has, and only then holds it, waits for its jobs and swaps: the build is
// the minutes-long part, and only the swap disturbs the jobs.
func TestHarnessUpdateSSHOrder(t *testing.T) {
	srv := httptestServer(t, updatePackument)
	pointRegistry(t, srv.URL+"/")

	ts := newTestServer(t)
	// The runner answers 2 jobs on the first ask and none after: the wait
	// runs once and the swap follows.
	asks := 0
	fake := &updateFake{jobs: func() int {
		asks++
		if asks == 1 {
			return 2
		}
		return 0
	}}
	fake.wire(ts)
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "agent", SSH: "host"}, nil)
	sayInfo(t, ts, RunnerRef{Name: "agent", SSH: "host"})

	var out runnerInstallState
	if code := ts.do(http.MethodPost, "/api/harness-catalog/claude-code/update", map[string]any{"runner": "agent", "action": "update"}, &out); code != http.StatusAccepted {
		t.Fatalf("update: %d %v", code, out)
	}
	st := waitRunnerInstall(t, ts, "agent")
	if st.Error != "" {
		t.Fatalf("the update failed: %s", st.Error)
	}
	// Each stage uploads the script itself: the host keeps no copy. The
	// hold is renewed before every ask, because a hold is a lease: neither
	// the wait nor the swap after the last answer may outlive it.
	want := []string{"build-guest", "upload", "stage:build", "hold", "hold", "wait", "hold", "upload", "stage:swap", "release"}
	if got := fake.all(); !slices.Equal(got, want) {
		t.Errorf("the update ran %v, want %v", got, want)
	}
	// The wait is visible while it waits: the count the runner answered.
	if !slices.Contains(st.Log, "Waiting for 2 running jobs to finish…") {
		t.Errorf("the log never said it waits: %q", st.Log)
	}
}

// The hold comes off on every path out of an update: a stage that fails,
// and a wait that runs out of time. A hold left on a runner would queue
// every job that image runs for ever.
func TestHarnessUpdateSSHReleasesOnFailure(t *testing.T) {
	srv := httptestServer(t, updatePackument)
	pointRegistry(t, srv.URL+"/")

	ts := newTestServer(t)
	fake := &updateFake{failStage: "swap"}
	fake.wire(ts)
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "agent", SSH: "host"}, nil)
	sayInfo(t, ts, RunnerRef{Name: "agent", SSH: "host"})

	var out runnerInstallState
	if code := ts.do(http.MethodPost, "/api/harness-catalog/claude-code/update", map[string]any{"runner": "agent", "action": "update"}, &out); code != http.StatusAccepted {
		t.Fatalf("update: %d %v", code, out)
	}
	st := waitRunnerInstall(t, ts, "agent")
	if !strings.Contains(st.Error, "fake failure") {
		t.Fatalf("the update failed with %q, not the stage's error", st.Error)
	}
	if got := fake.all(); len(got) == 0 || got[len(got)-1] != "release" {
		t.Errorf("a failed update left the hold on: %v", got)
	}

	// A runner whose jobs never end: the wait runs out of time, and the
	// hold still comes off.
	ts2 := newTestServer(t)
	stuck := &updateFake{jobs: func() int { return 1 }}
	stuck.wire(ts2)
	ts2.s.installs.updateTimeout = 50 * time.Millisecond
	ts2.do(http.MethodPost, "/api/runners", RunnerRef{Name: "agent", SSH: "host"}, nil)
	sayInfo(t, ts2, RunnerRef{Name: "agent", SSH: "host"})
	if code := ts2.do(http.MethodPost, "/api/harness-catalog/claude-code/update", map[string]any{"runner": "agent", "action": "update"}, &out); code != http.StatusAccepted {
		t.Fatalf("update: %d %v", code, out)
	}
	st = waitRunnerInstall(t, ts2, "agent")
	if !strings.Contains(st.Error, "waiting for the jobs") {
		t.Fatalf("the update failed with %q, not the wait running out", st.Error)
	}
	if got := stuck.all(); len(got) == 0 || got[len(got)-1] != "release" {
		t.Errorf("a timed-out update left the hold on: %v", got)
	}
}

// TestHelperProcess is not a test: it is the process the fake host runs to
// answer a stage with a real exit code, as the runner host's script does.
func TestHelperProcess(_ *testing.T) {
	if os.Getenv("HCC_FAKE_EXIT") == "" {
		return
	}
	os.Exit(sudoPasswordExit)
}

// exit96Error is a real *exec.ExitError with the code the runner host's
// script exits with when sudo has no cached credentials: the mapping reads
// the code off it, and a plain error cannot carry one.
func exit96Error() error {
	cmd := exec.Command(os.Args[0], "-test.run=TestHelperProcess")
	cmd.Env = append(os.Environ(), "HCC_FAKE_EXIT=1")
	err := cmd.Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != sudoPasswordExit {
		panic("the helper process did not exit " + strconv.Itoa(sudoPasswordExit))
	}
	return err
}

// An update whose runner cannot be held does not swap: it would end the
// jobs running under it, which is the one thing the hold is for.
// "No jobs" from a runner that holds nothing (it restarted and forgot) is no
// leave to swap: a job could start under it.
func TestHarnessUpdateSSHNeedsTheHoldToSwap(t *testing.T) {
	m := newRunnerInstaller()
	m.holdPoll = time.Millisecond
	holds, asks := 0, 0
	m.holdImage = func(context.Context, string, string) error { holds++; return nil }
	m.imageHold = func(context.Context, string, string) (runner.ImageHold, error) {
		asks++
		return runner.ImageHold{Held: asks >= 3}, nil
	}
	if err := m.waitImage(t.Context(), RunnerRef{Name: "agent", SSH: "host"}, &runnerInstallState{}, "claude-code"); err != nil {
		t.Fatal(err)
	}
	if asks != 3 || holds != 3 {
		t.Errorf("the swap was let go after %d asks and %d holds, want 3 and 3", asks, holds)
	}
}

func TestHarnessUpdateSSHWithoutAHold(t *testing.T) {
	srv := httptestServer(t, updatePackument)
	pointRegistry(t, srv.URL+"/")

	ts := newTestServer(t)
	fake := &updateFake{}
	fake.wire(ts)
	ts.s.installs.holdImage = func(context.Context, string, string) error { return errUnreachable }
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "agent", SSH: "host"}, nil)
	sayInfo(t, ts, RunnerRef{Name: "agent", SSH: "host"})

	var out runnerInstallState
	if code := ts.do(http.MethodPost, "/api/harness-catalog/claude-code/update", map[string]any{"runner": "agent", "action": "update"}, &out); code != http.StatusAccepted {
		t.Fatalf("update: %d %v", code, out)
	}
	st := waitRunnerInstall(t, ts, "agent")
	if !strings.Contains(st.Error, "hold claude-code") {
		t.Fatalf("the update failed with %q, not the hold it could not put on", st.Error)
	}
	for _, e := range fake.all() {
		if e == "stage:swap" {
			t.Errorf("the image was swapped without a hold: %v", fake.all())
		}
	}
}

// A runner host whose sudo has no cached credentials says so in words: the
// script's exit code 96 never reaches a person as a number.
func TestHarnessUpdateSSHNeedsAPassword(t *testing.T) {
	srv := httptestServer(t, updatePackument)
	pointRegistry(t, srv.URL+"/")

	ts := newTestServer(t)
	fake := &updateFake{failStage: "build", exit96: true}
	fake.wire(ts)
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "agent", SSH: "host"}, nil)
	sayInfo(t, ts, RunnerRef{Name: "agent", SSH: "host"})

	var out runnerInstallState
	if code := ts.do(http.MethodPost, "/api/harness-catalog/claude-code/update", map[string]any{"runner": "agent", "action": "update"}, &out); code != http.StatusAccepted {
		t.Fatalf("update: %d %v", code, out)
	}
	st := waitRunnerInstall(t, ts, "agent")
	if st.Error != sudoPasswordMsg {
		t.Errorf("the failure wears %q, want %q", st.Error, sudoPasswordMsg)
	}
	if strings.Contains(st.Error, "96") {
		t.Errorf("the exit code reached the person: %q", st.Error)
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
	f := &updateFake{}
	f.wire(ts)
	ts.s.installs.runCommand = fake.run
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "agent", SSH: "host"}, nil)
	sayInfo(t, ts, RunnerRef{Name: "agent", SSH: "host"})

	var out runnerInstallState
	if code := ts.do(http.MethodPost, "/api/harness-catalog/claude-code/update", map[string]any{"runner": "agent", "action": "update"}, &out); code != http.StatusAccepted {
		t.Fatalf("update: %d %v", code, out)
	}
	st := waitRunnerInstall(t, ts, "agent")
	if st.Error != "" {
		t.Fatalf("the update failed: %s", st.Error)
	}
	remote := updateRemoteCommand(fake.all())
	for _, want := range []string{"HCC_UPDATE_IMAGE=claude-code", "HCC_UPDATE_STAGE=build", "CC_VERSION=2.1.354", "CC_INTEGRITY=" + newSum, "HCC_GUEST_BIN=./hcc-guest-linux-amd64", "install-runner.sh"} {
		if !strings.Contains(remote, want) {
			t.Errorf("the remote command lacks %q: %s", want, remote)
		}
	}
	if strings.Contains(remote, "HCC_ROLLBACK") {
		t.Errorf("an update asks for a rollback: %s", remote)
	}
	// The swap is its own stage, and it names no version.
	swap := updateStageCommand(fake.all(), "swap")
	for _, want := range []string{"HCC_UPDATE_IMAGE=claude-code", "HCC_UPDATE_STAGE=swap", "install-runner.sh"} {
		if !strings.Contains(swap, want) {
			t.Errorf("the swap command lacks %q: %s", want, swap)
		}
	}
	if strings.Contains(swap, "CC_VERSION") || strings.Contains(swap, "CC_INTEGRITY") || strings.Contains(swap, "HCC_GUEST_BIN") {
		t.Errorf("the swap names a version: %s", swap)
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
	remote = updateStageCommand(rollbackFake.all(), "rollback")
	for _, want := range []string{"HCC_UPDATE_IMAGE=claude-code", "HCC_UPDATE_STAGE=rollback", "HCC_ROLLBACK=1"} {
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
	return updateStageCommand(cmds, "")
}

// updateStageCommand is the remote script the installer ran for one stage.
func updateStageCommand(cmds []recordedCommand, stage string) string {
	for _, c := range cmds {
		a := strings.Join(c.args, " ")
		if c.name != "ssh" || !strings.Contains(a, "install-runner.sh") {
			continue
		}
		if stage == "" || updateStageOf(a) == stage {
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
	// The event log names the owner the Control Center passed, not "": the
	// log says who moved the image.
	var events []any
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(events) == 0 {
		out = map[string]any{}
		if code := ts.do(http.MethodGet, "/api/runners/mac", nil, &out); code != http.StatusOK {
			t.Fatalf("runner status: %d", code)
		}
		st, _ := out["status"].(map[string]any)
		events, _ = st["harnessUpdateEvents"].([]any)
		if len(events) == 0 {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if len(events) == 0 {
		t.Fatal("the update left no event")
	}
	e, _ := events[len(events)-1].(map[string]any)
	if e["by"] != "owner" {
		t.Errorf("the event names %v, want the owner", e["by"])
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

// A rebuild builds the version the image already carries: an image change
// (the effort and max-turns init) needs the same version built again, and
// the runner keeps the current image as .prev. The Control Center sends the
// installed version and the integrity the registry names for it - never the
// newest release's - and the runner's door hears "update", because it knows
// no third action.
func TestHarnessUpdateRebuildsTheInstalledVersion(t *testing.T) {
	srv := httptestServer(t, updatePackument)
	pointRegistry(t, srv.URL+"/")

	ts := newTestServer(t)
	built := make(chan string, 1)
	sock := startRunnerTuned(t, func(c runner.Config) runner.Config {
		c.HarnessBuilder = func(_, version, integrity string, rollback bool) ([]runner.HarnessVersion, string, error) {
			select {
			case built <- version + " " + integrity + " rollback=" + strconv.FormatBool(rollback):
			default:
			}
			return []runner.HarnessVersion{{Name: "claude-code", Version: version}}, "staging", nil
		}
		c.HarnessSwap = func(string, string) error { return nil }
		c.Harnesses = map[string][]runner.HarnessVersion{"claude-code": {{Name: "claude-code", Version: "2.1.353"}}}
		return c
	})
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "mac", Socket: sock}, nil)

	var out map[string]any
	if code := ts.do(http.MethodPost, "/api/harness-catalog/claude-code/update", map[string]any{"runner": "mac", "action": "rebuild"}, &out); code != http.StatusAccepted {
		t.Fatalf("rebuild: %d %v", code, out)
	}
	if out["version"] != "2.1.353" {
		t.Errorf("the rebuild names %v, want the version the runner carries", out["version"])
	}
	select {
	case got := <-built:
		f := strings.Split(got, " ")
		if len(f) != 3 || f[0] != "2.1.353" || f[2] != "rollback=false" {
			t.Errorf("the build ran as %q, want the installed version and no rollback", got)
		}
		if len(f) == 3 && f[1] != oldSum {
			t.Errorf("the build ran with %q, want the integrity the registry names for 2.1.353", f[1])
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the rebuild never reached the builder")
	}
	// An action that is not one of the three is refused, not passed on.
	if code := ts.do(http.MethodPost, "/api/harness-catalog/claude-code/update", map[string]any{"runner": "mac", "action": "rebuild-later"}, &out); code != http.StatusBadRequest {
		t.Errorf("an unknown action answered %d, want 400", code)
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

// The update sends the platform package's integrity, not the main
// package's: the build fetches the platform tarball and refuses the main
// package's checksum. Both architectures are covered, because the platform
// package follows the architecture the runner reports.
func TestHarnessUpdateSendsPlatformIntegrity(t *testing.T) {
	armSum := "sha512-" + strings.Repeat("A", 86) + "=="
	x64Sum := "sha512-" + strings.Repeat("B", 86) + "=="
	pack := func(sum string) string {
		return `{"dist-tags":{"latest":"2.1.354"},"time":{"2.1.354":"2026-12-20T10:00:00.000Z"},` +
			`"versions":{"2.1.353":{"dist":{"integrity":"` + oldSum + `"}},"2.1.354":{"dist":{"integrity":"` + sum + `"}}}}`
	}
	packs := map[string]string{
		"/@anthropic-ai/claude-code":                  pack(newSum),
		"/@anthropic-ai/claude-code-linux-arm64-musl": pack(armSum),
		"/@anthropic-ai/claude-code-linux-x64-musl":   pack(x64Sum),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p, ok := packs[r.URL.Path]; ok {
			_, _ = io.WriteString(w, p)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	pointRegistry(t, srv.URL+"/")

	ts := newTestServer(t)
	for _, c := range []struct{ runner, arch, want string }{
		{"mac-x64", "amd64", x64Sum},
		{"mac-arm", "arm64", armSum},
	} {
		got := make(chan string, 4)
		sock := startRunnerTuned(t, func(cfg runner.Config) runner.Config {
			cfg.Arch = c.arch
			cfg.HarnessBuilder = func(_ string, version, integrity string, _ bool) ([]runner.HarnessVersion, string, error) {
				got <- integrity
				return []runner.HarnessVersion{{Name: "claude-code", Version: version}}, "staging", nil
			}
			cfg.HarnessSwap = func(string, string) error { return nil }
			return cfg
		})
		ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: c.runner, Socket: sock}, nil)
		var out map[string]any
		if code := ts.do(http.MethodPost, "/api/harness-catalog/claude-code/update",
			map[string]any{"runner": c.runner, "action": "update"}, &out); code != http.StatusAccepted {
			t.Fatalf("%s: %d %v", c.runner, code, out)
		}
		select {
		case i := <-got:
			if i != c.want {
				t.Fatalf("%s: the update sent %q, want the platform package's %q", c.runner, i, c.want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: the builder never ran", c.runner)
		}
	}
}
