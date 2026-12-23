package activity

import "testing"

// The poll set must be exactly the routes the web re-fetches on a timer, and
// must NOT swallow one-shot reads (a real read should stay visible).
func TestCCPollRoutesAreTheTimers(t *testing.T) {
	poll := []string{
		"GET /api/activity",
		"GET /api/jobs",
		"GET /api/runners",
		"GET /api/runners/{runner}",
		"GET /api/runners/{runner}/settings",
		"GET /api/schedules",
		"GET /api/approvals",
		"GET /api/agents",
		"GET /api/local",
		"GET /api/runner-version",
		"GET /api/runners/{runner}/jobs/{id}",
		"GET /api/runners/{runner}/jobs/{id}/session",
		"GET /api/runners/{runner}/jobs/{id}/console",
	}
	for _, r := range poll {
		if !IsCCPoll(Route(r)) {
			t.Errorf("timer route %q is not marked poll", r)
		}
	}
	// One-shot reads must NOT be poll (so a real read is visible).
	oneShot := []string{
		"GET /api/me", "GET /api/providers", "GET /api/harnesses",
		"GET /api/approvals/decisions", "GET /api/credentials", "GET /api/version",
		"GET /api/runners/{runner}/credentials",
	}
	for _, r := range oneShot {
		if IsCCPoll(Route(r)) {
			t.Errorf("one-shot route %q must not be poll", r)
		}
	}
}
