package runner

import (
	"testing"
	"time"
)

// A supervisor that decides approval gates does it under a limit: at most
// maxPerDay decisions in a rolling 24 hours, and a person can take the whole
// thing away at any time. Both have to outlive a runner restart, so they are
// part of the job's stored state, and both are decided here, in one place,
// where a test can reach the clock.

func TestApprovalWindowRolls(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	var w approvalWindow
	// Three decisions inside the window, the first of them 23 hours ago.
	w.record(now.Add(-23 * time.Hour))
	w.record(now.Add(-2 * time.Hour))
	w.record(now.Add(-time.Hour))
	if got := w.count(now); got != 3 {
		t.Errorf("count(now) = %d, want the three decisions inside the window", got)
	}
	if !w.allow(now, 4) {
		t.Errorf("a supervisor was refused with 3 of 4 used: %v", w.At)
	}
	w.record(now)
	if w.allow(now, 4) {
		t.Error("a fifth decision was allowed with maxPerDay 4")
	}
	// A day on, the ones the person already answered for are behind them.
	later := now.Add(23 * time.Hour)
	if got := w.count(later); got != 1 {
		t.Errorf("count(%s) = %d, want 1: only the last decision is inside the window", later.Format(time.RFC3339), got)
	}
	if !w.allow(later, 3) {
		t.Errorf("a supervisor was refused after its window emptied: %v", w.At)
	}
	// Recording prunes, so the record does not grow with the job.
	w.record(later)
	if len(w.At) != 2 {
		t.Errorf("the window holds %d entries after pruning, want the 2 inside it", len(w.At))
	}
}

// TestApprovalWindowRevoked: the button a person presses takes approving away
// at once, and it stays away for this job.
func TestApprovalWindowRevoked(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	w := approvalWindow{Revoked: true}
	if w.allow(now, 50) {
		t.Error("a revoked supervisor was allowed to decide an approval")
	}
	// An empty window and no budget left say the same thing to the caller, but
	// only one of them is a person's decision, and the error has to say which.
	if !w.takenAway() {
		t.Error("a revoked window is not reported as taken away")
	}
	var fresh approvalWindow
	if fresh.takenAway() {
		t.Error("an ordinary empty window is reported as taken away")
	}
}

// TestApprovalWindowZeroBudget: a supervisor that may not approve anything is
// never asked, but a zero left in its state must not read as "unlimited".
func TestApprovalWindowZeroBudget(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	var w approvalWindow
	if w.allow(now, 0) {
		t.Error("maxPerDay 0 was read as no limit")
	}
}
