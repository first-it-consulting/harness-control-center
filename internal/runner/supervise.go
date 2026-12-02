package runner

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// approvalWindowSpan is the rolling window a supervisor's approval decisions
// are counted in.
const approvalWindowSpan = 24 * time.Hour

// approvalWindow is one supervisor job's approval budget: the decisions that
// counted against its daily limit, and whether a person has taken approving
// away from it. It travels in the job's stored state, so a runner restart
// cannot hand a supervisor back a budget it had already spent, and a refusal
// a person asked for cannot be forgotten by a crash.
type approvalWindow struct {
	// At holds the times of the decisions that counted, oldest first. Only
	// approvals count: a supervisor that denies an action costs the budget
	// nothing, so refusing stays cheap and a supervisor is never pushed to
	// approve to save its allowance.
	At []time.Time
	// Revoked: a person took approving away from this job, until it ends.
	Revoked bool
}

// allow reports whether this supervisor may decide another approval now: not
// taken away, and under its daily limit.
func (w *approvalWindow) allow(now time.Time, maxPerDay int) bool {
	if w.Revoked || maxPerDay <= 0 {
		return false
	}
	return w.count(now) < maxPerDay
}

// count is how many of the recorded decisions fall inside the window ending
// at now.
func (w *approvalWindow) count(now time.Time) int {
	n := 0
	for _, at := range w.At {
		if now.Sub(at) < approvalWindowSpan {
			n++
		}
	}
	return n
}

// record notes one decision that counts and drops what has left the window,
// so a long-lived session does not carry an ever-growing record.
func (w *approvalWindow) record(now time.Time) {
	w.At = append(w.At, now)
	keep := w.At[:0]
	for _, at := range w.At {
		if now.Sub(at) < approvalWindowSpan {
			keep = append(keep, at)
		}
	}
	w.At = keep
}

// takenAway says a refusal came from a person taking approving away, rather
// than from a spent budget. The two are different sentences to whoever asks.
func (w *approvalWindow) takenAway() bool { return w.Revoked }

// SubmitBundle starts a supervisor job together with the agents it is in
// charge of (ADR-0023). Every document is checked against this runner before
// anything is started: an agent meant for another runner is refused, and so is
// the supervisor with it, because a supervisor running with half the catalog a
// person read would watch something else than what was approved.
//
// The agents are not started here. The supervisor starts them, and every start
// counts against its own limit.
func (r *Runner) SubmitBundle(sup *spec.Harness, agents []*spec.Harness) (string, error) {
	if sup == nil || sup.Spec.Supervise == nil {
		return "", errors.New("runner: the first document of a bundle is not a supervisor")
	}
	if err := r.check(sup); err != nil {
		return "", err
	}
	for _, a := range agents {
		if err := r.check(a); err != nil {
			return "", fmt.Errorf("runner: the agent %s: %w", a.Metadata.Name, err)
		}
	}
	if triggered(sup) {
		return "", ErrTriggered
	}
	catalog := make(map[string]*spec.Harness, len(agents))
	for _, a := range agents {
		catalog[a.Metadata.Name] = a
	}
	return r.enqueue(sup, enqueueOpts{catalog: catalog})
}

// Supervised lists the harness names a supervisor job may watch, so a person
// can see what a running supervisor is in charge of.
func (r *Runner) Supervised(id string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	j := r.jobs[id]
	if j == nil || j.catalog == nil {
		return nil
	}
	names := make([]string, 0, len(j.catalog))
	for name := range j.catalog {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Why a supervisor was refused a decision. They are different sentences on
// purpose: "you have used up your approvals" and "a person took this from you"
// lead a supervisor to different behaviour, and the second must not invite it to
// try again later.
var (
	errApproveTakenAway = errors.New("supervise: a person took approving away from this job; only a person can decide this now")
	errNotSupervisor    = errors.New("runner: that job does not supervise anything")
)

// budgetSpentError says the daily limit is reached, and names it: the guest has
// to be able to tell "ask a person" from "you did something wrong".
type budgetSpentError struct{ max int }

func (e *budgetSpentError) Error() string {
	return fmt.Sprintf("supervise: it may approve at most %d of its agents' requests in a day, and it has used them", e.max)
}

// DecideAsSupervisor answers one of its agents' gates in the supervisor's name.
// The budget is checked and spent in the same locked step as the decision, so
// two decisions at once cannot each spend what only one could afford, and a
// supervisor cannot answer a gate twice by racing itself.
//
// Denials are always allowed and cost nothing: a supervisor that refuses an
// action must never be pushed to approve in order to save its allowance.
func (r *Runner) DecideAsSupervisor(supID, approvalID string, approve bool, reason string, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	sup := r.jobs[supID]
	if sup == nil || sup.harness == nil || sup.harness.Spec.Supervise == nil {
		return errNotSupervisor
	}
	maxPerDay := sup.harness.Spec.Supervise.Approve.MaxPerDay
	if approve {
		w := sup.Supervise.window()
		if w.takenAway() {
			return errApproveTakenAway
		}
		if !w.allow(at, maxPerDay) {
			return &budgetSpentError{max: maxPerDay}
		}
	}
	// The decision itself, first answer wins.
	err := r.decideLocked(approvalID, approve, AuthorSupervisor, reason, at)
	if err != nil {
		return err
	}
	if approve {
		w := sup.Supervise.window()
		w.record(at)
		var agents []string
		if sup.Supervise != nil {
			agents = sup.Supervise.Agents
		}
		sup.Supervise = &SuperviseState{ApprovalsAt: w.At, ApproveRevoked: w.Revoked, MaxPerDay: maxPerDay, Agents: agents}
		r.save(sup.Job)
	}
	return nil
}

// window returns the stored approval budget. A supervisor that has decided
// nothing has no state yet, and that is an empty budget, not an unlimited one.
func (s *SuperviseState) window() approvalWindow {
	if s == nil {
		return approvalWindow{}
	}
	return approvalWindow{At: slices.Clone(s.ApprovalsAt), Revoked: s.ApproveRevoked}
}

// AppendNotice records a line in a live session's conversation without handing
// it to the agent as an instruction. A decision made about the agent is
// something the agent reads, and something a person must be able to read
// afterwards; it is not a message the agent is asked to act on.
func (r *Runner) AppendNotice(id, author, text string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	j := r.jobs[id]
	if j == nil {
		return ErrNotFound
	}
	if j.session == nil {
		return ErrNotSession
	}
	j.LastEvent = j.session.append(SessionEvent{Kind: EventNotice, Author: author, Text: text})
	return nil
}

// noticeSupervisorLocked tells every running supervisor that one of its agents
// changed in a way it asked to hear about: its turn ended, it waits at a gate,
// or it ended. Called with r.mu held, from the one place a state changes.
//
// The line goes into the supervisor's conversation and its inbox, the way a
// person's message does: the notice has to reach the agent that is doing the
// watching, not only the log a person can read. A supervisor is never told about
// its own state - it knows, and a notice about itself is how two of them start
// answering each other forever.
func (r *Runner) noticeSupervisorLocked(j *job, to State, why string) {
	var what string
	switch {
	case to == StateAwaitingApproval:
		what = "is waiting for an approval: " + strings.TrimPrefix(why, "waiting for approval: ")
	case to == StateWaiting:
		what = "is waiting for a message"
	case to.Terminal():
		what = "finished: " + string(to)
	default:
		return
	}
	for _, sup := range r.jobs {
		// A supervisor that ended waits in the map only until Prune; its
		// guest is gone and nobody drains its inbox again, so every notice
		// it still took was a leak and a lie about a live job.
		if sup.ID == j.ID || sup.session == nil || sup.State.Terminal() || sup.catalog[j.Harness] == nil {
			continue
		}
		text := "notice: " + j.Harness + " (" + j.ID + ") " + what
		sup.LastEvent = sup.session.append(SessionEvent{Kind: EventNotice, Author: AuthorSystem, Text: text})
		sup.inbox = append(sup.inbox, text)
		notifySession(sup)
	}
}
