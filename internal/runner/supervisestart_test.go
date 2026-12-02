package runner

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// Starting and stopping is the part of supervision that costs money and runs
// things, so it is the part with a number on it: a supervisor may start up to
// maxStarts runs, the kill switch outranks it, and it can only start what it
// was given.

// supBundleMax is supBundle with a different start limit.
func supBundleMax(t *testing.T, maxStarts int) (*spec.Harness, []*spec.Harness) {
	t.Helper()
	sup, agents := supBundle(t, "")
	sup.Spec.Supervise.MaxStarts = maxStarts
	return sup, agents
}

func startSupervisorMax(t *testing.T, maxStarts int) (*Runner, http.Handler, string) {
	t.Helper()
	r, eg, _ := sessionRunner(t, 0)
	sup, agents := supBundleMax(t, maxStarts)
	id, err := r.SubmitBundle(sup, agents)
	if err != nil {
		t.Fatalf("SubmitBundle: %v", err)
	}
	waitState(t, r, id, StateRunning)
	return r, eg.handler(t), id
}

func TestSuperviseAPIStartsAnAgentItWasGiven(t *testing.T) {
	_, h, sup := startSupervisorMax(t, 2)
	rec := supervisePost(t, h, "/hcc/v1/supervise/agents/worker/start", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("start = %d: %s", rec.Code, rec.Body)
	}
	var out struct {
		ID      string `json:"id"`
		Harness string `json:"harness"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decoding %s: %v", rec.Body, err)
	}
	if out.Harness != "worker" || out.ID == "" {
		t.Errorf("start answered %+v, want a worker job with an id", out)
	}
	if out.ID == sup {
		t.Error("starting an agent answered with the supervisor's own job")
	}
	// It shows up as one of the supervisor's agents, because it is one.
	list := superviseGet(t, h, "/hcc/v1/supervise/agents")
	if !strings.Contains(list.Body.String(), out.ID) {
		t.Errorf("the run it started is not listed under its agent:\n%s", list.Body)
	}
}

// TestSuperviseAPICountsItsStarts: maxStarts is the whole reason a supervisor
// cannot turn into a fan-out, so the count has to be the supervisor's own and
// has to hold.
func TestSuperviseAPICountsItsStarts(t *testing.T) {
	_, h, _ := startSupervisorMax(t, 2)
	for i := range 2 {
		rec := supervisePost(t, h, "/hcc/v1/supervise/agents/worker/start", `{}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("start %d = %d: %s", i+1, rec.Code, rec.Body)
		}
	}
	rec := supervisePost(t, h, "/hcc/v1/supervise/agents/worker/start", `{}`)
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("a third start with maxStarts 2 = %d, want 429: %s", rec.Code, rec.Body)
	}
	if body := rec.Body.String(); !strings.Contains(body, "2") {
		t.Errorf("the refusal does not say the limit:\n%s", body)
	}
}

// TestSuperviseAPIStartsObeyTheKillSwitch: a person's stop outranks a
// supervisor's plan, whatever that supervisor was told it may do.
func TestSuperviseAPIStartsObeyTheKillSwitch(t *testing.T) {
	r, h, _ := startSupervisorMax(t, 5)
	r.KillAll()
	rec := supervisePost(t, h, "/hcc/v1/supervise/agents/worker/start", `{}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("a start with the kill switch engaged = %d, want 503: %s", rec.Code, rec.Body)
	}
	for _, j := range r.List() {
		if j.Harness == "worker" {
			t.Errorf("a worker job was started anyway: %s", j.ID)
		}
	}
}

func TestSuperviseAPIStopsItsAgent(t *testing.T) {
	r, h, _ := startSupervisorMax(t, 2)
	rec := supervisePost(t, h, "/hcc/v1/supervise/agents/worker/start", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("start = %d: %s", rec.Code, rec.Body)
	}
	var out struct{ ID string }
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	waitState(t, r, out.ID, StateRunning)
	stop := supervisePost(t, h, "/hcc/v1/supervise/jobs/"+out.ID+"/stop", `{}`)
	if stop.Code != http.StatusOK {
		t.Fatalf("stop = %d: %s", stop.Code, stop.Body)
	}
	waitState(t, r, out.ID, StateCancelled)
}

// TestSuperviseAPIRefundsARefusedStart: a start the runner refused is not a
// run. If the kill switch spent the allowance, a supervisor would come back
// after a person released the switch to find itself out of starts, having
// started nothing.
func TestSuperviseAPIRefundsARefusedStart(t *testing.T) {
	r, h, _ := startSupervisorMax(t, 1)
	r.KillAll()
	if rec := supervisePost(t, h, "/hcc/v1/supervise/agents/worker/start", `{}`); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("a start under the kill switch = %d: %s", rec.Code, rec.Body)
	}
	r.Resume()
	rec := supervisePost(t, h, "/hcc/v1/supervise/agents/worker/start", `{}`)
	if rec.Code != http.StatusOK {
		t.Errorf("after the switch was released, its one start was gone: %d %s", rec.Code, rec.Body)
	}
}
