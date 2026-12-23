package runner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Approvals: a harness's approval gates hold matching requests at its
// egress proxy until a human decides (ADR-0009). While any is pending
// the job is awaiting_approval; its time limit keeps running. A request
// nobody decides on within ApprovalTimeout is refused, as is one whose
// job ends.

// Defaults and bounds for approvals.
const (
	DefaultApprovalTimeout = 30 * time.Minute
	maxPendingPerJob       = 8
)

// ErrNoApproval is returned for an approval that is not pending.
var ErrNoApproval = errors.New("runner: no such pending approval")

// ErrAlreadyDecided is returned when a gate was answered once already. Two
// deciders can reach the same gate - a person and a supervisor, or two live
// jobs of the same supervisor harness - and the first answer is the one that
// held the agent, so it stands and the second is told so.
var ErrAlreadyDecided = errors.New("runner: that request was already decided")

// maxDecidedApprovals is how many answered gates a runner keeps in memory for
// whoever is watching, oldest dropped first.
const maxDecidedApprovals = 200

// ApprovalRequest is what a gate asks about. Path and Details come from
// the agent.
type ApprovalRequest struct {
	Actions []string `json:"actions"`
	Method  string   `json:"method"`
	Host    string   `json:"host"`
	Path    string   `json:"path"`
	Details []string `json:"details,omitempty"`
}

// Approver asks for a decision; nil means approved. It blocks.
type Approver func(ctx context.Context, req ApprovalRequest) error

// ApprovalDecision is an answered gate. It is kept apart from the pending list
// because the question a person asks afterwards is not "what is waiting" but
// "who answered this, and what did they say for it" - which is the whole audit
// trail of letting one agent decide for another.
type ApprovalDecision struct {
	Approval
	Approved  bool      `json:"approved"`
	DecidedBy string    `json:"decidedBy"`
	Reason    string    `json:"reason,omitempty"`
	Decided   time.Time `json:"decided"`
}

// Approval is a pending decision.
type Approval struct {
	ID      string `json:"id"`
	JobID   string `json:"jobId"`
	Harness string `json:"harness"`
	ApprovalRequest
	Created time.Time `json:"created"`
	Expires time.Time `json:"expires"`
}

type pendingApproval struct {
	Approval
	decided chan error
	done    bool
}

func (a ApprovalRequest) describe() string {
	return fmt.Sprintf("%s %s%s (%s)", a.Method, a.Host, a.Path, strings.Join(a.Actions, ", "))
}

// awaitApproval holds one gated request of j until it is decided.
func (r *Runner) awaitApproval(ctx context.Context, j *job, req ApprovalRequest) error {
	r.mu.Lock()
	n := 0
	for _, a := range r.approvals {
		if a.JobID == j.ID {
			n++
		}
	}
	if n >= maxPendingPerJob {
		r.mu.Unlock()
		return fmt.Errorf("%d requests of this job are already waiting for approval", n)
	}
	now := r.cfg.Now()
	a := &pendingApproval{decided: make(chan error, 1), Approval: Approval{
		ID: "apr-" + strings.TrimPrefix(r.cfg.NewID(), "job-"), JobID: j.ID, Harness: j.Harness,
		ApprovalRequest: req, Created: now, Expires: now.Add(r.cfg.ApprovalTimeout),
	}}
	r.approvals[a.ID] = a
	if j.State == StateRunning {
		r.transitionLocked(j, StateAwaitingApproval, "waiting for approval: "+req.describe())
	}
	r.mu.Unlock()

	timer := time.NewTimer(r.cfg.ApprovalTimeout)
	defer timer.Stop()
	var result error
	timedOut := false
	select {
	case result = <-a.decided:
	case <-ctx.Done():
		result = errors.New("the request was abandoned")
	case <-j.ctx.Done():
		result = errors.New("the job ended")
	case <-timer.C:
		result = fmt.Errorf("nobody decided within %s", r.cfg.ApprovalTimeout)
		timedOut = true
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	// Under r.mu and only while the request is still undecided: a
	// decision that landed in the same moment wins, and the gate never
	// reads as allowed and timed-out at once.
	if timedOut && !a.done {
		r.activityAdd(ActivityGate(activityJobID(j.ID), j.Harness, "denied", "timed-out"))
	}
	a.done = true
	delete(r.approvals, a.ID)
	still := slices.ContainsFunc(r.pendingLocked(), func(p Approval) bool { return p.JobID == j.ID })
	if !still && j.State == StateAwaitingApproval {
		msg := "approved: " + req.describe()
		if result != nil {
			msg = "not approved (" + result.Error() + "): " + req.describe()
		}
		r.transitionLocked(j, StateRunning, msg)
	}
	return result
}

// Decide approves or denies a pending request, as the person who started it.
func (r *Runner) Decide(id string, approve bool) error {
	return r.DecideAs(id, approve, AuthorUser, "")
}

// DecideAs answers a gate in someone's name: "user" for a person, "supervisor"
// for an agent that was allowed to decide. The name and the reason are kept, so
// a decision an agent made is never mistaken for one a person made.
//
// The first answer wins. A second decider gets ErrAlreadyDecided rather than a
// silent yes, because a supervisor that believes it opened a gate it did not
// would tell its agent something untrue.
func (r *Runner) DecideAs(id string, approve bool, by, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.decideLocked(id, approve, by, reason, r.cfg.Now())
}

// decideLocked answers a gate. r.mu is held.
func (r *Runner) decideLocked(id string, approve bool, by, reason string, at time.Time) error {
	a, ok := r.approvals[id]
	if !ok {
		// A decided gate is dropped from the pending map the moment it is
		// answered, so the owning job's record is what says "someone got
		// here first"; the answered ring still answers for jobs the store
		// has already let go.
		if _, decided := r.decidedGateLocked(id); decided {
			return ErrAlreadyDecided
		}
		return ErrNoApproval
	}
	if a.done {
		return ErrAlreadyDecided
	}
	a.done = true
	verdict := "denied"
	if approve {
		verdict = "allowed"
	}
	r.activityAdd(ActivityGate(activityJobID(a.JobID), a.Harness, verdict, ""))
	if j := r.jobs[a.JobID]; j != nil {
		if j.decidedGates == nil {
			j.decidedGates = map[string]bool{}
		}
		j.decidedGates[id] = true
	}
	r.decided = append(r.decided, ApprovalDecision{
		Approval:  a.Approval,
		Approved:  approve,
		DecidedBy: by,
		Reason:    reason,
		Decided:   at,
	})
	if len(r.decided) > maxDecidedApprovals {
		r.decided = r.decided[len(r.decided)-maxDecidedApprovals:]
	}
	if approve {
		a.decided <- nil
	} else {
		a.decided <- errors.New("denied")
	}
	return nil
}

// approvalOwner says which job a gate belongs to and whether it is still
// waiting. A supervisor is allowed to act only on its own agents' gates, and
// only while one is open, so it has to be able to tell those apart.
func (r *Runner) approvalOwner(id string) (jobID string, pending bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.approvals[id]; ok && !a.done {
		return a.JobID, true
	}
	if jobID, decided := r.decidedGateLocked(id); decided {
		return jobID, false
	}
	return "", false
}

// decidedGateLocked finds the job a gate was answered for, preferring the
// job's own record (never evicted) over the shared answered ring (which
// also covers jobs the store has let go). r.mu is held.
func (r *Runner) decidedGateLocked(id string) (jobID string, decided bool) {
	for jid, j := range r.jobs {
		if j.decidedGates[id] {
			return jid, true
		}
	}
	for _, d := range r.decided {
		if d.ID == id {
			return d.JobID, true
		}
	}
	return "", false
}

// ApprovalDecisions returns the answered gates of one job, oldest first.
func (r *Runner) ApprovalDecisions(jobID string) []ApprovalDecision {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]ApprovalDecision, 0, 4)
	for _, d := range r.decided {
		if jobID == "" || d.JobID == jobID {
			out = append(out, d)
		}
	}
	return out
}

// RevokeApprove takes approving away from a supervisor job, for as long as it
// lives. The gate itself is untouched: a person can still answer it, which is
// the point of taking it away.
func (r *Runner) RevokeApprove(jobID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	j := r.jobs[jobID]
	if j == nil {
		return ErrNotFound
	}
	if j.harness == nil || j.harness.Spec.Supervise == nil {
		return errors.New("runner: that job does not supervise anything")
	}
	// Replace the state, never write through the pointer: a snapshot handed
	// to List or Get aliases this field, and a reader marshals it after the
	// lock is gone. The spent budget carries over unchanged.
	next := SuperviseState{ApproveRevoked: true}
	if j.Supervise != nil {
		next.ApprovalsAt = j.Supervise.ApprovalsAt
		next.MaxPerDay = j.Supervise.MaxPerDay
		next.Agents = j.Supervise.Agents
	}
	j.Supervise = &next
	r.save(j.Job)
	return nil
}

// Approvals returns the pending approvals, oldest first.
func (r *Runner) Approvals() []Approval {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pendingLocked()
}

func (r *Runner) pendingLocked() []Approval {
	out := make([]Approval, 0, len(r.approvals))
	for _, a := range r.approvals {
		if !a.done {
			out = append(out, a.Approval)
		}
	}
	slices.SortFunc(out, func(a, b Approval) int { return a.Created.Compare(b.Created) })
	return out
}
