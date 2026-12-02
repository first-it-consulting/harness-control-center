package runner

import (
	"errors"
	"fmt"
	"slices"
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
