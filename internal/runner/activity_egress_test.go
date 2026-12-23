package runner

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/budget"
)

const testJob = "job-0123456789abcdef"

// The first egress decision of a kind is an event at once; repeats in the
// same minute are counted and become one roll-up event with its own Seq
// when the minute rolls. Thirty per job and minute, then the rest count
// into a roll-up of their own.
func TestActivityEgressFoldAndCap(t *testing.T) {
	r := newRunner(t, &fakeProvider{}, 1)
	act := r.egressActivity(testJob, nil)
	for i := 0; i < 20; i++ {
		act("api.example.com", 443, false, "allowlist")
	}
	evs := r.ActivityAll()
	if len(evs) != 1 {
		t.Fatalf("20 identical denials wrote %d events, want 1", len(evs))
	}
	if evs[0].Verdict != "denied" || evs[0].Rule != "allowlist" || evs[0].Host != "api.example.com" {
		t.Errorf("the first event is %+v", evs[0])
	}
	r.rollActivity()
	evs = r.ActivityAll()
	if len(evs) != 2 {
		t.Fatalf("after the roll there are %d events, want 2", len(evs))
	}
	roll := evs[1]
	if roll.Count != 19 || roll.Host != "api.example.com" || roll.Seq <= evs[0].Seq {
		t.Errorf("the roll-up is %+v, want Count 19 on the same host with a newer Seq", roll)
	}

	act2 := r.egressActivity("job-000000000000000b", nil)
	for i := 0; i < 35; i++ {
		act2("h"+strconv.Itoa(i)+".example.com", 443, true, "")
	}
	var mine, others int
	for _, e := range r.ActivityAll() {
		if e.Kind != "egress" {
			continue
		}
		if e.Job == "job-000000000000000b" {
			mine++
		} else {
			others++
		}
	}
	if mine != 30 {
		t.Fatalf("35 distinct hosts wrote %d individual events, want the cap of 30", mine)
	}
	_ = others
	r.rollActivity()
	var capRoll ActivityEvent
	found := false
	for _, e := range r.ActivityAll() {
		if e.Kind == "egress" && e.Job == "job-000000000000000b" && e.Count > 0 {
			capRoll, found = e, true
		}
	}
	if !found || capRoll.Count != 5 || capRoll.Rule != "over-cap" {
		t.Errorf("the over-cap roll-up is %+v (found %v), want Count 5 rule over-cap", capRoll, found)
	}
}

// A failure to reach a host is not a denial; the host is judged by
// grammar, and a secret the job holds never rides along in a host name.
func TestActivityEgressHostGrammarAndMask(t *testing.T) {
	r := newRunner(t, &fakeProvider{}, 1)
	act := r.egressActivity(testJob, []string{"Sup3rSecret"})
	act("1.2.3.4", 443, false, "allowlist")
	act("bad host!", 443, false, "allowlist")
	act("sup3rsecret.example.com", 443, true, "")
	act("api.example.com", 443, false, "resolve")
	byHost := map[string]ActivityEvent{}
	for _, e := range r.ActivityAll() {
		if e.Kind == "egress" {
			byHost[e.Target] = e
		}
	}
	if e, ok := byHost["address"]; !ok || e.Host != "" {
		t.Errorf("an IP literal did not become target address without a host: %+v", e)
	}
	if e, ok := byHost["invalid"]; !ok || e.Host != "" {
		t.Errorf("junk did not become target invalid without a host: %+v", e)
	}
	if e, ok := byHost["secret"]; !ok || e.Host != "" {
		t.Errorf("the host holding the job's secret (lower case host, mixed-case secret) did not become target secret: %+v", e)
	}
	if e, ok := byHost["host"]; !ok || e.Verdict != "failed" {
		t.Errorf("the resolve failure is %+v, want verdict failed", e)
	}

	// What the masker does NOT catch, stated by test: a secret cut into
	// two labels. The secret "abc123" used as "abc.123.example.com" is
	// not a substring of the host and passes as a plain host. A
	// transformed or hashed secret passes as well. The ring still only
	// ever holds what grammar and the mask let through.
	r2 := newRunner(t, &fakeProvider{}, 1)
	act2 := r2.egressActivity(testJob, []string{"abc123"})
	act2("abc.123.example.com", 443, true, "")
	evs := r2.ActivityAll()
	if len(evs) != 1 || evs[0].Target != "host" || evs[0].Host != "abc.123.example.com" {
		t.Errorf("the two-label cut should pass unnoticed (documented limit), got %+v", evs)
	}
}

// The minute's roll also runs when a job ends: a summary that waits for
// the next event was phase 1's bug.
func TestActivityJobEndFlushesRoll(t *testing.T) {
	r := newRunner(t, &fakeProvider{}, 1)
	act := r.egressActivity(testJob, nil)
	act("api.example.com", 443, false, "allowlist")
	act("api.example.com", 443, false, "allowlist")
	j := &job{ID: testJob, Harness: "demo", State: StateQueued}
	r.transition(j, StateProvisioning, "")
	r.transition(j, StateCancelled, "")
	var rolled bool
	for _, e := range r.ActivityAll() {
		if e.Kind == "egress" && e.Count > 0 {
			rolled = true
		}
	}
	if !rolled {
		t.Error("the job ended and the pending count is still unwritten")
	}
}

// A gate answered is one event; a budget warns once at each threshold
// and stops once.
func TestActivityGateAndBudget(t *testing.T) {
	r := newRunner(t, &fakeProvider{}, 1)
	a := &pendingApproval{decided: make(chan error, 1), Approval: Approval{ID: "apr-1", JobID: testJob}}
	r.mu.Lock()
	r.approvals["apr-1"] = a
	r.mu.Unlock()
	if err := r.DecideAs("apr-1", true, "owner", ""); err != nil {
		t.Fatal(err)
	}
	var gate *ActivityEvent
	evs := r.ActivityAll()
	for i := range evs {
		if evs[i].Kind == "gate" {
			gate = &evs[i]
		}
	}
	if gate == nil || gate.Verdict != "allowed" || gate.Job != testJob {
		t.Fatalf("the answered gate is %+v, want one allowed gate event", gate)
	}

	j := &job{ID: testJob, Harness: "demo", State: StateRunning, cancel: func() {}}
	r.mu.Lock()
	r.jobs[testJob] = j
	r.mu.Unlock()
	var warns []int
	meter := budget.New(budget.Limits{MaxTokens: 100}, nil, func(reason string) {
		r.stopOverBudget(j, reason)
	})
	meter.OnWarn(func(pct int) {
		warns = append(warns, pct)
		r.activityAdd(ActivityBudget(testJob, true))
	})
	meter.Record(85, 0)
	meter.Record(10, 0)
	meter.Record(10, 0) // over the limit: the stop fires
	if len(warns) != 2 || warns[0] != 80 || warns[1] != 95 {
		t.Errorf("warnings %v, want 80 then 95", warns)
	}
	r.stopOverBudget(j, "again") // the second call must not write a second stop
	var stops, budgetWarns int
	for _, e := range r.ActivityAll() {
		if e.Kind != "budget" {
			continue
		}
		switch e.Level {
		case "error":
			stops++
		case "warn":
			budgetWarns++
		}
	}
	if stops != 1 {
		t.Errorf("%d budget stop events, want 1", stops)
	}
	if budgetWarns != 2 {
		t.Errorf("%d budget warn events, want 2", budgetWarns)
	}
	b, _ := json.Marshal(r.ActivityAll())
	if strings.Contains(string(b), "SECRETFREE") {
		t.Error("a sentinel rode along")
	}
}
