package runner

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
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
	mux.HandleFunc("GET /hcc/v1/supervise/jobs/{id}/session", a.session)
	mux.HandleFunc("POST /hcc/v1/supervise/jobs/{id}/messages", a.message)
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

// inCatalog returns the live job behind id, if this supervisor was given that
// harness. A job that ended a moment ago is not there either: there is nothing
// left to read or steer.
func (a *superviseAPI) inCatalog(id string) (*job, bool) {
	r := a.r
	r.mu.Lock()
	defer r.mu.Unlock()
	if a.job == nil {
		return nil, false
	}
	j := r.jobs[id]
	if j == nil || a.job.catalog[j.Harness] == nil {
		return nil, false
	}
	return j, true
}

// session hands the supervisor what its agent has said and been told, from a
// cursor so a supervisor that checks often is not shown the whole conversation
// every time.
func (a *superviseAPI) session(w http.ResponseWriter, req *http.Request) {
	id := req.PathValue("id")
	if _, ok := a.inCatalog(id); !ok {
		apiError(w, http.StatusNotFound, errors.New("supervise: that job is not one of yours"))
		return
	}
	after := int64(0)
	if v := req.URL.Query().Get("after"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			apiError(w, http.StatusBadRequest, errors.New("supervise: after has to be a number from the last answer"))
			return
		}
		after = n
	}
	evs, err := a.r.SessionEvents(id, after)
	if err != nil {
		a.refused(w, err)
		return
	}
	next := after
	for _, e := range evs {
		if e.Seq > next {
			next = e.Seq
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": evs, "next": next})
}

// message puts a word from the supervisor into its agent's inbox, under the
// supervisor's own name: a person reading that conversation afterwards has to
// be able to tell an agent's advice from their own instruction.
func (a *superviseAPI) message(w http.ResponseWriter, req *http.Request) {
	id := req.PathValue("id")
	if _, ok := a.inCatalog(id); !ok {
		apiError(w, http.StatusNotFound, errors.New("supervise: that job is not one of yours"))
		return
	}
	var body struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(io.LimitReader(req.Body, MaxMessageBytes+1024)).Decode(&body); err != nil {
		apiError(w, http.StatusBadRequest, errors.New(`supervise: send {"text": "..."}`))
		return
	}
	if err := a.r.SendMessage(id, AuthorSupervisor, body.Text); err != nil {
		a.refused(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// refused says why an action did not happen, in the code the guest can act on:
// 409 when the agent is gone or was never a session, 400 when what it sent was
// nothing to say.
func (a *superviseAPI) refused(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		apiError(w, http.StatusNotFound, err)
	case errors.Is(err, ErrNotLive), errors.Is(err, ErrNotSession):
		apiError(w, http.StatusConflict, err)
	default:
		apiError(w, http.StatusBadRequest, err)
	}
}
