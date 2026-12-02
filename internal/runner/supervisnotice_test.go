package runner

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// A supervisor that has to poll to know what its agents are doing is a
// supervisor that spends its turns asking. The runner tells it instead: one line
// into its inbox when an agent finishes a turn, waits at a gate, or ends.

// noticeLines returns what the runner told a supervisor, oldest first.
func noticeLines(t *testing.T, r *Runner, supID string) []string {
	t.Helper()
	evs, err := r.SessionEvents(supID, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range evs {
		if e.Kind == EventNotice && e.Author == AuthorSystem {
			out = append(out, e.Text)
		}
	}
	return out
}

// endTurn posts what the guest relay posts when its turn is over.
func endTurn(t *testing.T, h http.Handler) {
	t.Helper()
	if rec := postEvents(t, h, resultLine); rec.Code != http.StatusNoContent {
		t.Fatalf("the turn end was refused: %d %s", rec.Code, rec.Body)
	}
}

func TestSupervisorNoticesItsAgents(t *testing.T) {
	r, eg, sup, agent := approveFixture(t, false, 5)
	// A gate: something is held that a decision would free.
	id, result := gate(t, r, eg, agent)
	waitState(t, r, agent, StateAwaitingApproval)
	if err := r.Decide(id, false); err != nil {
		t.Fatal(err)
	}
	_ = waitGate(t, result)
	// A finished turn: the agent is idle and could use a word.
	endTurn(t, eg.handler(t, agent))
	waitState(t, r, agent, StateWaiting)
	// And an end.
	if err := r.Cancel(agent); err != nil {
		t.Fatal(err)
	}
	waitState(t, r, agent, StateCancelled)

	got := strings.Join(noticeLines(t, r, sup), "\n")
	for _, want := range []string{
		"worker (" + agent + ") is waiting for an approval: DELETE example.com/x",
		"worker (" + agent + ") is waiting for a message",
		"worker (" + agent + ") finished: cancelled",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the supervisor was never told %q, it was told:\n%s", want, got)
		}
	}
	if n := len(noticeLines(t, r, sup)); n != 3 {
		t.Errorf("%d notices, want exactly the three state changes:\n%s", n, got)
	}
}

// TestSupervisorNoticesReachItsInbox: the notice has to arrive where the
// supervisor's agent actually reads, not only in the log a person can see.
func TestSupervisorNoticesReachItsInbox(t *testing.T) {
	r, eg, sup, agent := approveFixture(t, false, 5)
	endTurn(t, eg.handler(t, agent))
	waitState(t, r, agent, StateWaiting)
	rec := getInbox(t, eg.handler(t, sup))
	if rec.Code != 200 {
		t.Fatalf("inbox = %d: %s", rec.Code, rec.Body)
	}
	var out struct {
		Messages []string `json:"messages"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decoding %s: %v", rec.Body, err)
	}
	var found bool
	for _, m := range out.Messages {
		if strings.Contains(m, "worker ("+agent+") is waiting for a message") {
			found = true
		}
	}
	if !found {
		t.Errorf("the notice is not in the supervisor's inbox: %s", rec.Body)
	}
}

// TestSupervisorNoticesDoNotRepeatOrFlood: one line per state change, and an
// agent that turns a hundred times says so a hundred times - no more, so the
// supervisor's own session cap still means something.
func TestSupervisorNoticesDoNotRepeatOrFlood(t *testing.T) {
	r, eg, sup, agent := approveFixture(t, false, 5)
	for range 5 {
		endTurn(t, eg.handler(t, agent))
		waitState(t, r, agent, StateWaiting)
		// Back to running for the next turn, the way a message does it.
		if err := r.SendMessage(agent, AuthorUser, "go on"); err != nil {
			t.Fatal(err)
		}
		// The guest picks it up, which is what puts the job back to running.
		getInbox(t, eg.handler(t, agent))
		waitState(t, r, agent, StateRunning)
	}
	if n := len(noticeLines(t, r, sup)); n != 5 {
		t.Errorf("%d notices for five turns, want 5:\n%s", n, strings.Join(noticeLines(t, r, sup), "\n"))
	}
}

// TestSupervisorIsNotNoticedAboutItself: its own state changes are not news it
// asked for, and a supervisor watching itself is how a loop starts. The catalog
// already excludes it (ParseBundle refuses a second document with the
// supervisor's own name), so the runner's own check here is the second lock: a
// notice about itself must not be reachable by any future change to the spec.
func TestSupervisorIsNotNoticedAboutItself(t *testing.T) {
	r, _, sup, _ := approveFixture(t, false, 5)
	if err := r.Cancel(sup); err != nil {
		t.Fatal(err)
	}
	waitState(t, r, sup, StateCancelled)
	if n := len(noticeLines(t, r, sup)); n != 0 {
		t.Errorf("a supervisor was notified about itself:\n%s", strings.Join(noticeLines(t, r, sup), "\n"))
	}
}

// TestSupervisorNoticesGoToItsOwnSupervisor: two supervisors on one runner,
// each with a different agent. A notice about one supervisor's agent is not
// news the other asked for - being told about agents you were not given is how
// a supervisor ends up steering a stranger.
func TestSupervisorNoticesGoToItsOwnSupervisor(t *testing.T) {
	r, eg, sup, agent := approveFixture(t, false, 5)
	// A second supervisor in the same runner, whose catalog holds a harness
	// this runner has no job of.
	sup2Doc := "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: boss2}\nspec:\n" +
		"  runtime: claude-code\n  prompt: watch the other one\n" +
		"  model: {name: m, endpoint: 'https://api.example', credential: modelkey}\n" +
		"  permissions:\n    credentials: [modelkey]\n    network:\n      egress:\n        - {host: api.example, ports: [443]}\n" +
		"  session: {}\n  supervise: {maxStarts: 2}\n" +
		"---\napiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: other}\nspec:\n" +
		"  runtime: claude-code\n  prompt: work\n  model: {name: m, endpoint: 'https://api.example'}\n" +
		"  permissions: {network: {egress: [{host: api.example, ports: [443]}]}}\n  supervisor: boss2\n"
	s2, a2, err := specParseBundle(t, sup2Doc)
	if err != nil {
		t.Fatalf("the second bundle was refused: %v", err)
	}
	sup2, err := r.SubmitBundle(s2, a2)
	if err != nil {
		t.Fatalf("the second supervisor: %v", err)
	}
	waitState(t, r, sup2, StateRunning)

	endTurn(t, eg.handler(t, agent))
	waitState(t, r, agent, StateWaiting)

	if n := len(noticeLines(t, r, sup)); n != 1 {
		t.Errorf("its own supervisor got %d notices, want 1", n)
	}
	if n := len(noticeLines(t, r, sup2)); n != 0 {
		t.Errorf("the other supervisor was told about a stranger's agent:\n%s", strings.Join(noticeLines(t, r, sup2), "\n"))
	}
}

// specParseBundle is ParseBundle with the test's way of reporting a refusal.
func specParseBundle(t *testing.T, doc string) (*spec.Harness, []*spec.Harness, error) {
	t.Helper()
	return spec.ParseBundle([]byte(doc))
}

// TestDeadSupervisorIsNotToldAnything: a supervisor that ended stays in the
// runner until Prune, its session still readable for a person. It must not be
// written to any more: nobody drains a dead job's inbox, so every notice it
// took was a slow leak, and the UI would keep dating a finished job as
// recently active because its agents are still turning.
func TestDeadSupervisorIsNotToldAnything(t *testing.T) {
	r, eg, sup, agent := approveFixture(t, false, 5)
	if err := r.Cancel(sup); err != nil {
		t.Fatal(err)
	}
	waitState(t, r, sup, StateCancelled)
	// The agent keeps working after the one watching it is gone.
	endTurn(t, eg.handler(t, agent))
	waitState(t, r, agent, StateWaiting)
	if n := len(noticeLines(t, r, sup)); n != 0 {
		t.Errorf("a supervisor that ended was still written to:\n%s", strings.Join(noticeLines(t, r, sup), "\n"))
	}
}
