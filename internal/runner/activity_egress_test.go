package runner

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/budget"
)

const testJob = "job-0123456789abcdef"

// clockRunner is a runner whose now the test moves, so minutes can pass.
func clockRunner(t *testing.T) (*Runner, *time.Time) {
	t.Helper()
	now := time.Unix(6000, 0)
	r := &Runner{}
	r.cfg.Now = func() time.Time { return now }
	r.initActivity()
	return r, &now
}

// A denied host must never hide behind the cap: only NEW lines count
// against it, and the over-cap roll-up says allowed, denied and failed
// apart instead of calling everything denied.
func TestActivityEgressCapKeepsDenialsVisible(t *testing.T) {
	r, _ := clockRunner(t)
	say := r.egressActivity(testJob, "probe", nil)
	for range 100 {
		say("model.example.com", 443, true, "")
	}
	say("evil.example.org", 443, false, "allowlist")
	var denied, deniedEvil int
	for _, e := range r.ActivityAll() {
		if e.Kind != "egress" {
			continue
		}
		if e.Verdict == "denied" {
			denied++
			if e.Host == "evil.example.org" {
				deniedEvil++
			}
		}
	}
	if denied != 1 || deniedEvil != 1 {
		t.Fatalf("after 100 allowed connections and one refusal the refused host gave %d denied events (%d of them evil.example.org), want 1 and 1", denied, deniedEvil)
	}
	r.rollActivityJob(testJob)
	evs := r.ActivityAll()
	var total *ActivityEvent
	for i := range evs {
		if evs[i].Count == 99 {
			total = &evs[i]
		}
	}
	if total == nil || total.Verdict != "allowed" || total.Host != "model.example.com" {
		t.Errorf("the job-end total is %+v, want 99 repeats reported as allowed", total)
	}
	for _, e := range evs {
		if e.Verdict == "denied" && e.Count > 0 && e.Host == "" && e.Rule != "over-cap" {
			t.Errorf("allowed repeats reported as denied: %+v", e)
		}
	}
}

// Thirty NEW lines per verdict class per minute; the rest count into an
// over-cap roll-up that names its verdict, and the job's end flushes it.
func TestActivityEgressCapAndOverCap(t *testing.T) {
	r, _ := clockRunner(t)
	say := r.egressActivity("job-000000000000000b", "probe", nil)
	for i := range 35 {
		say("h"+strconv.Itoa(i)+".example.com", 443, true, "")
	}
	var mine int
	for _, e := range r.ActivityAll() {
		if e.Kind == "egress" && e.Job == "job-000000000000000b" {
			mine++
		}
	}
	if mine != 30 {
		t.Fatalf("35 distinct allowed hosts wrote %d events, want the cap of 30", mine)
	}
	r.rollActivityJob("job-000000000000000b")
	var capEv *ActivityEvent
	for _, e := range r.ActivityAll() {
		if e.Kind == "egress" && e.Job == "job-000000000000000b" && e.Rule == "over-cap" {
			capEv = &e
		}
	}
	if capEv == nil || capEv.Count != 5 || capEv.Verdict != "allowed" || capEv.Host != "" || capEv.Target != "" {
		t.Errorf("the over-cap roll-up is %+v, want Count 5 verdict allowed without host or target", capEv)
	}
}

// The minute roll must not forget a key: an allowed host writes its
// first line at once and its total at the job's end, nothing between;
// denied and failed roll once a minute and keep counting after.
func TestActivityAllowedNoMinuteRollDeniedRollsPerMinute(t *testing.T) {
	r, now := clockRunner(t)
	say := r.egressActivity(testJob, "probe", nil)
	for i := range 600 { // ten minutes, one allowed connection a second
		say("model.example.com", 443, true, "")
		*now = now.Add(time.Second)
		if i%30 == 29 {
			r.rollActivity()
		}
	}
	if evs := r.ActivityAll(); len(evs) != 1 {
		t.Fatalf("ten steady minutes to one allowed host wrote %d events, want only the first", len(evs))
	}
	r.rollActivityJob(testJob)
	if evs := r.ActivityAll(); len(evs) != 2 || evs[1].Count != 599 {
		t.Errorf("after the job's end: %+v, want the first plus a total of 599", r.ActivityAll())
	}

	r2, now2 := clockRunner(t)
	say2 := r2.egressActivity(testJob, "probe", nil)
	for i := range 180 { // three minutes of steady denials
		say2("evil.example.org", 443, false, "allowlist")
		*now2 = now2.Add(time.Second)
		if i%30 == 29 {
			r2.rollActivity()
		}
	}
	var first, rolls int
	for _, e := range r2.ActivityAll() {
		if e.Count > 0 {
			rolls++
		} else {
			first++
		}
	}
	if first != 1 || rolls < 2 {
		t.Errorf("three minutes of steady denials: %d firsts and %d rolls, want 1 and at least 2", first, rolls)
	}
}

// A key quiet for a whole minute is forgotten, and the fold state of a
// finished job is dropped, so neither grows without bound.
func TestActivityFoldForgetsQuietAndEnd(t *testing.T) {
	r, now := clockRunner(t)
	say := r.egressActivity(testJob, "probe", nil)
	say("evil.example.org", 443, false, "allowlist")
	*now = now.Add(2 * time.Minute)
	r.rollActivity()
	if len(r.activityFold) != 0 {
		t.Errorf("a key quiet for two minutes is still held: %d entries", len(r.activityFold))
	}
	say("evil.example.org", 443, false, "allowlist")
	var firsts int
	for _, e := range r.ActivityAll() {
		if e.Kind == "egress" && e.Count == 0 {
			firsts++
		}
	}
	if firsts != 2 {
		t.Errorf("the forgotten key wrote %d first events, want 2 (forgotten means the next is new)", firsts)
	}
	r.rollActivityJob(testJob)
	if len(r.activityJobs) != 0 {
		t.Errorf("after the job's end %d job entries are still held", len(r.activityJobs))
	}
	// A late refusal after the end recreates nothing that survives.
	say("late.example.org", 443, false, "allowlist")
	*now = now.Add(2 * time.Minute)
	r.rollActivity()
	if len(r.activityJobs) != 0 || len(r.activityFold) != 0 {
		t.Errorf("a late refusal after the end left %d jobs and %d folds behind", len(r.activityJobs), len(r.activityFold))
	}
}

// A trailing dot is normalised the way the policy normalises it, not
// logged as an invalid host.
func TestActivityEgressTrailingDot(t *testing.T) {
	r, _ := clockRunner(t)
	r.egressActivity(testJob, "probe", nil)("api.example.com.", 443, true, "")
	evs := r.ActivityAll()
	if len(evs) != 1 || evs[0].Target != "host" || evs[0].Host != "api.example.com" {
		t.Errorf("the trailing dot gave %+v, want host api.example.com", evs)
	}
}

// The gate's timeout event is written under r.mu and only while the
// request is still undecided: a decision at the same moment wins.
func TestActivityGateTimeoutOnce(t *testing.T) {
	r := newRunner(t, &fakeProvider{}, 1)
	r.cfg.ApprovalTimeout = 20 * time.Millisecond
	j := &job{ID: testJob, Harness: "demo", State: StateQueued}
	j.ctx, j.cancel = context.WithCancel(context.Background())
	defer j.cancel()
	go func() { _ = r.awaitApproval(r.root, j, ApprovalRequest{Host: "probe.example"}) }()
	var evs []ActivityEvent
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		evs = gateEvents(r)
		if len(evs) >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // let a second event land if it would
	evs = gateEvents(r)
	if len(evs) != 1 || evs[0].Verdict != "denied" || evs[0].Rule != "timed-out" {
		t.Errorf("the timeout gave %+v, want one denied timed-out gate event", evs)
	}
	// A decided gate never also times out.
	r2 := newRunner(t, &fakeProvider{}, 1)
	a := &pendingApproval{decided: make(chan error, 1), Approval: Approval{ID: "apr-1", JobID: testJob}}
	r2.mu.Lock()
	r2.approvals["apr-1"] = a
	r2.mu.Unlock()
	if err := r2.DecideAs("apr-1", true, "owner", ""); err != nil {
		t.Fatal(err)
	}
	for _, e := range gateEvents(r2) {
		if e.Rule == "timed-out" {
			t.Errorf("a decided gate also timed out: %+v", e)
		}
	}
}

func gateEvents(r *Runner) []ActivityEvent {
	var out []ActivityEvent
	for _, e := range r.ActivityAll() {
		if e.Kind == "gate" {
			out = append(out, e)
		}
	}
	return out
}

// The budget event says which warning it is, and a jump past 95% warns
// 95 once - it never later claims the 80% was only now crossed.
func TestActivityBudgetPercentAndJump(t *testing.T) {
	r := newRunner(t, &fakeProvider{}, 1)
	j := &job{ID: testJob, Harness: "demo", State: StateRunning, cancel: func() {}}
	r.mu.Lock()
	r.jobs[testJob] = j
	r.mu.Unlock()
	var warns []int
	m := budget.New(budget.Limits{MaxTokens: 1000}, nil, func(reason string) {
		r.stopOverBudget(j, reason)
	})
	m.OnWarn(func(pct int) {
		warns = append(warns, pct)
		r.activityAdd(ActivityBudget(testJob, "probe", true, pct))
	})
	for _, n := range []int64{960, 1, 1} {
		m.Record(n, 0)
	}
	if len(warns) != 1 || warns[0] != 95 {
		t.Errorf("a jump to 96%% warned %v, want [95]", warns)
	}
	for _, e := range r.ActivityAll() {
		if e.Kind == "budget" && e.Level == "warn" && e.Percent != 95 {
			t.Errorf("the budget warning does not say 95: %+v", e)
		}
	}
	// The normal path still warns 80 and then 95.
	var second []int
	m2 := budget.New(budget.Limits{MaxTokens: 1000}, nil, nil)
	m2.OnWarn(func(pct int) { second = append(second, pct) })
	m2.Record(850, 0)
	m2.Record(100, 0)
	if len(second) != 2 || second[0] != 80 || second[1] != 95 {
		t.Errorf("the steady path warned %v, want [80 95]", second)
	}
}

// The first decision of a kind is an event at once; repeats count up
// and become one roll-up with its own Seq. Failures are not denials;
// hosts are judged by grammar, and a secret the job holds never rides
// along in a host name.
func TestActivityEgressHostGrammarAndMask(t *testing.T) {
	r, _ := clockRunner(t)
	act := r.egressActivity(testJob, "probe", []string{"Sup3rSecret"})
	act("1.2.3.4", 443, false, "allowlist")
	act("bad host!", 443, false, "allowlist")
	act("sup3rsecret.example.com", 443, true, "")
	act("api.example.com", 443, false, "resolve")
	byTarget := map[string]ActivityEvent{}
	for _, e := range r.ActivityAll() {
		if e.Kind == "egress" {
			byTarget[e.Target] = e
		}
	}
	if e, ok := byTarget["address"]; !ok || e.Host != "" {
		t.Errorf("an IP literal did not become target address without a host: %+v", e)
	}
	if e, ok := byTarget["invalid"]; !ok || e.Host != "" {
		t.Errorf("junk did not become target invalid without a host: %+v", e)
	}
	if e, ok := byTarget["secret"]; !ok || e.Host != "" {
		t.Errorf("the host holding the job's secret (lower case host, mixed-case secret) did not become target secret: %+v", e)
	}
	if e, ok := byTarget["host"]; !ok || e.Verdict != "failed" {
		t.Errorf("the resolve failure is %+v, want verdict failed", e)
	}

	// What the masker does NOT catch, stated by test: a secret cut into
	// two labels. The secret "abc123" used as "abc.123.example.com" is
	// not a substring of the host and passes as a plain host. A
	// transformed or hashed secret passes as well.
	r2, _ := clockRunner(t)
	act2 := r2.egressActivity(testJob, "probe", []string{"abc123"})
	act2("abc.123.example.com", 443, true, "")
	evs := r2.ActivityAll()
	if len(evs) != 1 || evs[0].Target != "host" || evs[0].Host != "abc.123.example.com" {
		t.Errorf("the two-label cut should pass unnoticed (documented limit), got %+v", evs)
	}
	b, _ := json.Marshal(r.ActivityAll())
	if strings.Contains(string(b), "SECRETFREE") {
		t.Error("a sentinel rode along")
	}
}

// A gate answered is one event; the budget stop is recorded once even
// though several doors call it.
func TestActivityGateAndBudget(t *testing.T) {
	r := newRunner(t, &fakeProvider{}, 1)
	a := &pendingApproval{decided: make(chan error, 1), Approval: Approval{ID: "apr-1", JobID: testJob}}
	r.mu.Lock()
	r.approvals["apr-1"] = a
	r.mu.Unlock()
	if err := r.DecideAs("apr-1", true, "owner", ""); err != nil {
		t.Fatal(err)
	}
	evs := r.ActivityAll()
	var gate *ActivityEvent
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
	m := budget.New(budget.Limits{MaxTokens: 100}, nil, func(reason string) { r.stopOverBudget(j, reason) })
	m.OnWarn(func(pct int) { r.activityAdd(ActivityBudget(testJob, "probe", true, pct)) })
	m.Record(85, 0)
	m.Record(10, 0)
	m.Record(10, 0) // over the limit: the stop fires
	r.stopOverBudget(j, "again")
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
}

// The minute's roll also runs when a job ends: a summary that waits for
// the next event was phase 1's bug.
func TestActivityJobEndFlushesRoll(t *testing.T) {
	r := newRunner(t, &fakeProvider{}, 1)
	act := r.egressActivity(testJob, "probe", nil)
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

// A local model thinks longer than a minute: an allowed key is kept for
// thirty minutes of quiet, so an hour of a model
// call every 150 s is the first line and the job's total - two events,
// not twenty-four. Denied and failed keys stay forgotten after a
// minute. The job's end still drops everything.
func TestActivityAllowedKeyKeptThirtyMinutes(t *testing.T) {
	r, now := clockRunner(t)
	say := r.egressActivity(testJob, "probe", nil)
	for range 24 { // an hour, one call every 150 s
		say("model.example.com", 443, true, "")
		*now = now.Add(150 * time.Second)
		r.rollActivity()
	}
	if evs := r.ActivityAll(); len(evs) != 1 {
		t.Fatalf("an hour of model calls wrote %d events, want only the first", len(evs))
	}
	r.rollActivityJob(testJob)
	if evs := r.ActivityAll(); len(evs) != 2 || evs[1].Count != 23 {
		t.Errorf("after the hour and the job's end: %+v, want the first plus a total of 23", r.ActivityAll())
	}

	r2, now2 := clockRunner(t)
	quiet := r2.egressActivity(testJob, "probe", nil)
	quiet("model.example.com", 443, true, "")
	quiet("model.example.com", 443, true, "")
	*now2 = now2.Add(31 * time.Minute)
	r2.rollActivity()
	evs := r2.ActivityAll()
	if len(evs) != 2 || evs[1].Count != 1 {
		t.Errorf("thirty-one minutes of quiet gave %+v, want the first plus its flushed total of 1", evs)
	}
	if len(r2.activityFold) != 0 {
		t.Errorf("the allowed key survived its thirty quiet minutes: %d entries", len(r2.activityFold))
	}
}

// The reader's loop: batches of at most 500, and the handler reads on
// until a batch comes back empty before waiting - 1,200 events already
// in the ring arrive whole without a single new event, and the wait
// channel is handed over so nothing slips between reading and waiting.
func TestActivityAfterReadsToEmpty(t *testing.T) {
	r, _ := clockRunner(t)
	for range 1200 {
		r.activityAdd(ActivityGate(testJob, "probe", "denied", ""))
	}
	var got int
	var after uint64
	for {
		evs, more := r.ActivityAfter(after, 500)
		if len(evs) == 0 {
			if more == nil {
				t.Fatal("the wait channel is missing")
			}
			break
		}
		if len(evs) > 500 {
			t.Fatalf("a batch carried %d events, want at most 500", len(evs))
		}
		got += len(evs)
		after = evs[len(evs)-1].Seq
		if got > 5000 {
			t.Fatal("the loop never reached an empty batch")
		}
	}
	if got != 1200 {
		t.Errorf("the cursor delivered %d events, want all 1200", got)
	}
}
