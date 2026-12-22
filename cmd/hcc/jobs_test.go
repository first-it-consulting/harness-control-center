package main

import (
	"archive/tar"
	"bytes"
	"context"
	"flag"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/local"
	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
)

type cliProvider struct{}

// cliNoProxy stands where the egress proxy would: the CLI tests never let
// a guest actually reach anything.
type cliNoProxy struct{}

func (cliNoProxy) Serve(context.Context, net.Listener) error { return nil }

func (cliProvider) Name() string { return "test" }

// Run exits at once, except for harnesses with memoryMiB 256, which run
// until stopped.
func (cliProvider) Run(ctx context.Context, s sandbox.Spec, console io.Writer) (sandbox.Result, error) {
	_, _ = io.WriteString(console, "HCC-GUEST-UP\n\x1b]52;c;cm0gLXJmIH4=\x07\n")
	if s.MemoryMiB == 256 {
		<-ctx.Done()
		return sandbox.Result{Outcome: sandbox.OutcomeKilled}, nil
	}
	if s.Collect != nil {
		// One file, and a symlink whose name tries to drive the terminal.
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		_ = tw.WriteHeader(&tar.Header{Name: "fib.txt", Typeflag: tar.TypeReg, Size: 3, Mode: 0o644})
		_, _ = tw.Write([]byte("1 1"))
		_ = tw.WriteHeader(&tar.Header{Name: "evil\x1b]0;pwned\x07", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"})
		_ = tw.Close()
		if err := s.Collect(&buf); err != nil {
			return sandbox.Result{Outcome: sandbox.OutcomeFailed}, err
		}
	}
	return sandbox.Result{Outcome: sandbox.OutcomeExited}, nil
}

// startTestRunner runs a daemon with a fake provider and returns its socket.
func startTestRunner(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Unix sockets")
	}
	dir, err := os.MkdirTemp("/tmp", "hcc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	r, err := runner.New(runner.Config{
		Provider: cliProvider{},
		Images:   []string{"base", "claude-code"},
		Egress: func(runner.EgressJob) (sandbox.Proxy, error) {
			return cliNoProxy{}, nil
		},
		Console: runnerd.ConsoleFunc(filepath.Join(dir, "state"), log),
		Results: runnerd.ResultsFunc(filepath.Join(dir, "state")),
	})
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "runner.sock")
	l, err := runnerd.Listen(sock, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = runnerd.NewServer(r, filepath.Join(dir, "state"), log).Serve(ctx, l); close(done) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("runner did not stop")
		}
	})
	return sock
}

func TestRunWithYes(t *testing.T) {
	sock := startTestRunner(t)
	code, out, errOut := runCLI("run", "../../examples/hello-offline.yaml", "--yes", "--console", "--socket", sock)
	if code != exitOK {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	for _, want := range []string{"Risk: safe", "Started job job-", "running", "succeeded after", "--- console ---", "HCC-GUEST-UP"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	code, out, _ = runCLI("jobs", "--socket", sock)
	if code != exitOK || !strings.Contains(out, "hello-offline") || !strings.Contains(out, "succeeded") {
		t.Errorf("jobs: %d\n%s", code, out)
	}
}

func TestRunAsksForConfirmation(t *testing.T) {
	sock := startTestRunner(t)
	code, out, _ := runCLIWithInput("n\n", "run", "--socket", sock, "../../examples/hello-offline.yaml")
	if code != exitOK || !strings.Contains(out, "Start this harness on this computer? [y/N]") || !strings.Contains(out, "Not started.") {
		t.Errorf("declined: %d\n%s", code, out)
	}
	if _, jobs, _ := runCLI("jobs", "--socket", sock); !strings.Contains(jobs, "No jobs.") {
		t.Errorf("declined run created a job:\n%s", jobs)
	}
	code, out, _ = runCLIWithInput("y\n", "run", "--socket", sock, "../../examples/hello-offline.yaml")
	if code != exitOK || !strings.Contains(out, "succeeded") {
		t.Errorf("accepted: %d\n%s", code, out)
	}
}

func TestRunWithoutTerminalNeedsYes(t *testing.T) {
	sock := startTestRunner(t)
	f, err := os.Open("../../examples/hello-offline.yaml") // a regular file, not a terminal
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out, errOut strings.Builder
	code := run([]string{"run", "--socket", sock, "../../examples/hello-offline.yaml"}, f, &out, &errOut)
	if code != exitUsage || !strings.Contains(errOut.String(), "pass --yes") {
		t.Errorf("exit %d, stderr %q", code, errOut.String())
	}
}

func TestRunWithDevNullNeedsYes(t *testing.T) {
	sock := startTestRunner(t)
	devnull, err := os.Open(os.DevNull) // a character device, but not a terminal
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close()
	var out, errOut strings.Builder
	code := run([]string{"run", "--socket", sock, "../../examples/hello-offline.yaml"}, devnull, &out, &errOut)
	if code != exitUsage || !strings.Contains(errOut.String(), "pass --yes") || strings.Contains(out.String(), "[y/N]") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
}

func TestRunRejectedByRunner(t *testing.T) {
	sock := startTestRunner(t)
	// A schedule for another target, needing tools this runner cannot
	// install yet.
	code, _, errOut := runCLI("run", "--yes", "--socket", sock, "../../examples/nightly-dependency-bump.yaml")
	if code != exitInvalid || !strings.Contains(errOut, "not scheduled") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}

func TestKillResumeLogs(t *testing.T) {
	sock := startTestRunner(t)
	if code, out, _ := runCLI("kill", "--socket", sock); code != exitOK || !strings.Contains(out, "Kill switch engaged") {
		t.Errorf("kill: %d %q", code, out)
	}
	if code, _, errOut := runCLI("run", "--yes", "--socket", sock, "../../examples/hello-offline.yaml"); code != exitInvalid || !strings.Contains(errOut, "kill switch") {
		t.Errorf("run while killed: %d %q", code, errOut)
	}
	if code, out, _ := runCLI("resume", "--socket", sock); code != exitOK || !strings.Contains(out, "accepts jobs again") {
		t.Errorf("resume: %d %q", code, out)
	}
	if code, _, errOut := runCLI("logs", "--socket", sock, "../escape"); code != exitInvalid || !strings.Contains(errOut, "invalid id") {
		t.Errorf("logs with bad id: %d %q", code, errOut)
	}
}

func TestUnreachableRunner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix sockets")
	}
	code, _, errOut := runCLI("jobs", "--socket", "/nonexistent/runner.sock")
	if code != exitInvalid || !strings.Contains(errOut, "runner unreachable") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}

func TestSSHHostInjectionRejected(t *testing.T) {
	code, _, errOut := runCLI("jobs", "--ssh", "-oProxyCommand=touch /tmp/x")
	if code != exitUsage || !strings.Contains(errOut, "invalid ssh host") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}

func TestServeRefusesBadConfig(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root")
	}
	code, _, errOut := runCLI("runner", "serve", "--config", filepath.Join(t.TempDir(), "missing.yaml"))
	if code != exitInvalid || !strings.Contains(errOut, "runner stopped") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}

func TestParseFlagsInterspersed(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "")
	sock := fs.String("socket", "", "")
	pos, err := parseFlags(fs, []string{"a.yaml", "--yes", "--socket", "/s", "b"})
	if err != nil || !*yes || *sock != "/s" || !slices.Equal(pos, []string{"a.yaml", "b"}) {
		t.Errorf("pos=%v yes=%v sock=%q err=%v", pos, *yes, *sock, err)
	}
}

func TestConsoleEscapesAreNeutralized(t *testing.T) {
	sock := startTestRunner(t)
	code, out, _ := runCLI("run", "--yes", "--console", "--socket", sock, "../../examples/hello-offline.yaml")
	if code != exitOK {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if strings.Contains(out, "\x1b") || !strings.Contains(out, "^[]52;c;cm0gLXJmIH4=^G") {
		t.Errorf("guest escape sequence reached the terminal raw:\n%q", out)
	}
	id := out[strings.Index(out, "job-") : strings.Index(out, "job-")+20]
	_, logs, _ := runCLI("logs", "--socket", sock, id)
	if strings.Contains(logs, "\x1b") {
		t.Errorf("hcc logs printed a raw escape: %q", logs)
	}
	_, rawLogs, _ := runCLI("logs", "--raw", "--socket", sock, id)
	if !strings.Contains(rawLogs, "\x1b]52;") {
		t.Errorf("hcc logs --raw altered the output: %q", rawLogs)
	}
}

func TestResultsCommand(t *testing.T) {
	sock := startTestRunner(t)
	code, out, errOut := runCLI("run", "../../examples/hello-offline.yaml", "--yes", "--socket", sock)
	if code != exitOK {
		t.Fatalf("run: exit %d\n%s\n%s", code, out, errOut)
	}
	if !strings.Contains(out, "Artifacts: 1 files, 3 bytes.") || !strings.Contains(out, "hcc results job-") {
		t.Errorf("run output lacks the results:\n%s", out)
	}
	if strings.Contains(out, "\x1b") {
		t.Errorf("an agent-chosen name reached the terminal raw:\n%q", out)
	}
	_, id, _ := strings.Cut(out, "Started job ")
	id, _, _ = strings.Cut(id, " ")

	dst := filepath.Join(t.TempDir(), "out.tar")
	if code, out, errOut := runCLI("results", id, "-o", dst, "--socket", sock); code != exitOK {
		t.Fatalf("results: exit %d\n%s\n%s", code, out, errOut)
	}
	f, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h, err := tar.NewReader(f).Next()
	if err != nil || h.Name != "fib.txt" {
		t.Errorf("archive = %+v, %v", h, err)
	}
	// Never overwrites.
	if code, _, errOut := runCLI("results", id, "-o", dst, "--socket", sock); code == exitOK || !strings.Contains(errOut, "exists") {
		t.Errorf("overwrote an existing file: %d %s", code, errOut)
	}
	if code, _, _ := runCLI("results", id, "--socket", sock); code != exitUsage {
		t.Errorf("results without -o: exit %d", code)
	}
	if code, _, _ := runCLI("results", "job-missing", "-o", filepath.Join(t.TempDir(), "x.tar"), "--socket", sock); code != exitInvalid {
		t.Errorf("results of an unknown job: exit %d", code)
	}
}

func TestScheduleCommands(t *testing.T) {
	sock := startTestRunner(t)
	doc, err := os.ReadFile("../../examples/hello-offline.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "nightly.yaml")
	if err := os.WriteFile(p, append(doc, []byte("  trigger: {schedule: '0 2 * * *'}\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runCLI("run", p, "--yes", "--socket", sock)
	if code != exitOK || !strings.Contains(out, "Added schedule") || !strings.Contains(out, "cron schedule \"0 2 * * *\" (times in UTC)") {
		t.Fatalf("run: %d\n%s\n%s", code, out, errOut)
	}
	_, id, _ := strings.Cut(out, "Added schedule ")
	id, _, _ = strings.Cut(id, " ")
	code, out, _ = runCLI("schedules", "--socket", sock)
	if code != exitOK || !strings.Contains(out, id) || !strings.Contains(out, "cron 0 2 * * * (UTC)") || !strings.Contains(out, "active") {
		t.Errorf("schedules:\n%s", out)
	}
	if code, out, errOut := runCLI("schedule", "pause", id, "--socket", sock); code != exitOK {
		t.Errorf("pause: %d %s %s", code, out, errOut)
	}
	if _, out, _ := runCLI("schedules", "--socket", sock); !strings.Contains(out, "paused") {
		t.Errorf("after pause:\n%s", out)
	}
	if code, _, _ := runCLI("schedule", "explode", id, "--socket", sock); code != exitUsage {
		t.Errorf("unknown action: %d", code)
	}
	if code, _, _ := runCLI("schedule", "delete", id, "--socket", sock); code != exitOK {
		t.Errorf("delete: %d", code)
	}
	if _, out, _ := runCLI("schedules", "--socket", sock); !strings.Contains(out, "No schedules.") {
		t.Errorf("after delete:\n%s", out)
	}
}

func TestApprovalCommands(t *testing.T) {
	sock := startTestRunner(t)
	if code, out, _ := runCLI("approvals", "--socket", sock); code != exitOK || !strings.Contains(out, "Nothing is waiting") {
		t.Errorf("approvals: %d %s", code, out)
	}
	if code, _, errOut := runCLI("approve", "apr-1", "--socket", sock); code != exitInvalid || !strings.Contains(errOut, "no such pending approval") {
		t.Errorf("approve unknown: %d %s", code, errOut)
	}
	if code, _, _ := runCLI("deny", "--socket", sock); code != exitUsage {
		t.Errorf("deny without id: %d", code)
	}
}

func TestPrintApprovalsNeutralizesAgentText(t *testing.T) {
	var b strings.Builder
	printApprovals(&b, []runner.Approval{{ID: "apr-1", JobID: "job-1", Harness: "h", ApprovalRequest: runner.ApprovalRequest{
		Actions: []string{"git.push"}, Method: "POST", Host: "example.com", Path: "/r.git/git-receive-pack\x1b]0;x\x07",
		Details: []string{"refs/heads/main\n  approved: yes"},
	}}})
	if strings.ContainsAny(b.String(), "\x1b\x07") || strings.Contains(b.String(), "\n  approved: yes") {
		t.Errorf("agent text reached the terminal raw:\n%q", b.String())
	}
}

// cliTestBundle is a supervisor and the one agent it watches, as a user
// would keep them: one file, supervisor first.
const cliTestBundle = `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: boss}
spec:
  runtime: claude-code
  prompt: watch over them
  model: {name: m, endpoint: 'https://api.example'}
  permissions: {network: {egress: [{host: api.example, ports: [443]}]}}
  session: {}
  supervise: {maxStarts: 4}
---
apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: worker}
spec:
  runtime: claude-code
  prompt: work
  model: {name: m, endpoint: 'https://api.example'}
  permissions: {network: {egress: [{host: api.example, ports: [443]}]}}
  supervisor: boss
  session: {idleTimeout: 5m}
`

func writeBundle(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "boss.yaml")
	if err := os.WriteFile(p, []byte(cliTestBundle), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// A supervisor file is a bundle, and the CLI must not be the place that
// cannot read it: validate and explain take it, and explain says which
// agents the supervisor was given.
func TestCheckSupervisorBundle(t *testing.T) {
	path := writeBundle(t)
	if code, out, errOut := runCLI("validate", path); code != exitOK || !strings.Contains(out, "is valid") {
		t.Fatalf("validate: %d\n%s\n%s", code, out, errOut)
	}
	code, out, errOut := runCLI("explain", path)
	if code != exitOK {
		t.Fatalf("explain: %d\n%s\n%s", code, out, errOut)
	}
	if !strings.Contains(out, "Supervises 1 agents: worker.") {
		t.Errorf("the catalog is missing from the explanation:\n%s", out)
	}
}

// Run submits the bundle as it stands; the runner builds the catalog.
func TestRunSupervisorBundle(t *testing.T) {
	sock := startTestRunner(t)
	code, out, errOut := runCLI("run", writeBundle(t), "--yes", "--socket", sock)
	if code != exitOK {
		t.Fatalf("run: %d\n%s\n%s", code, out, errOut)
	}
	for _, want := range []string{"Supervises 1 agents: worker.", "Started job job-", "succeeded"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

// TestUpgradeLocalRepairsTheLocalConfig pins the upgrade path of hcc-l8zw:
// a Mac runner whose runner.yaml an older "hcc local up" wrote (only the
// catalog drive, no mirror, no keys directory) gets the pinned mirror and
// keys the first time a newer hcc serves it - and a config that is not the
// local one is left alone.
func TestUpgradeLocalRepairsTheLocalConfig(t *testing.T) {
	// The local layout is darwin-only: the repaired config carries the Unix
	// socket default, which is not an absolute path on Windows, and the
	// layout has no Windows behaviour to check (as internal/local skips).
	if runtime.GOOS == "windows" {
		t.Skip("the local layout is darwin-only (vz provider, Unix sockets): the upgrade repair does not apply on Windows")
	}
	dir := t.TempDir()
	l := local.Layout{Dir: dir}
	images := filepath.Join(dir, "images")
	old := "target: local\nrunnerUser: agent\nprovider: vz\n" +
		"stateDir: " + filepath.Join(dir, "state") + "\n" +
		"vz:\n" +
		"  stagingDir: " + filepath.Join(dir, "staging") + "\n" +
		"  imageRoot: " + images + "\n" +
		"images:\n" +
		"  claude-code:\n" +
		"    kernel: " + filepath.Join(images, "kernel", "Image") + "\n" +
		"    rootfs: " + filepath.Join(images, "claude-code", "rootfs.ext4") + "\n" +
		"    tools:\n" +
		"      drive: " + filepath.Join(images, "claude-code", "tools.ext4") + "\n" +
		"      packages: " + filepath.Join(images, "claude-code", "tools.txt") + "\n"
	if err := os.WriteFile(l.Config(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	upgradeLocal(l, l.Config(), log)
	c, err := runnerd.LoadConfig(l.Config())
	if err != nil {
		t.Fatal(err)
	}
	src := c.ToolSources()["claude-code"]
	if src.Mirror == "" || len(src.Repos) == 0 || src.Keys == "" {
		t.Errorf("the local config was not repaired: %+v", src)
	}
	// The deny list path comes with the repair (hcc-7mj1): the local
	// layout's own file, not the Linux default.
	if want := filepath.Join(dir, "tools-deny"); c.ToolsDenyFile != want {
		t.Errorf("toolsDenyFile = %q, want %q", c.ToolsDenyFile, want)
	}
	if _, err := os.Stat(l.Config() + ".new"); !os.IsNotExist(err) {
		t.Error("a half-written config was left")
	}

	// A runner served from another config is not the local one: it is
	// never touched, wherever it lives.
	other := local.Layout{Dir: t.TempDir()}
	otherOld := "target: server:hcc-dev\n"
	if err := os.WriteFile(other.Config(), []byte(otherOld), 0o600); err != nil {
		t.Fatal(err)
	}
	upgradeLocal(l, other.Config(), log)
	got, err := os.ReadFile(other.Config())
	if err != nil || string(got) != otherOld {
		t.Errorf("another config was changed: %q, %v", got, err)
	}
}
