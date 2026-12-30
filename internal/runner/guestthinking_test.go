// The guest's thinking lever (common.sh hcc_thinking_env, which the
// claude-code init calls): a thinking budget sets MAX_THINKING_TOKENS on any
// endpoint, but the capability that makes Claude Code actually send it is set
// only for a model served outside Anthropic's API, whose endpoint rejects a
// fixed budget with a 400. This pins the guest's half of that decision; the
// runner only puts the endpoint and the budget in the task
// (TestTaskReachesTheSandbox), and a real run proves the lever end to end.

package runner

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// TestThinkingBudgetCapsOnlyOutsideAnthropic runs the real hcc_thinking_env
// from common.sh (guestCommon, shared with guestguard_test.go) over a table of
// endpoints and reads back the two variables it may export.
func TestThinkingBudgetCapsOnlyOutsideAnthropic(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh is not installed")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the guest's shell does not run on Windows")
	}
	// Source the real library, call the real function, print what it set.
	const script = `. "$1"; hcc_thinking_env "$2" "$3"
printf 'cap=%s\nthink=%s\n' "${CLAUDE_CODE_MODEL_CAPABILITIES-}" "${MAX_THINKING_TOKENS-}"`
	cases := []struct {
		name     string
		endpoint string
		think    string
		wantCap  bool // CLAUDE_CODE_MODEL_CAPABILITIES exported
	}{
		{"local model", "http://127.0.0.1:8080", "2048", true},
		{"lan model with a path", "http://mlx.local:1234/v1", "8000", true},
		{"anthropic", "https://api.anthropic.com", "8000", false},
		{"anthropic with a path", "https://api.anthropic.com/v1", "8000", false},
		{"anthropic upper case", "https://API.Anthropic.com", "8000", false},
		{"anthropic trailing dot", "https://api.anthropic.com.", "8000", false},
		{"anthropic with userinfo", "https://x@api.anthropic.com", "8000", false},
		{"no endpoint falls back to anthropic", "", "8000", false},
	}
	for _, tc := range cases {
		cmd := exec.Command(sh, "-c", script, "sh", guestCommon, tc.endpoint, tc.think)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Errorf("%s: hcc_thinking_env = %v (output %q)", tc.name, err, out)
			continue
		}
		got := string(out)
		if want := "think=" + tc.think + "\n"; !strings.HasSuffix(got, want) {
			t.Errorf("%s: MAX_THINKING_TOKENS not set as %q (output %q)", tc.name, want, got)
		}
		if hasCap := strings.Contains(got, "cap=-adaptive_thinking"); hasCap != tc.wantCap {
			t.Errorf("%s: CLAUDE_CODE_MODEL_CAPABILITIES set = %v, want %v (output %q)", tc.name, hasCap, tc.wantCap, got)
		}
	}
	// No budget: neither variable is set, on any endpoint.
	cmd := exec.Command(sh, "-c", script, "sh", guestCommon, "http://127.0.0.1:8080", "")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("no budget: hcc_thinking_env = %v (output %q)", err, out)
	}
	if want := "cap=\nthink=\n"; string(out) != want {
		t.Errorf("no budget: output = %q, want %q", out, want)
	}
}
