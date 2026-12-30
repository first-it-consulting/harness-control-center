package activity

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// The package's guarantee is that a secret cannot ride along, because the
// constructors take a closed set of typed arguments - there is no parameter a
// body, header, cookie, password or a runner's raw error text could be passed
// through. These tests pin that shape. The request path (that the middleware
// hands a route PATTERN and never reads a body/header/query) is proven in the
// control-layer middleware test, where the request is actually read.

func TestRunnerFailureCarriesNoErrorText(t *testing.T) {
	// A failure's only inputs are the status code and the closed ErrKind; the
	// runner's own error string is never a parameter, so it cannot be stored.
	ev := RunnerCallEvent("qa-p2", "GET", "/v1/jobs", 0, 5*time.Second, Unreachable, false)
	b, _ := json.Marshal(ev)
	got := string(b)
	for _, bad := range []string{"password", "Authorization", "Bearer", "token", "ssh", "credentials"} {
		if strings.Contains(strings.ToLower(got), bad) {
			t.Errorf("runner-call event leaked %q: %s", bad, got)
		}
	}
	want := "Asked qa-p2 to read /v1/jobs: failed, it cannot be reached."
	if ev.Sentence != want {
		t.Errorf("sentence = %q, want %q", ev.Sentence, want)
	}
	for _, f := range ev.Fields {
		if f.Name == "error" || f.Name == "message" {
			t.Errorf("runner-call carries a free-text field %q", f.Name)
		}
	}
}

func TestSignInIsOutcomeOnly(t *testing.T) {
	// SignInEvent takes only a bool: the name or password typed has nowhere to go.
	// The two sentences are fixed copy, so a typed value cannot be in either.
	fail := SignInEvent(false)
	ok := SignInEvent(true)
	if len(fail.Fields) != 0 || len(ok.Fields) != 0 {
		t.Errorf("sign-in event carries fields: %v / %v", fail.Fields, ok.Fields)
	}
	if fail.Sentence != "A sign-in failed (wrong password)." {
		t.Errorf("failure sentence = %q", fail.Sentence)
	}
	if ok.Sentence != "Someone signed in." {
		t.Errorf("success sentence = %q", ok.Sentence)
	}
}

func TestRemoteNameIsNeutralised(t *testing.T) {
	// A runner/device name is the one piece of remote text we keep; a name that
	// tried to be two lines is folded to one (it lied about being a name).
	ev := ReachEvent("bad\nname", false, Unreachable)
	if strings.ContainsAny(ev.Runner, "\n\r") {
		t.Errorf("runner name kept a line break: %q", ev.Runner)
	}
	b, _ := json.Marshal(ev)
	if strings.Contains(string(b), "bad\\n") {
		t.Errorf("a name forged a second line in the JSON: %s", b)
	}
}
