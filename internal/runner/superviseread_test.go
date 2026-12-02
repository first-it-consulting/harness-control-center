package runner

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// Reading and answering an agent is what makes a supervisor useful, and it is
// also the part a person has to be able to audit afterwards: a message from a
// supervisor has to say so, and a supervisor must not be able to speak as the
// person who started the agent.

// harnessDoc parses a whole harness document.
func harnessDoc(t *testing.T, doc string) *spec.Harness {
	t.Helper()
	h, err := spec.Parse([]byte(doc))
	if err != nil {
		t.Fatalf("the harness was refused: %v", err)
	}
	return h
}

// catalogAgent starts a live session whose harness name is in the running
// supervisor's catalog. Anyone may start it - a supervisor watches the name,
// not only the runs it began.
func catalogAgent(t *testing.T, r *Runner) string {
	t.Helper()
	doc := "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: worker}\nspec:\n" +
		"  runtime: claude-code\n  prompt: work\n" +
		"  model: {name: m, endpoint: 'https://api.example'}\n" +
		"  permissions: {network: {egress: [{host: api.example, ports: [443]}]}}\n" +
		"  supervisor: boss\n  session: {idleTimeout: 5m}\n"
	id, err := r.Submit(harnessDoc(t, doc))
	if err != nil {
		t.Fatalf("the agent was refused: %v", err)
	}
	waitState(t, r, id, StateRunning)
	return id
}

func TestSuperviseAPIMessagesItsAgent(t *testing.T) {
	r, h, _ := runningSupervisor(t)
	agent := catalogAgent(t, r)

	rec := supervisePost(t, h, "/hcc/v1/supervise/jobs/"+agent+"/messages", `{"text":"send the draft first"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST messages = %d: %s", rec.Code, rec.Body)
	}
	// The agent's own conversation says who said it: not the person, and not
	// itself.
	evs, err := r.SessionEvents(agent, 0)
	if err != nil {
		t.Fatalf("SessionEvents: %v", err)
	}
	var said bool
	for _, e := range evs {
		if strings.Contains(e.Text, "send the draft first") {
			said = true
			if e.Author != AuthorSupervisor {
				t.Errorf("the message is authored %q, want %q", e.Author, AuthorSupervisor)
			}
			if e.Kind != EventMessage {
				t.Errorf("the message has kind %q, want %q", e.Kind, EventMessage)
			}
		}
	}
	if !said {
		t.Errorf("the agent never got the message:\n%v", evs)
	}
}

func TestSuperviseAPIReadsItsAgent(t *testing.T) {
	r, h, _ := runningSupervisor(t)
	agent := catalogAgent(t, r)
	// What the person said to it, in its conversation: the supervisor reads what
	// went in as well as what came out.
	if err := r.SendMessage(agent, AuthorUser, "the draft is ready"); err != nil {
		t.Fatalf("the agent's own line was refused: %v", err)
	}
	rec := superviseGet(t, h, "/hcc/v1/supervise/jobs/"+agent+"/session")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET session = %d: %s", rec.Code, rec.Body)
	}
	if body := rec.Body.String(); !strings.Contains(body, "the draft is ready") {
		t.Errorf("the conversation is not there:\n%s", body)
	}
}

// TestSuperviseAPIReadsWithoutReplayingTheWholeLog: a supervisor that checks on
// ten agents every turn must not be shown, or pay for, the whole conversation
// each time.
func TestSuperviseAPIReadsWithoutReplayingTheWholeLog(t *testing.T) {
	r, h, _ := runningSupervisor(t)
	agent := catalogAgent(t, r)
	if err := r.SendMessage(agent, AuthorUser, "first"); err != nil {
		t.Fatal(err)
	}
	all := superviseGet(t, h, "/hcc/v1/supervise/jobs/"+agent+"/session")
	var out struct {
		Events []struct {
			Seq  int64  `json:"seq"`
			Text string `json:"text"`
		} `json:"events"`
		Next int64 `json:"next"`
	}
	if err := json.Unmarshal(all.Body.Bytes(), &out); err != nil {
		t.Fatalf("decoding %s: %v", all.Body, err)
	}
	if len(out.Events) == 0 || out.Next == 0 {
		t.Fatalf("no events or no cursor: %s", all.Body)
	}
	more := superviseGet(t, h, "/hcc/v1/supervise/jobs/"+agent+"/session?after="+strconv.FormatInt(out.Next, 10))
	if err := json.Unmarshal(more.Body.Bytes(), &out); err != nil {
		t.Fatalf("decoding %s: %v", more.Body, err)
	}
	if len(out.Events) != 0 {
		t.Errorf("after the cursor it replayed %d events: %s", len(out.Events), more.Body)
	}
}

// TestSuperviseAPIRefusesAnEmptyMessage: a supervisor that sends nothing costs
// the agent a turn for no reason.
func TestSuperviseAPIRefusesAnEmptyMessage(t *testing.T) {
	r, h, _ := runningSupervisor(t)
	agent := catalogAgent(t, r)
	rec := supervisePost(t, h, "/hcc/v1/supervise/jobs/"+agent+"/messages", `{"text":"  "}`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("an empty message = %d, want 400: %s", rec.Code, rec.Body)
	}
}
