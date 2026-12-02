package runner

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
func runningSupervisor(t *testing.T) (*Runner, http.Handler, string) {
	t.Helper()
	r, eg, _ := sessionRunner(t, 0)
	sup, agents := supBundle(t, "")
	id, err := r.SubmitBundle(sup, agents)
	if err != nil {
		t.Fatalf("SubmitBundle: %v", err)
	}
	waitState(t, r, id, StateRunning)
	return r, eg.handler(t), id
}

// TestSuperviseAPIListsItsAgents: a supervisor starts by asking who it is in
// charge of, and gets the names it was submitted with and what they are doing.
func TestSuperviseAPIListsItsAgents(t *testing.T) {
	_, h, _ := runningSupervisor(t)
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
	_, h, _ := runningSupervisor(t)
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
