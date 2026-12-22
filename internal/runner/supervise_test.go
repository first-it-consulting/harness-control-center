package runner

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// A supervisor that decides approval gates does it under a limit: at most
// maxPerDay decisions in a rolling 24 hours, and a person can take the whole
// thing away at any time. Both have to outlive a runner restart, so they are
// part of the job's stored state, and both are decided here, in one place,
// where a test can reach the clock.

func TestApprovalWindowRolls(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	var w approvalWindow
	// Three decisions inside the window, the first of them 23 hours ago.
	w.record(now.Add(-23 * time.Hour))
	w.record(now.Add(-2 * time.Hour))
	w.record(now.Add(-time.Hour))
	if got := w.count(now); got != 3 {
		t.Errorf("count(now) = %d, want the three decisions inside the window", got)
	}
	if !w.allow(now, 4) {
		t.Errorf("a supervisor was refused with 3 of 4 used: %v", w.At)
	}
	w.record(now)
	if w.allow(now, 4) {
		t.Error("a fifth decision was allowed with maxPerDay 4")
	}
	// A day on, the ones the person already answered for are behind them.
	later := now.Add(23 * time.Hour)
	if got := w.count(later); got != 1 {
		t.Errorf("count(%s) = %d, want 1: only the last decision is inside the window", later.Format(time.RFC3339), got)
	}
	if !w.allow(later, 3) {
		t.Errorf("a supervisor was refused after its window emptied: %v", w.At)
	}
	// Recording prunes, so the record does not grow with the job.
	w.record(later)
	if len(w.At) != 2 {
		t.Errorf("the window holds %d entries after pruning, want the 2 inside it", len(w.At))
	}
}

// TestApprovalWindowRevoked: the button a person presses takes approving away
// at once, and it stays away for this job.
func TestApprovalWindowRevoked(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	w := approvalWindow{Revoked: true}
	if w.allow(now, 50) {
		t.Error("a revoked supervisor was allowed to decide an approval")
	}
	// An empty window and no budget left say the same thing to the caller, but
	// only one of them is a person's decision, and the error has to say which.
	if !w.takenAway() {
		t.Error("a revoked window is not reported as taken away")
	}
	var fresh approvalWindow
	if fresh.takenAway() {
		t.Error("an ordinary empty window is reported as taken away")
	}
}

// TestApprovalWindowZeroBudget: a supervisor that may not approve anything is
// never asked, but a zero left in its state must not read as "unlimited".
func TestApprovalWindowZeroBudget(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	var w approvalWindow
	if w.allow(now, 0) {
		t.Error("maxPerDay 0 was read as no limit")
	}
}

// The guest can only tell a supervisor what it watches if the task says so:
// init appends its two prompt lines from the names, and the command is worth
// exporting only for a supervisor.

func TestTaskOfASupervisorNamesItsAgents(t *testing.T) {
	sup, agents := supBundle(t, "")
	cat := map[string]*spec.Harness{}
	for _, a := range agents {
		cat[a.Metadata.Name] = a
	}
	b, err := taskFor(sup, nil, nil, nil, cat)
	if err != nil {
		t.Fatal(err)
	}
	var tk Task
	if err := json.Unmarshal(b, &tk); err != nil {
		t.Fatal(err)
	}
	if tk.Supervise == nil {
		t.Fatal("the task of a supervisor says nothing about supervising")
	}
	if got := strings.Join(tk.Supervise.Agents, ","); got != "other,worker" {
		t.Errorf("the task lists %q, want the catalog names in order", got)
	}
	// A supervisor that was given nobody is still a supervisor: the command
	// and the two lines are what tell it so.
	b, err = taskFor(sup, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	tk = Task{}
	if err := json.Unmarshal(b, &tk); err != nil {
		t.Fatal(err)
	}
	if tk.Supervise == nil || len(tk.Supervise.Agents) != 0 {
		t.Errorf("an empty-catalog supervisor lost its supervise section: %s", b)
	}
	// And an ordinary job keeps the task it always had.
	b, err = taskFor(harness(t, "  env: {REGION: eu}\n"), nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "supervise") {
		t.Errorf("an ordinary job's task grew a supervise section:\n%s", b)
	}
}

func TestSupervisorJobTaskReachesTheGuestWithItsAgents(t *testing.T) {
	r, _, p := sessionRunner(t, 0)
	sup, agents := supBundle(t, "")
	id, err := r.SubmitBundle(sup, agents)
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, id, StateRunning)
	specs := waitSpecs(t, p, 1)
	if len(specs) != 1 {
		t.Fatalf("%d specs, want the supervisor's own", len(specs))
	}
	if !strings.Contains(string(specs[0].Task), `"agents":["other","worker"]`) {
		t.Errorf("the task handed to the guest does not name its agents, in order:\n%s", specs[0].Task)
	}
}

// The UI has to show "Supervised by" and "approved today: n / N" from the
// job alone: who watches it, and the supervisor's own limit, are written on
// the job when it starts, not looked up later from a harness that may have
// been edited since.

func TestJobRecordsItsSupervisorAndLimit(t *testing.T) {
	r, _, _ := sessionRunner(t, 0)
	sup, agents := supBundle(t, "")
	supID, err := r.SubmitBundle(sup, agents)
	if err != nil {
		t.Fatal(err)
	}
	j, ok := r.Get(supID)
	if !ok {
		t.Fatal("the supervisor job is not there")
	}
	if j.Supervisor != "" {
		t.Errorf("the supervisor names a supervisor of its own: %q", j.Supervisor)
	}
	agentID, err := r.Submit(agents[0])
	if err != nil {
		t.Fatal(err)
	}
	aj, ok := r.Get(agentID)
	if !ok {
		t.Fatal("the agent job is not there")
	}
	if aj.Supervisor != "boss" {
		t.Errorf("the agent job says it is supervised by %q, want boss", aj.Supervisor)
	}
}

func TestSupervisorJobCarriesItsApproveLimit(t *testing.T) {
	r, eg, sup, _ := approveFixture(t, true, 7)
	j, ok := r.Get(sup)
	if !ok {
		t.Fatal("the supervisor job is not there")
	}
	if j.Supervise == nil || j.Supervise.MaxPerDay != 7 {
		t.Errorf("the job does not carry its approve limit: %+v", j.Supervise)
	}
	_ = eg
}

// ApprovalDecisions with no job says everything the runner has decided
// lately: the Approvals page shows who decided what, across every job.
func TestApprovalDecisionsWithoutAJobListThemAll(t *testing.T) {
	r, eg, _, agent := approveFixture(t, true, 5)
	id, result := gate(t, r, eg, agent)
	if err := r.Decide(id, true); err != nil {
		t.Fatal(err)
	}
	_ = waitGate(t, result)
	if got := r.ApprovalDecisions(""); len(got) != 1 || got[0].JobID != agent {
		t.Errorf("all decisions = %+v, want the one for the agent", got)
	}
	if got := r.ApprovalDecisions(agent); len(got) != 1 {
		t.Errorf("the agent's decisions = %+v, want one", got)
	}
	if got := r.ApprovalDecisions("job-nobody"); len(got) != 0 {
		t.Errorf("a stranger's job has decisions: %+v", got)
	}
}

// The sidebar groups agents under their supervisor, and the supervisor's
// own page names who it watches: both read the job, so the agent names
// travel on it from the start - even for a supervisor that may not approve
// anything, and after a restart.
func TestSupervisorJobCarriesItsAgents(t *testing.T) {
	r, _, _ := sessionRunner(t, 0)
	sup, agents := supBundle(t, "")
	id, err := r.SubmitBundle(sup, agents)
	if err != nil {
		t.Fatal(err)
	}
	j, ok := r.Get(id)
	if !ok {
		t.Fatal("the supervisor job is not there")
	}
	if j.Supervise == nil {
		t.Fatal("the supervisor job carries no supervise state")
	}
	if got := strings.Join(j.Supervise.Agents, ","); got != "other,worker" {
		t.Errorf("the job lists %q, want its agents in order", got)
	}
	// A decision must not drop them.
	if err := r.DecideAsSupervisor(id, "approval-none", false, "no", r.cfg.Now()); err == nil {
		t.Error("a decision about a stranger's gate was accepted")
	}
	j, _ = r.Get(id)
	if got := strings.Join(j.Supervise.Agents, ","); got != "other,worker" {
		t.Errorf("after a refused decision the job lists %q", got)
	}
	// And so must taking approving away.
	if err := r.RevokeApprove(id); err != nil {
		t.Fatal(err)
	}
	j, _ = r.Get(id)
	if got := strings.Join(j.Supervise.Agents, ","); got != "other,worker" {
		t.Errorf("after a revoke the job lists %q", got)
	}
}

// init only tells the supervisor about answering gates when it may: the
// task says so, and the sentence is appended for it.
func TestTaskOfAnApprovingSupervisorSaysSo(t *testing.T) {
	sup, agents := supBundle(t, "")
	cat := map[string]*spec.Harness{"worker": agents[0], "other": agents[1]}
	b, err := taskFor(sup, nil, nil, nil, cat)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"approve":true`) {
		t.Errorf("a supervisor without approving carries approve in its task:\n%s", b)
	}
	sup.Spec.Supervise.Approve = spec.SuperviseApprove{Enabled: true, MaxPerDay: 3}
	b, err = taskFor(sup, nil, nil, nil, cat)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"approve":true`) {
		t.Errorf("an approving supervisor's task does not say so:\n%s", b)
	}
}
