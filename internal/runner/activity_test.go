package runner

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The ring keeps the newest events, and a cursor over it sees only what
// comes after its position - the reader of /v1/activity reads the ring,
// it is never handed a channel of drops.
func TestActivityRingAndCursor(t *testing.T) {
	r := newRunner(t, &fakeProvider{}, 1)
	for i := 1; i <= 2100; i++ {
		r.activityAdd(ActivityToolFetch("", "", "claude-code", "pkg"+strconv.Itoa(i)))
	}
	got, _ := r.ActivityAfter(0, 0)
	if len(got) != 2000 {
		t.Fatalf("the ring holds %d events, want 2000", len(got))
	}
	if got[0].Seq != 101 || got[len(got)-1].Seq != 2100 {
		t.Errorf("the ring holds %d..%d, want 101..2100", got[0].Seq, got[len(got)-1].Seq)
	}
	for i := 1; i < len(got); i++ {
		if got[i].Seq != got[i-1].Seq+1 {
			t.Fatalf("event %d jumps to %d: the ring must be unbroken", i, got[i].Seq)
		}
	}
	hist, more := r.ActivityAfter(2050, 500)
	if len(hist) != 50 || hist[0].Seq != 2051 {
		t.Fatalf("history after 2050 holds %d events from %d, want 50 from 2051", len(hist), hist[0].Seq)
	}
	// A second reader stands beside the first: one event must wake both,
	// or one of them sleeps on forever.
	_, more2 := r.ActivityAfter(2100, 500)
	r.activityAdd(ActivityToolFetch("", "", "claude-code", "pkg-new"))
	select {
	case <-more:
	default:
		t.Error("the first reader slept through the event")
	}
	select {
	case <-more2:
	default:
		t.Error("the second reader slept through the event")
	}
	again, _ := r.ActivityAfter(2100, 500)
	if len(again) != 1 || again[0].Seq != 2101 {
		t.Errorf("the cursor after 2100 sees %d events, want just 2101", len(again))
	}
}

// The boot id tells the Control Center that the numbers started over.
func TestActivityBootIsFreshHex(t *testing.T) {
	r := newRunner(t, &fakeProvider{}, 1)
	if !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(r.activityBoot) {
		t.Errorf("boot %q is not 16 hex characters", r.activityBoot)
	}
	r2 := newRunner(t, &fakeProvider{}, 1)
	if r2.activityBoot == r.activityBoot {
		t.Error("two processes share a boot id")
	}
}

// queued, starting, running stay three events: folding belongs to egress
// alone. And the ring's writer is called from under the runner's own lock,
// so it must take nothing else.
func TestActivityJobStatesAreSeparateEvents(t *testing.T) {
	r := newRunner(t, &fakeProvider{}, 1)
	j := &job{ID: "job-0123456789abcdef", Harness: "demo", State: StateQueued}
	r.transition(j, StateProvisioning, "")
	r.transition(j, StateRunning, "")
	r.transition(j, StateSucceeded, "")
	evs, _ := r.ActivityAfter(0, 100)
	if len(evs) != 3 {
		var kinds []string
		for _, e := range evs {
			kinds = append(kinds, e.Kind+" "+e.From+"→"+e.To)
		}
		t.Fatalf("a job through three states wrote %d events (%s), want 3", len(evs), strings.Join(kinds, ", "))
	}
	want := [][2]State{{StateQueued, StateProvisioning}, {StateProvisioning, StateRunning}, {StateRunning, StateSucceeded}}
	for i, w := range want {
		if evs[i].Kind != "job-state" || State(evs[i].From) != w[0] || State(evs[i].To) != w[1] {
			t.Errorf("event %d is %s %s→%s, want job-state %s→%s", i, evs[i].Kind, evs[i].From, evs[i].To, w[0], w[1])
		}
		if evs[i].Job != j.ID {
			t.Errorf("event %d names job %q, want %q", i, evs[i].Job, j.ID)
		}
	}
}

// A build phase is text from a build script: only the closed mapping's
// words pass, everything else is left out.
func TestActivityPhaseThroughClosedMapping(t *testing.T) {
	r := newRunner(t, &fakeProvider{}, 1)
	r.activityAdd(ActivityUpdatePhase("claude-code", "", "fetching https://example.com/x"))
	r.activityAdd(ActivityUpdatePhase("claude-code", "", "SECRETFREE_free_form_phase text"))
	evs, _ := r.ActivityAfter(0, 100)
	if len(evs) != 1 {
		t.Fatalf("two phases wrote %d events, want 1 (the unknown one left out)", len(evs))
	}
	if evs[0].Kind != "update" || evs[0].Phase != "fetching" {
		t.Errorf("event is %s phase %q, want update phase %q", evs[0].Kind, evs[0].Phase, "fetching")
	}
}

// Update states are a closed set; a version that is not a version is left
// out, and a known secret never reaches the ring.
func TestActivitySentinelNeverStored(t *testing.T) {
	const sentinel = "SECRETFREE_zz_supersecret"
	r := newRunner(t, &fakeProvider{}, 1)
	r.activityAdd(ActivityUpdateState("claude-code", sentinel, HarnessUpdateBuilding))
	r.activityAdd(ActivityUpdateState("claude-code", "1.2.3", sentinel))
	r.activityAdd(ActivityToolFetch(sentinel, "probe", "claude-code", "nodejs"))
	r.activityAdd(ActivityJobState(sentinel, "probe", StateQueued, StateProvisioning))
	r.activityAdd(ActivityUpdatePhase("claude-code", "", sentinel))
	b, err := json.Marshal(r.ActivityAll())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), sentinel) {
		t.Errorf("the ring holds the sentinel: %s", b)
	}
	// The events themselves still stand, only the bad field is gone:
	// the job-state event is there without a job, the state event without
	// a version, the fetch without a job.
	var states, fetches, jobStates int
	for _, e := range r.ActivityAll() {
		switch e.Kind {
		case "update":
			states++
			if e.Version != "" {
				t.Errorf("a non-version version was kept: %q", e.Version)
			}
		case "tool":
			fetches++
			if e.Job != "" {
				t.Errorf("a bad job id was kept: %q", e.Job)
			}
		case "job-state":
			jobStates++
			if e.Job != "" {
				t.Errorf("a bad job id was kept: %q", e.Job)
			}
		}
	}
	if states != 1 || fetches != 1 || jobStates != 1 {
		t.Errorf("kept update=%d tool=%d job-state=%d, want 1 1 1", states, fetches, jobStates)
	}
}

// Three times around the ring: the bound holds and the order stays.
func TestActivityRingBoundAndOrder(t *testing.T) {
	r := newRunner(t, &fakeProvider{}, 1)
	for i := 1; i <= 3*activityRingCap; i++ {
		r.activityAdd(ActivityToolFetch("", "", "claude-code", "pkg"+strconv.Itoa(i)))
	}
	got, _ := r.ActivityAfter(0, 0)
	if len(got) != activityRingCap {
		t.Fatalf("the ring holds %d events, want %d", len(got), activityRingCap)
	}
	if got[0].Seq != 3*activityRingCap-activityRingCap+1 || got[len(got)-1].Seq != 3*activityRingCap {
		t.Errorf("the ring holds %d..%d, want %d..%d", got[0].Seq, got[len(got)-1].Seq,
			3*activityRingCap-activityRingCap+1, 3*activityRingCap)
	}
	for i := 1; i < len(got); i++ {
		if got[i].Seq != got[i-1].Seq+1 {
			t.Fatalf("event %d jumps to %d: the ring must be unbroken", i, got[i].Seq)
		}
	}
}

// An update that waits stands in a poll loop of 100 ms: the ring must see
// the waiting once, not ten times a second.
func TestActivityWaitingRecordedOnce(t *testing.T) {
	r := newRunner(t, &fakeProvider{}, 1)
	r.activityUpdateState("claude-code", "1.0.0", HarnessUpdateBuilding)
	for i := 0; i < 30; i++ {
		r.activityUpdateState("claude-code", "1.0.0", HarnessUpdateWaiting)
	}
	r.activityUpdateState("claude-code", "1.0.1", HarnessUpdateReady)
	var states []string
	for _, e := range r.ActivityAll() {
		if e.Kind == "update" && e.State != "" {
			states = append(states, e.State)
		}
	}
	if len(states) != 3 || states[0] != HarnessUpdateBuilding || states[1] != HarnessUpdateWaiting || states[2] != HarnessUpdateReady {
		t.Errorf("states recorded %v, want building waiting ready", states)
	}
}

// The build prints one "fetching" line per package: a phase is recorded
// only when its word differs from the last one of this build.
func TestActivityPhaseRecordsChanges(t *testing.T) {
	r := newRunner(t, &fakeProvider{}, 1)
	r.activityUpdateState("claude-code", "1.0.0", HarnessUpdateBuilding)
	for i := 0; i < 50; i++ {
		r.activityUpdatePhase("claude-code", "1.0.0", "fetching pkg"+strconv.Itoa(i))
	}
	r.activityUpdatePhase("claude-code", "1.0.0", "image claude-code")
	r.activityUpdatePhase("claude-code", "1.0.0", "fetching pkg-100")
	var phases []string
	for _, e := range r.ActivityAll() {
		if e.Kind == "update" && e.Phase != "" {
			phases = append(phases, e.Phase)
		}
	}
	if len(phases) != 3 || phases[0] != "fetching" || phases[1] != "image" || phases[2] != "fetching" {
		t.Errorf("phases recorded %v, want fetching image fetching", phases)
	}
}

// ActivityAll is test-only: everything the ring holds, oldest first.
func (r *Runner) ActivityAll() []ActivityEvent {
	got, _ := r.ActivityAfter(0, 0)
	return got
}
