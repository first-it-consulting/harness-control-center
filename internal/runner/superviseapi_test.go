package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// The supervise API is a supervisor's only way to its agents: the same per-job
// proxy the guest already talks to, and no wider than the catalog a person
// approved at submit time. A job that is not in that catalog does not exist for
// the supervisor, and an ordinary job has no such API at all.

func superviseGet(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func supervisePost(t *testing.T, h http.Handler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
	return rec
}

// runningSupervisor submits a supervisor with its two agents and returns the
// runner, the local API its guest sees, and the supervisor's job id.
func runningSupervisor(t *testing.T) (*Runner, http.Handler) {
	t.Helper()
	r, eg, _ := sessionRunner(t, 0)
	sup, agents := supBundle(t, "")
	id, err := r.SubmitBundle(sup, agents)
	if err != nil {
		t.Fatalf("SubmitBundle: %v", err)
	}
	waitState(t, r, id, StateRunning)
	return r, eg.handler(t)
}

// TestSuperviseAPIListsItsAgents: a supervisor starts by asking who it is in
// charge of, and gets the names it was submitted with and what they are doing.
func TestSuperviseAPIListsItsAgents(t *testing.T) {
	_, h := runningSupervisor(t)
	rec := superviseGet(t, h, "/hcc/v1/supervise/agents")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET agents = %d: %s", rec.Code, rec.Body)
	}
	var out struct {
		Agents []struct {
			Harness     string `json:"harness"`
			Description string `json:"description"`
			Jobs        []struct {
				ID    string `json:"id"`
				State string `json:"state"`
			} `json:"jobs"`
		} `json:"agents"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("decoding %s: %v", rec.Body, err)
	}
	if len(out.Agents) != 2 || out.Agents[0].Harness != "other" || out.Agents[1].Harness != "worker" {
		t.Errorf("agents = %+v, want other and worker", out.Agents)
	}
}

// TestSuperviseAPIRefusesWhatIsNotInItsCatalog: the catalog is the boundary. A
// job id a person never mentioned, and a harness name that was not submitted,
// are answered the same way as anything else that is not there.
func TestSuperviseAPIRefusesWhatIsNotInItsCatalog(t *testing.T) {
	_, h := runningSupervisor(t)
	cases := []struct{ method, path, body string }{
		{http.MethodGet, "/hcc/v1/supervise/jobs/job-999/session", ""},
		{http.MethodPost, "/hcc/v1/supervise/jobs/job-999/messages", `{"text":"hello"}`},
		{http.MethodPost, "/hcc/v1/supervise/jobs/job-999/stop", `{}`},
		{http.MethodPost, "/hcc/v1/supervise/agents/stranger/start", `{}`},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			var rec *httptest.ResponseRecorder
			if tc.method == http.MethodGet {
				rec = superviseGet(t, h, tc.path)
			} else {
				rec = supervisePost(t, h, tc.path, tc.body)
			}
			if rec.Code != http.StatusNotFound {
				t.Errorf("%s %s = %d, want 404: %s", tc.method, tc.path, rec.Code, rec.Body)
			}
		})
	}
}

// TestSuperviseAPIAbsentForAnOrdinaryJob: a harness that supervises nothing is
// given no way to supervise. The routes are not there to be refused politely.
func TestSuperviseAPIAbsentForAnOrdinaryJob(t *testing.T) {
	r, eg, _ := sessionRunner(t, 0)
	startSession(t, r)
	rec := superviseGet(t, eg.handler(t), "/hcc/v1/supervise/agents")
	if rec.Code != http.StatusNotFound {
		t.Errorf("an ordinary job's API answered %d for a supervise route: %s", rec.Code, rec.Body)
	}
}

// TestSuperviseAPIStartsNothingWhileNobodyWatches: a lapse of contact pauses
// the schedules because runs that nobody can stop are runs that nobody is
// responsible for. A supervisor starting VMs on its own is exactly that kind
// of run, so the same lapse refuses it - and refuses without spending one of
// the supervisor's starts.
func TestSuperviseAPIStartsNothingWhileNobodyWatches(t *testing.T) {
	eg := &perJobEgress{}
	p := newFakeProvider()
	p.block = true
	r, err := New(Config{
		Provider: p, Images: []string{"base", "claude-code"}, MaxConcurrent: 8, Egress: eg.factory,
		ContactTimeout: time.Hour, LastContact: time.Now().Add(-2 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		close(p.release)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	sup, agents := supBundle(t, "")
	id, err := r.SubmitBundle(sup, agents)
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, id, StateRunning)

	rec := supervisePost(t, eg.handler(t, id), "/hcc/v1/supervise/agents/worker/start", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("start while the runner is unwatched = %d, want 503: %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "contacted") {
		t.Errorf("the refusal does not say why: %s", rec.Body)
	}
	// Contact again, and the very same request goes through: the refusal
	// spent nothing.
	r.Contact()
	if rec := supervisePost(t, eg.handler(t, id), "/hcc/v1/supervise/agents/worker/start", ""); rec.Code != http.StatusOK {
		t.Errorf("start after contact = %d, want 200: %s", rec.Code, rec.Body)
	}
}

// TestSuperviseAPIDecidesNothingWhileNobodyWatches: the contact lease that
// pauses the schedules guards a supervisor's deciding too. A gate answered
// while nobody can watch the runner is a decision nobody can be asked
// about - and the refusal spends nothing: after contact the same request
// goes through.
func TestSuperviseAPIDecidesNothingWhileNobodyWatches(t *testing.T) {
	eg := &perJobEgress{}
	p := newFakeProvider()
	p.block = true
	r, err := New(Config{Provider: p, Images: []string{"base", "claude-code"}, MaxConcurrent: 8, Egress: eg.factory,
		ContactTimeout: time.Hour, LastContact: time.Now().Add(-2 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, a := range r.Approvals() {
			_ = r.Decide(a.ID, true)
		}
		close(p.release)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	sup, agents, err := spec.ParseBundle([]byte(approveBundleDoc(true, 5)))
	if err != nil {
		t.Fatal(err)
	}
	supID, err := r.SubmitBundle(sup, agents)
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, supID, StateRunning)
	agentID, err := r.Submit(agents[0])
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, agentID, StateRunning)
	id, result := gate(t, r, eg, agentID)

	rec := supervisePost(t, eg.handler(t, supID), "/hcc/v1/supervise/approvals/"+id, `{"approve":true,"reason":"lease test"}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("decide while unwatched = %d, want 503: %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "contacted") {
		t.Errorf("the refusal does not say why: %s", rec.Body)
	}
	r.Contact()
	if rec := supervisePost(t, eg.handler(t, supID), "/hcc/v1/supervise/approvals/"+id, `{"approve":true,"reason":"lease test"}`); rec.Code != http.StatusOK {
		t.Fatalf("decide after contact = %d, want 200: %s", rec.Code, rec.Body)
	}
	_ = waitGate(t, result)
}

// TestSuperviseDecideReadsTheLeaseUnderTheLock: the decide guard reads the
// last-contact clock while a person's polling writes it from another
// goroutine. Run with -race, this fails if the read does not take the lock
// the writer takes - a torn read is a lease verdict from no moment.
func TestSuperviseDecideReadsTheLeaseUnderTheLock(t *testing.T) {
	eg := &perJobEgress{}
	p := newFakeProvider()
	p.block = true
	r, err := New(Config{Provider: p, Images: []string{"base", "claude-code"}, MaxConcurrent: 8, Egress: eg.factory,
		ContactTimeout: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, a := range r.Approvals() {
			_ = r.Decide(a.ID, true)
		}
		close(p.release)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	sup, agents, err := spec.ParseBundle([]byte(approveBundleDoc(true, 5)))
	if err != nil {
		t.Fatal(err)
	}
	supID, err := r.SubmitBundle(sup, agents)
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, supID, StateRunning)
	agentID, err := r.Submit(agents[0])
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, agentID, StateRunning)
	id, _ := gate(t, r, eg, agentID) // the cleanup answers it
	// An over-long reason keeps the gate pending while the lease is read
	// again and again, so the read overlaps the writer many times.
	long := `{"approve":true,"reason":"` + strings.Repeat("x", maxSuperviseReason+1) + `"}`
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				r.Contact()
			}
		}
	}()
	for i := 0; i < 2000; i++ {
		if rec := supervisePost(t, eg.handler(t, supID), "/hcc/v1/supervise/approvals/"+id, long); rec.Code != http.StatusBadRequest {
			t.Fatalf("an over-long reason = %d, want 400: %s", rec.Code, rec.Body)
		}
	}
	close(stop)
	<-done
}
