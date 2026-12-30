package runner

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// A supervisor may decide its agents' approval gates only when its harness says
// so, only about its own agents, only under a daily limit, and only until a
// person takes it away. Every one of those is a refusal a guest has to be able
// to tell apart, and every decision is stored with who made it and why.

// perJobEgress keeps each job's own local API and its Approver, so a test can
// stand in for that job's guest without disturbing the others.
type perJobEgress struct {
	mu      sync.Mutex
	local   map[string]http.Handler
	approve map[string]Approver
}

func (c *perJobEgress) factory(ej EgressJob) (sandbox.Proxy, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.local == nil {
		c.local = map[string]http.Handler{}
		c.approve = map[string]Approver{}
	}
	c.local[ej.JobID] = ej.Local
	c.approve[ej.JobID] = ej.Approve
	return nopProxy{}, nil
}

func (c *perJobEgress) handler(t *testing.T, id string) http.Handler {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	h := c.local[id]
	if h == nil {
		t.Fatalf("job %s has no local API", id)
	}
	return h
}

func (c *perJobEgress) approver(t *testing.T, id string) Approver {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.approve[id]
	if a == nil {
		t.Fatalf("job %s has no approver", id)
	}
	return a
}

// approveFixture returns a running supervisor (with approve as asked) and a
// live, gated session agent named worker, plus the per-job APIs.
// approveBundleDoc and approveAgentDoc are the pair behind the approval
// fixtures: a supervisor with an approve budget and one agent whose DELETE
// waits at a gate.
func approveBundleDoc(enabled bool, maxPerDay int) string {
	approve := "false"
	if enabled {
		approve = "true"
	}
	return "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: boss}\nspec:\n" +
		"  runtime: claude-code\n  prompt: watch over them\n" +
		"  model: {name: m, endpoint: 'https://api.example', credential: modelkey}\n" +
		"  permissions:\n    credentials: [modelkey]\n    network:\n      egress:\n        - {host: api.example, ports: [443]}\n" +
		"  session: {}\n  supervise: {maxStarts: 4, approve: {enabled: " + approve + ", maxPerDay: " + strconv.Itoa(maxPerDay) + "}}\n" +
		"---\n" + approveAgentDoc()
}

func approveAgentDoc() string {
	return "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: worker}\nspec:\n" +
		"  runtime: claude-code\n  prompt: work\n  model: {name: m, endpoint: 'https://api.example'}\n" +
		"  approvals: {requireFor: [http.delete]}\n" +
		"  permissions: {network: {egress: [{host: api.example, ports: [443]}, {host: example.com, ports: [443]}]}}\n" +
		"  supervisor: boss\n  session: {idleTimeout: 5m}\n"
}

func approveFixture(t *testing.T, enabled bool, maxPerDay int) (*Runner, *perJobEgress, string, string) {
	t.Helper()
	eg := &perJobEgress{}
	p := newFakeProvider()
	p.block = true
	r, err := New(Config{Provider: p, Images: []string{"base", "claude-code"}, MaxConcurrent: 8, Egress: eg.factory})
	if err != nil {
		t.Fatal(err)
	}
	// Answer anything still waiting before shutting down: a gate left pending
	// holds its agent, and Shutdown would wait for it - which turns a failed
	// assertion into a ten-minute timeout with no message about the assertion.
	t.Cleanup(func() {
		for _, a := range r.Approvals() {
			_ = r.Decide(a.ID, true)
		}
		close(p.release)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})

	sup, agents, err := spec.ParseBundle([]byte(approveBundleDoc(enabled, maxPerDay)))
	if err != nil {
		t.Fatalf("the bundle was refused: %v", err)
	}
	supID, err := r.SubmitBundle(sup, agents)
	if err != nil {
		t.Fatalf("SubmitBundle: %v", err)
	}
	waitState(t, r, supID, StateRunning)
	agentID, err := r.Submit(harnessDoc(t, approveAgentDoc()))
	if err != nil {
		t.Fatalf("the agent was refused: %v", err)
	}
	waitState(t, r, agentID, StateRunning)
	return r, eg, supID, agentID
}

// waitGate reads a gate's answer with a bound. A test that blocks on a channel
// instead of failing turns a missing feature into a ten-minute timeout with no
// word about what was expected.
func waitGate(t *testing.T, result chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("the gate was never answered")
		return nil
	}
}

// gate makes the agent ask for one decision and returns its id.
func gate(t *testing.T, r *Runner, eg *perJobEgress, agentID string) (string, chan error) {
	t.Helper()
	approve := eg.approver(t, agentID)
	result := make(chan error, 1)
	go func() {
		result <- approve(context.Background(), ApprovalRequest{Actions: []string{"http.delete"}, Method: "DELETE", Host: "example.com", Path: "/x"})
	}()
	pending := waitPending(t, r, 1)
	return pending[0].ID, result
}

func TestSuperviseAPIApprovesForItsAgent(t *testing.T) {
	r, eg, sup, agent := approveFixture(t, true, 5)
	id, result := gate(t, r, eg, agent)

	h := eg.handler(t, sup)
	rec := superviseGet(t, h, "/hcc/v1/supervise/approvals")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET approvals = %d: %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), id) {
		t.Errorf("its agent's gate is not listed:\n%s", rec.Body)
	}
	dec := supervisePost(t, h, "/hcc/v1/supervise/approvals/"+id, `{"approve":true,"reason":"the push the person asked for"}`)
	if dec.Code != http.StatusOK {
		t.Fatalf("decide = %d: %s", dec.Code, dec.Body)
	}
	if err := waitGate(t, result); err != nil {
		t.Errorf("the gate was not opened: %v", err)
	}
	// The agent's conversation says who decided and why: an audit trail a
	// person can read without the runner's logs.
	evs, err := r.SessionEvents(agent, 0)
	if err != nil {
		t.Fatal(err)
	}
	var told bool
	for _, e := range evs {
		if strings.Contains(e.Text, "the push the person asked for") {
			told = true
			if e.Author != AuthorSupervisor {
				t.Errorf("the decision is authored %q", e.Author)
			}
			if e.Kind != EventNotice {
				t.Errorf("the decision is kind %q, want %q", e.Kind, EventNotice)
			}
		}
	}
	if !told {
		t.Errorf("the decision is not in the agent's conversation:\n%v", evs)
	}
	// And the runner keeps it as a decision, with the decider named.
	ds := r.ApprovalDecisions(agent)
	if len(ds) != 1 || ds[0].DecidedBy != AuthorSupervisor || !ds[0].Approved {
		t.Errorf("decisions = %+v, want one approval by the supervisor", ds)
	}
}

// TestSuperviseAPIApproveRoutesAbsentWhenDisabled: approve is off by default,
// and off means the guest has nothing to call.
func TestSuperviseAPIApproveRoutesAbsentWhenDisabled(t *testing.T) {
	r, eg, sup, agent := approveFixture(t, false, 5)
	id, result := gate(t, r, eg, agent)
	h := eg.handler(t, sup)
	if rec := superviseGet(t, h, "/hcc/v1/supervise/approvals"); rec.Code != http.StatusNotFound {
		t.Errorf("a supervisor with approve off can list gates: %d %s", rec.Code, rec.Body)
	}
	if rec := supervisePost(t, h, "/hcc/v1/supervise/approvals/apr-x", `{"approve":true,"reason":"because"}`); rec.Code != http.StatusNotFound {
		t.Errorf("a supervisor with approve off can decide: %d %s", rec.Code, rec.Body)
	}
	// The gate still belongs to a person: they can answer it, and did.
	if err := r.Decide(id, true); err != nil {
		t.Errorf("a person cannot answer a gate a supervisor may not: %v", err)
	}
	if err := waitGate(t, result); err != nil {
		t.Errorf("the person's answer did not open the gate: %v", err)
	}
}

// TestSuperviseAPIFirstDecisionWins: two deciders can reach the same gate - a
// person and a supervisor, or two live jobs of the same supervisor harness. The
// first answer stands and the second is told, in a code it can check, that the
// gate is already answered.
func TestSuperviseAPIFirstDecisionWins(t *testing.T) {
	r, eg, sup, agent := approveFixture(t, true, 5)
	id, result := gate(t, r, eg, agent)
	if err := r.Decide(id, true); err != nil {
		t.Fatal(err)
	}
	if err := waitGate(t, result); err != nil {
		t.Errorf("the person's answer did not open the gate: %v", err)
	}
	dec := supervisePost(t, eg.handler(t, sup), "/hcc/v1/supervise/approvals/"+id, `{"approve":false,"reason":"too late"}`)
	if dec.Code != http.StatusConflict {
		t.Errorf("a second decision = %d, want 409: %s", dec.Code, dec.Body)
	}
	// A person answering twice hears the same thing.
	if err := r.Decide(id, false); !errors.Is(err, ErrAlreadyDecided) {
		t.Errorf("a second answer by a person = %v, want ErrAlreadyDecided", err)
	}
}

// TestSuperviseAPIApproveBudget: the limit counts approvals and not denials, so
// a supervisor is never pushed to approve to save its allowance, and the refusal
// says what is spent.
func TestSuperviseAPIApproveBudget(t *testing.T) {
	r, eg, sup, agent := approveFixture(t, true, 1)
	h := eg.handler(t, sup)

	id, result := gate(t, r, eg, agent)
	supervisePost(t, h, "/hcc/v1/supervise/approvals/"+id, `{"approve":false,"reason":"not this one"}`)
	if err := waitGate(t, result); err == nil {
		t.Error("a denial did not deny")
	}
	// Denying cost nothing, so the one approval is still ahead of it.
	id2, result2 := gate(t, r, eg, agent)
	if rec := supervisePost(t, h, "/hcc/v1/supervise/approvals/"+id2, `{"approve":true,"reason":"fine"}`); rec.Code != http.StatusOK {
		t.Fatalf("the denial spent the budget: %d %s", rec.Code, rec.Body)
	}
	_ = waitGate(t, result2)
	// Now it is used up.
	id3, result3 := gate(t, r, eg, agent)
	rec := supervisePost(t, h, "/hcc/v1/supervise/approvals/"+id3, `{"approve":true,"reason":"again"}`)
	if rec.Code != http.StatusForbidden {
		t.Errorf("a spent budget = %d, want 403: %s", rec.Code, rec.Body)
	}
	if body := rec.Body.String(); !strings.Contains(body, "1") {
		t.Errorf("the refusal does not say the limit:\n%s", body)
	}
	// A denial is still allowed when the budget is gone: refusing costs nothing.
	_ = r
	if rec := supervisePost(t, h, "/hcc/v1/supervise/approvals/"+id3, `{"approve":false,"reason":"no"}`); rec.Code != http.StatusOK {
		t.Errorf("a denial after the budget = %d, want 200: %s", rec.Code, rec.Body)
	}
	_ = waitGate(t, result3)
}

// TestSuperviseAPIApproveTakenAway: the person's button works at once and the
// refusal says who stopped it, so the supervisor does not retry all day.
func TestSuperviseAPIApproveTakenAway(t *testing.T) {
	r, eg, sup, agent := approveFixture(t, true, 50)
	id, result := gate(t, r, eg, agent)
	if err := r.RevokeApprove(sup); err != nil {
		t.Fatal(err)
	}
	rec := supervisePost(t, eg.handler(t, sup), "/hcc/v1/supervise/approvals/"+id, `{"approve":true,"reason":"please"}`)
	if rec.Code != http.StatusForbidden {
		t.Errorf("after revoke = %d, want 403: %s", rec.Code, rec.Body)
	}
	// The sentence echoes the button a person pressed ("Take away approving"),
	// so the supervisor's own words and the UI's are the same thing.
	if body := rec.Body.String(); !strings.Contains(strings.ToLower(body), "took approving away") {
		t.Errorf("the refusal does not say a person stopped it:\n%s", body)
	}
	// The gate is still there for a person to answer.
	if err := r.Decide(id, true); err != nil {
		t.Errorf("a person cannot answer what the supervisor may not: %v", err)
	}
	_ = waitGate(t, result)
}

// TestSuperviseAPIApproveRefusesALargeOrEmptyReason: the reason is the audit
// trail, so it has to exist and has to be one line.
func TestSuperviseAPIApproveRefusesALargeOrEmptyReason(t *testing.T) {
	r, eg, sup, agent := approveFixture(t, true, 5)
	h := eg.handler(t, sup)
	for name, body := range map[string]string{
		"empty":  `{"approve":true}`,
		"long":   `{"approve":true,"reason":"` + strings.Repeat("x", 600) + `"}`,
		"absurd": `{"approve":true,"reason":"` + strings.Repeat("y", 60000) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			id, result := gate(t, r, eg, agent)
			rec := supervisePost(t, h, "/hcc/v1/supervise/approvals/"+id, body)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("%s reason = %d, want 400: %s", name, rec.Code, rec.Body)
			}
			// Answer the gate so the agent is not left waiting.
			if err := r.Decide(id, true); err != nil {
				t.Error(err)
			}
			_ = waitGate(t, result)
		})
	}
}

// TestSuperviseAPIApprovesOnlyItsAgentsGates: a gate of a job it was not given
// is not its business.
func TestSuperviseAPIApprovesOnlyItsAgentsGates(t *testing.T) {
	r, eg, sup, _ := approveFixture(t, true, 5)
	other, err := r.Submit(harnessDoc(t, "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: stranger}\nspec:\n"+
		"  runtime: claude-code\n  prompt: somebody else's business\n  model: {name: m, endpoint: 'https://api.example'}\n"+
		"  approvals: {requireFor: [http.delete]}\n"+
		"  permissions: {network: {egress: [{host: api.example, ports: [443]}, {host: example.com, ports: [443]}]}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, other, StateRunning)
	approve := eg.approver(t, other)
	result := make(chan error, 1)
	go func() {
		result <- approve(context.Background(), ApprovalRequest{Actions: []string{"http.delete"}, Method: "DELETE", Host: "example.com", Path: "/y"})
	}()
	pending := waitPending(t, r, 1)
	rec := supervisePost(t, eg.handler(t, sup), "/hcc/v1/supervise/approvals/"+pending[0].ID, `{"approve":true,"reason":"mine?"}`)
	if rec.Code != http.StatusNotFound {
		t.Errorf("it decided a stranger's gate: %d %s", rec.Code, rec.Body)
	}
	if err := r.Decide(pending[0].ID, false); err != nil {
		t.Error(err)
	}
	_ = waitGate(t, result)
	// And its own list stays empty.
	list := superviseGet(t, eg.handler(t, sup), "/hcc/v1/supervise/approvals")
	var out struct {
		Approvals []json.RawMessage `json:"approvals"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &out); err != nil {
		t.Fatalf("decoding %s: %v", list.Body, err)
	}
	if len(out.Approvals) != 0 {
		t.Errorf("a stranger's gate is listed as its own:\n%s", list.Body)
	}
}

// TestSuperviseAPIDecidesAGateOfAnAgentWithoutSession: the decision is a fait
// accompli the moment the gate opens. A notice that cannot be delivered - an
// agent run without a session, or one already pruned - must not turn it into a
// refused response: the supervisor would tell its own prompt it had failed,
// and a retry would be told "already decided" with its budget gone.
func TestSuperviseAPIDecidesAGateOfAnAgentWithoutSession(t *testing.T) {
	r, eg, sup, _ := approveFixture(t, true, 5)
	agent, err := r.Submit(harnessDoc(t, "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: worker}\nspec:\n"+
		"  runtime: claude-code\n  prompt: work\n  model: {name: m, endpoint: 'https://api.example'}\n"+
		"  approvals: {requireFor: [http.delete]}\n"+
		"  permissions: {network: {egress: [{host: api.example, ports: [443]}, {host: example.com, ports: [443]}]}}\n"+
		"  supervisor: boss\n"))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, agent, StateRunning)
	id, result := gate(t, r, eg, agent)
	rec := supervisePost(t, eg.handler(t, sup), "/hcc/v1/supervise/approvals/"+id, `{"approve":true,"reason":"it is fine"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("decide of a sessionless agent's gate = %d: %s", rec.Code, rec.Body)
	}
	if err := waitGate(t, result); err != nil {
		t.Errorf("the gate was not opened: %v", err)
	}
}

// TestRevokeApproveDoesNotRewriteAJobUnderReaders: a job handed to List or Get
// is a snapshot a reader marshals without the runner's lock. The job embeds its
// stored Job by value, but Supervise is a pointer - so revoking has to replace
// the pointer, the way a decision does, not write through it while somebody
// is reading what it points at.
func TestRevokeApproveDoesNotRewriteAJobUnderReaders(t *testing.T) {
	r, eg, sup, agent := approveFixture(t, true, 5)
	id, result := gate(t, r, eg, agent)
	rec := supervisePost(t, eg.handler(t, sup), "/hcc/v1/supervise/approvals/"+id, `{"approve":true,"reason":"fine"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("decide = %d: %s", rec.Code, rec.Body)
	}
	_ = waitGate(t, result)
	before, ok := r.Get(sup)
	if !ok || before.Supervise == nil {
		t.Fatal("the decision left no state on the supervisor's job")
	}
	if err := r.RevokeApprove(sup); err != nil {
		t.Fatal(err)
	}
	if before.Supervise.ApproveRevoked {
		t.Error("revoking approving rewrote the snapshot a reader was holding")
	}
	now, _ := r.Get(sup)
	if !now.Supervise.ApproveRevoked {
		t.Error("a fresh read does not see that approving was taken away")
	}
	if len(now.Supervise.ApprovalsAt) != len(before.Supervise.ApprovalsAt) {
		t.Errorf("revoking lost the spent budget: %v -> %v", before.Supervise.ApprovalsAt, now.Supervise.ApprovalsAt)
	}
}

// A gate whose agent's run ended went with the run. The supervisor is
// not being doubted about ownership here - the truth is that the gate is
// gone, and the answer should say so (seen live on a real runner).
func TestSuperviseDecideGateGoneSaysGone(t *testing.T) {
	r, eg, sup, agent := approveFixture(t, true, 5)
	gateID, _ := gate(t, r, eg, agent)
	if err := r.Cancel(agent); err != nil {
		t.Fatal(err)
	}
	waitState(t, r, agent, StateCancelled)
	rec := supervisePost(t, eg.handler(t, sup), "/hcc/v1/supervise/approvals/"+gateID, `{"approve":true,"reason":"late"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code %d body %s", rec.Code, rec.Body)
	}
	if b := rec.Body.String(); !strings.Contains(b, "gone") || strings.Contains(b, "not one of yours") {
		t.Errorf("wording: %s", b)
	}
}
