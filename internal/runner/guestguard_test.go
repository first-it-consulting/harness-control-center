// The guest's backstop for the runner's tools guarantee (ADR-0026,
// ADR-0010): deploy/images/common.sh hcc_tools refuses a task that grants
// tools but names only one of the two halves - the packages the install is
// checked against, or the files installed from. The runner refuses such a
// task first (taskFor); this pins the guest's half, which is what runs
// when an older runner or a hand-built task gets this far.

package runner

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// guestCommon is the guest's shared shell library, installed as
// /usr/lib/hcc/common.sh in every image.
const guestCommon = "../../deploy/images/common.sh"

// TestGuestRefusesToolsNamingOneHalf runs the guest's own guard: a task
// naming only packages, or only files, must fail loudly rather than boot
// the agent with a tool that was never installed. Files without packages
// is the case that used to pass silently - the check afterwards reads the
// package list, so it verified nothing and printed an empty "installed:".
func TestGuestRefusesToolsNamingOneHalf(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq is not installed")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the guest's shell does not run on Windows")
	}
	for name, task := range map[string]string{
		"packages, no files": `{"tools":{"packages":["jq@1.8.2-r0"]}}`,
		"files, no packages": `{"tools":{"files":["jq-1.8.2-r0.apk"]}}`,
	} {
		cmd := exec.Command(bash, "-c", `. "$1"; hcc_tools "$2"`, "bash", guestCommon, task)
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Errorf("%s: hcc_tools succeeded, want the refusal (output %q)", name, out)
			continue
		}
		// The message, not just any error: files without packages used to
		// fall through to the catalog check and fail there for an unrelated
		// reason, which would pass a looser assertion.
		if !strings.Contains(string(out), "names not both package names and package files") {
			t.Errorf("%s: hcc_tools = %v, output %q, want the guard's own line", name, err, out)
		}
	}
	// A task that grants nothing installs nothing and says nothing.
	cmd := exec.Command(bash, "-c", `. "$1"; hcc_tools "$2"`, "bash", guestCommon, `{}`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("a task without tools: hcc_tools = %v, output %q", err, out)
	}
}

// TestGuestRefusesATaskItCannotRun pins the guest's half of hcc-g6l8: the
// base image's init (deploy/images/base/init) calls hcc_no_agent, and a
// task asking for an agent runtime must end the job failed with the
// reason on the console - not boot to a shell the run then reports as
// succeeded without an agent.
func TestGuestRefusesATaskItCannotRun(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the guest's shell does not run on Windows")
	}
	// A task asking for the runtime: the reason (HCC-STDERR, which the
	// runner keeps for a failed run's message) and the failed result
	// marker, and a non-zero status the caller turns into a shutdown.
	cmd := exec.Command(bash, "-c", `. "$1"; hcc_no_agent "$2"`, "bash", guestCommon,
		`{"runtime":"claude-code","prompt":"hi"}`)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("hcc_no_agent succeeded on a task asking for a runtime (output %q)", out)
	}
	want := "HCC-STDERR this image carries no agent runtime; the job asked for claude-code\nHCC-RESULT-END exit=1\n"
	if string(out) != want {
		t.Errorf("hcc_no_agent output = %q, want %q", out, want)
	}
	// A taskless boot (the test modes, the local setup) and a task that
	// names no runtime go on in silence.
	for name, task := range map[string]string{
		"no task":       "",
		"no runtime":    `{"prompt":"hi"}`,
		"empty runtime": `{"runtime":"","prompt":"hi"}`,
	} {
		cmd := exec.Command(bash, "-c", `. "$1"; hcc_no_agent "$2"`, "bash", guestCommon, task)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: hcc_no_agent = %v, output %q, want silence and success", name, err, out)
		}
	}
}

// TestGuestTurnLimitFlag pins the guest's half of spec.budget.maxTurns: the
// flag Claude Code takes, and nothing else. A limit the guest cannot apply
// is refused rather than dropped - an agent that quietly runs unbounded is
// worse than one that fails - and no limit adds no flag at all.
func TestGuestTurnLimitFlag(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the guest's shell does not run on Windows")
	}
	for _, tc := range []struct{ in, want string }{
		{"", ""},
		{"0", ""},
		{"7", "--max-turns 7"},
		{"1000", "--max-turns 1000"},
	} {
		cmd := exec.Command(bash, "-c", `. "$1"; hcc_max_turns "$2"`, "bash", guestCommon, tc.in)
		out, err := cmd.CombinedOutput()
		if err != nil || string(out) != tc.want {
			t.Errorf("hcc_max_turns %q = %q (%v), want %q", tc.in, out, err, tc.want)
		}
	}
	for _, in := range []string{"-1", "abc", "7 turns"} {
		cmd := exec.Command(bash, "-c", `. "$1"; hcc_max_turns "$2"`, "bash", guestCommon, in)
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Errorf("hcc_max_turns %q succeeded with %q, want the refusal", in, out)
		}
		if string(out) != "" {
			t.Errorf("hcc_max_turns %q wrote %q, want nothing on the refusal", in, out)
		}
	}
}
