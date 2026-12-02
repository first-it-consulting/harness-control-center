package runner

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// superviseAPI is a supervisor job's way to the agents it was submitted with
// (ADR-0023). It is mounted on that job's own proxy, the way the subagent and
// session APIs are, so the guest reaches it exactly as it reaches its model:
// there is no token, because the listener only accepts this job's sandbox.
//
// What it can see is the catalog a person approved at submit time, and nothing
// else. A job whose harness is not in that catalog does not exist here,
// whatever its id: a supervisor that could name a job would otherwise be able
// to read a conversation nobody offered it.
type superviseAPI struct {
	r *Runner
	// job is this supervisor's own job, set before the guest exists.
	job *job
}

// superviseAgent is one line of the catalog as the supervisor sees it: what the
// harness is called, what it is for, and the runs of it this runner has now.
type superviseAgent struct {
	Harness     string              `json:"harness"`
	Description string              `json:"description,omitempty"`
	Jobs        []superviseAgentJob `json:"jobs"`
}

// superviseAgentJob is one live run of a catalog agent.
type superviseAgentJob struct {
	ID    string `json:"id"`
	State string `json:"state"`
}

func (a *superviseAPI) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /hcc/v1/supervise/agents", a.agents)
	// Anything else under the prefix is answered here rather than by the
	// outer mux, so a supervisor that guesses a route gets the same refusal
	// as one that walks past the catalog.
	mux.HandleFunc("/hcc/v1/supervise/", func(w http.ResponseWriter, _ *http.Request) {
		apiError(w, http.StatusNotFound, errors.New("supervise: no such route"))
	})
	mux.ServeHTTP(w, req)
}

// agents lists the catalog and, for each name, the runs of it this runner has
// now. Those runs belong to the name whoever started them: a supervisor watches
// its agents, not only the runs it began.
func (a *superviseAPI) agents(w http.ResponseWriter, _ *http.Request) {
	r := a.r
	r.mu.Lock()
	var cat map[string]*spec.Harness
	if a.job != nil {
		cat = a.job.catalog
	}
	live := map[string][]superviseAgentJob{}
	for _, j := range r.jobs {
		if _, ok := cat[j.Harness]; ok {
			live[j.Harness] = append(live[j.Harness], superviseAgentJob{ID: j.ID, State: string(j.State)})
		}
	}
	r.mu.Unlock()

	out := make([]superviseAgent, 0, len(cat))
	for name, h := range cat {
		jobs := live[name]
		if jobs == nil {
			jobs = []superviseAgentJob{}
		}
		out = append(out, superviseAgent{Harness: name, Description: h.Metadata.Description, Jobs: jobs})
	}
	slices.SortFunc(out, func(x, y superviseAgent) int { return strings.Compare(x.Harness, y.Harness) })
	writeJSON(w, http.StatusOK, map[string]any{"agents": out})
}
