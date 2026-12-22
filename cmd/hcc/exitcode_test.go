package main

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// failingStdout refuses every write, so the console's output cannot land
// and the run's own failure path is the only thing left to report.
type failingStdout struct{}

func (failingStdout) Write([]byte) (int, error) { return 0, errors.New("stdout is closed") }

// Every early return of run, validate and explain that turns on a bad
// input returns a non-zero code and puts the plain message on stderr: a
// script that pipes hcc must see a failure as a failure. One test per
// path, including the denied and the failure paths.

const badSpec = "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: x}\nspec: {runtime: claude-code, prompt: hi, model: {bogus: 1}}\n"

func TestRunInvalidSpecExitsNonZero(t *testing.T) {
	code, out, stderr := runCLI("run", "--yes", writeFile(t, badSpec))
	if code != exitInvalid {
		t.Fatalf("exit %d, want %d\n%s", code, exitInvalid, stderr)
	}
	if !strings.Contains(stderr, "is not valid:") || !strings.Contains(stderr, "bogus") {
		t.Errorf("stderr lacks the plain validation message:\n%s", stderr)
	}
	if strings.Contains(out, "Risk:") || strings.Contains(out, "Started job") {
		t.Errorf("an invalid spec explained or started a run:\n%s", out)
	}
}

// A file that cannot be read is missing, not invalid: the line says
// cannot read, on all three commands that take a file.
func TestMissingFileSaysCannotRead(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope.yaml")
	for _, cmd := range []string{"run", "validate", "explain"} {
		code, _, stderr := runCLI(cmd, missing)
		if code != exitInvalid {
			t.Fatalf("%s: exit %d, want %d", cmd, code, exitInvalid)
		}
		// Only the plain line the command owns is asserted: the OS's own
		// words for a missing path differ by platform ("no such file or
		// directory" on unix, "The system cannot find the path specified"
		// on Windows).
		if !strings.Contains(stderr, "cannot read "+missing) {
			t.Errorf("%s: stderr lacks the cannot-read line:\n%s", cmd, stderr)
		}
		if strings.Contains(stderr, "is not valid:") {
			t.Errorf("%s: a missing file is called invalid:\n%s", cmd, stderr)
		}
	}
}

func TestExplainInvalidSpecExitsNonZero(t *testing.T) {
	code, out, stderr := runCLI("explain", writeFile(t, badSpec))
	if code != exitInvalid {
		t.Fatalf("exit %d, want %d\n%s", code, exitInvalid, stderr)
	}
	if !strings.Contains(stderr, "is not valid:") {
		t.Errorf("stderr lacks the plain validation message:\n%s", stderr)
	}
	if strings.Contains(out, "Risk:") {
		t.Errorf("an invalid spec was explained:\n%s", out)
	}
}

func TestRunUnreachableRunnerExitsNonZero(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix sockets")
	}
	code, out, stderr := runCLI("run", "--yes", "--socket", "/nonexistent/runner.sock", "../../examples/hello-offline.yaml")
	if code != exitInvalid {
		t.Fatalf("exit %d, want %d\n%s", code, exitInvalid, stderr)
	}
	if !strings.Contains(stderr, "runner unreachable") {
		t.Errorf("stderr lacks the refusal:\n%s", stderr)
	}
	if strings.Contains(out, "Started job") {
		t.Errorf("a run started with no runner:\n%s", out)
	}
}

func TestRunUnknownTargetExitsNonZero(t *testing.T) {
	code, _, stderr := runCLI("run", "--yes", "--ssh", "-oProxyCommand=touch /tmp/x", "../../examples/hello-offline.yaml")
	if code != exitUsage {
		t.Fatalf("exit %d, want %d\n%s", code, exitUsage, stderr)
	}
	if !strings.Contains(stderr, "invalid ssh host") {
		t.Errorf("stderr lacks the refusal:\n%s", stderr)
	}
}

// A job that ends in any state but succeeded is a failure of the command,
// even though the run itself behaved: exitJob, not exitOK.
func TestRunJobNotSucceededExitsExitJob(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix sockets")
	}
	sock := startTestRunner(t)
	// memoryMiB 256 makes the fake provider run until stopped.
	p := writeFile(t, "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: long}\nspec:\n  runtime: claude-code\n  prompt: hi\n  sandbox:\n    memoryMiB: 256\n")
	var out, errOut strings.Builder
	done := make(chan int, 1)
	go func() {
		done <- run([]string{"run", "--yes", "--socket", sock, p}, strings.NewReader(""), &out, &errOut)
	}()

	var id string
	for i := 0; i < 100 && id == ""; i++ {
		_, jobs, _ := runCLI("jobs", "--socket", sock)
		for _, line := range strings.Split(jobs, "\n")[1:] {
			if fields := strings.Fields(line); len(fields) > 0 && strings.HasPrefix(fields[0], "job-") {
				id = fields[0]
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if id == "" {
		t.Fatal("the job never appeared")
	}
	if code, _, stderr := runCLI("cancel", "--socket", sock, id); code != exitOK {
		t.Fatalf("cancel: %d\n%s", code, stderr)
	}
	select {
	case code := <-done:
		if code != exitJob {
			t.Fatalf("exit %d, want %d\n%s\n%s", code, exitJob, out.String(), errOut.String())
		}
	case <-time.After(20 * time.Second):
		t.Fatal("run did not return after the cancel")
	}
}

// A console that cannot be printed after the job succeeded is not a
// failed run: the exit stays 0, but the stderr line says so.
func TestRunConsoleFailureSaysTheJobSucceeded(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix sockets")
	}
	sock := startTestRunner(t)
	var errOut strings.Builder
	code := run([]string{"run", "--yes", "--console", "--socket", sock, "../../examples/hello-offline.yaml"},
		strings.NewReader(""), failingStdout{}, &errOut)
	if code != exitOK {
		t.Fatalf("exit %d, want %d\n%s", code, exitOK, errOut.String())
	}
	if !strings.Contains(errOut.String(), "the job succeeded; its console could not be fetched") {
		t.Errorf("stderr does not say the job succeeded:\n%s", errOut.String())
	}
}
