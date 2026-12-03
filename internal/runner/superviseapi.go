package runner

import (
	"encoding/json"
	"errors"
	"fmt"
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
	mux.HandleFunc("POST /hcc/v1/supervise/jobs/{id}/stop", a.stop)
	mux.HandleFunc("POST /hcc/v1/supervise/agents/{name}/start", a.start)
	if a.approveEnabled() {
		// Deciding a gate is not a route that can be refused politely: with
		// approve off it does not exist, so a supervisor that was never given
		// it cannot even ask.
		mux.HandleFunc("GET /hcc/v1/supervise/approvals", a.approvals)
		mux.HandleFunc("POST /hcc/v1/supervise/approvals/{id}", a.decide)
	}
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

// inCatalog reports whether the job behind id belongs to a harness this
// supervisor was given. A job that ended is still there until Prune, and that
// is deliberate: reading what its agent said matters most after it ended, and
// steering it is answered by the job itself - a message to a dead session is
// refused, and cancelling what already ended is the idempotent cancel a
// person has always had.
func (a *superviseAPI) inCatalog(id string) bool {
	r := a.r
	r.mu.Lock()
	defer r.mu.Unlock()
	if a.job == nil {
		return false
	}
	j := r.jobs[id]
	return j != nil && a.job.catalog[j.Harness] != nil
}

// session hands the supervisor what its agent has said and been told, from a
// cursor so a supervisor that checks often is not shown the whole conversation
// every time.
func (a *superviseAPI) session(w http.ResponseWriter, req *http.Request) {
	id := req.PathValue("id")
	if !a.inCatalog(id) {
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
	if !a.inCatalog(id) {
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

// start runs one of the agents this supervisor was given. Two things hold it
// back that its prompt cannot talk around: the catalog, which says which
// harnesses are its business at all, and maxStarts, which is the whole reason a
// supervisor cannot turn into a fan-out. The start is reserved under the
// runner's lock, so two requests asking at once cannot both be told yes.
func (a *superviseAPI) start(w http.ResponseWriter, req *http.Request) {
	name := req.PathValue("name")
	r := a.r
	r.mu.Lock()
	// A lapse of contact pauses the schedules, because runs that nobody can
	// stop are runs nobody is responsible for - and a supervisor starting VMs
	// on its own is exactly that. Refused before anything is reserved.
	if r.leaseLapsed() {
		r.mu.Unlock()
		apiError(w, http.StatusServiceUnavailable, fmt.Errorf("supervise: nobody has contacted this runner for %s, so it starts nothing new", r.cfg.ContactTimeout))
		return
	}
	j := a.job
	var (
		h     *spec.Harness
		limit int
		used  = -1
	)
	if j != nil {
		h, used = j.catalog[name], j.starts
		if su := j.harness.Spec.Supervise; su != nil {
			limit = su.MaxStarts
		}
	}
	allowed := h != nil && used < limit
	if allowed {
		j.starts++
	}
	r.mu.Unlock()

	if h == nil {
		apiError(w, http.StatusNotFound, errors.New("supervise: that agent is not one of yours"))
		return
	}
	if !allowed {
		apiError(w, http.StatusTooManyRequests, fmt.Errorf("supervise: it may start up to %d runs of its agents, and it has used them", limit))
		return
	}
	id, err := r.Submit(h)
	if err != nil {
		// The run did not happen, so the room is given back: a refusal from
		// the kill switch must not spend the supervisor's allowance.
		r.mu.Lock()
		j.starts--
		r.mu.Unlock()
		a.refusedStart(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "harness": name})
}

// refusedStart tells the supervisor why its run did not start, in the code it
// can act on: the kill switch and a closed runner are not its doing, so they
// are 503; a catalog harness that carries a trigger is a mistake in the
// bundle, 409; and anything else the runner refused about that harness - an
// image it does not have, tools it cannot resolve - is 400, said in the
// runner's own words.
func (a *superviseAPI) refusedStart(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrKilled), errors.Is(err, ErrClosed):
		apiError(w, http.StatusServiceUnavailable, err)
	case errors.Is(err, ErrTriggered):
		apiError(w, http.StatusConflict, err)
	default:
		apiError(w, http.StatusBadRequest, err)
	}
}

// stop ends one of its agents' runs. It is the same cancel a person gets, and
// it reaches only a job inside the catalog.
func (a *superviseAPI) stop(w http.ResponseWriter, req *http.Request) {
	id := req.PathValue("id")
	if !a.inCatalog(id) {
		apiError(w, http.StatusNotFound, errors.New("supervise: that job is not one of yours"))
		return
	}
	if err := a.r.Cancel(id); err != nil {
		a.refused(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// maxSuperviseReason bounds the one line a supervisor gives for a decision. It
// is a reason, not an essay: a person reading the Approvals page has to be able
// to read it.
const maxSuperviseReason = 500

// approveEnabled reports whether this job's harness lets it decide gates.
func (a *superviseAPI) approveEnabled() bool {
	r := a.r
	r.mu.Lock()
	defer r.mu.Unlock()
	if a.job == nil || a.job.harness == nil {
		return false
	}
	su := a.job.harness.Spec.Supervise
	return su != nil && su.Approve.Enabled
}

// ownID is this supervisor's own job id, or "" if it has none yet.
func (a *superviseAPI) ownID() string {
	r := a.r
	r.mu.Lock()
	defer r.mu.Unlock()
	if a.job == nil {
		return ""
	}
	return a.job.ID
}

// approvals lists the gates its agents are waiting at - and only theirs.
func (a *superviseAPI) approvals(w http.ResponseWriter, _ *http.Request) {
	r := a.r
	r.mu.Lock()
	var cat map[string]*spec.Harness
	if a.job != nil {
		cat = a.job.catalog
	}
	out := make([]Approval, 0, 4)
	for _, ap := range r.pendingLocked() {
		if _, ok := cat[ap.Harness]; ok {
			out = append(out, ap)
		}
	}
	r.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"approvals": out})
}

// decide answers one of its agents' gates, under its daily budget, with a
// reason it has to give and that is kept. The budget and the decision are spent
// in one locked step, so two decisions at once cannot each spend what only one
// could afford.
func (a *superviseAPI) decide(w http.ResponseWriter, req *http.Request) {
	id := req.PathValue("id")
	owner, pending := a.r.approvalOwner(id)
	if owner == "" {
		// No trace of the gate anywhere: its run ended with it unanswered
		// (or it never was). That is not a doubt about whose it was.
		apiError(w, http.StatusNotFound, errors.New("supervise: that gate is gone: the run it waited at has ended, or nothing ever waited there"))
		return
	}
	if !a.inCatalog(owner) {
		apiError(w, http.StatusNotFound, errors.New("supervise: that gate is not one of yours"))
		return
	}
	if !pending {
		apiError(w, http.StatusConflict, ErrAlreadyDecided)
		return
	}
	// The same lease that pauses the schedules and the supervisor's starts:
	// a gate answered while nobody can watch the runner is a decision
	// nobody can be asked about. Refused before the budget is spent, so a
	// supervisor tries again the moment a person is back.
	r := a.r
	r.mu.Lock()
	lapsed := r.leaseLapsed()
	r.mu.Unlock()
	if lapsed {
		apiError(w, http.StatusServiceUnavailable, fmt.Errorf("supervise: nobody has contacted this runner for %s, so it decides nothing new", r.cfg.ContactTimeout))
		return
	}
	var body struct {
		Approve bool   `json:"approve"`
		Reason  string `json:"reason"`
	}
	if err := json.NewDecoder(io.LimitReader(req.Body, 2*maxSuperviseReason+256)).Decode(&body); err != nil {
		apiError(w, http.StatusBadRequest, errors.New(`supervise: send {"approve": true, "reason": "..."}`))
		return
	}
	reason := strings.TrimSpace(body.Reason)
	if reason == "" || len(reason) > maxSuperviseReason || strings.ContainsAny(reason, "\n\r") {
		apiError(w, http.StatusBadRequest, fmt.Errorf("supervise: a decision needs a reason of one line, up to %d characters", maxSuperviseReason))
		return
	}
	err := a.r.DecideAsSupervisor(a.ownID(), id, body.Approve, reason, a.r.cfg.Now())
	if err != nil {
		a.refusedDecision(w, err)
		return
	}
	// The agent's conversation gets the decision and the reason: what happened
	// to it, and who said so. Where there is no conversation to write to - an
	// agent run without a session, or one already pruned - the decision still
	// stands: the gate is open, and refusing the request now would tell the
	// supervisor its decision had failed when it had long taken effect.
	what := "denied"
	if body.Approve {
		what = "approved"
	}
	_ = a.r.AppendNotice(owner, AuthorSupervisor, fmt.Sprintf("supervisor %s this: %s", what, reason))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "decidedBy": AuthorSupervisor})
}

// refusedDecision says why a supervisor could not decide, in a code the guest
// can act on. A spent budget and a taken-away permission both say "ask a
// person", and neither says "try again", because trying again changes nothing.
func (a *superviseAPI) refusedDecision(w http.ResponseWriter, err error) {
	var spent *budgetSpentError
	switch {
	case errors.Is(err, errApproveTakenAway):
		apiError(w, http.StatusForbidden, err)
	case errors.As(err, &spent):
		apiError(w, http.StatusForbidden, err)
	case errors.Is(err, ErrAlreadyDecided):
		apiError(w, http.StatusConflict, err)
	case errors.Is(err, ErrNoApproval):
		apiError(w, http.StatusNotFound, err)
	case errors.Is(err, errNotSupervisor):
		apiError(w, http.StatusForbidden, err)
	default:
		apiError(w, http.StatusBadRequest, err)
	}
}
