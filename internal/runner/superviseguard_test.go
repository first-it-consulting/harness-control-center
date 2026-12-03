package runner

import (
	"net/http"
	"strings"
	"testing"
)

// TestSuperviseAPIRefusesAJobItWasNotGiven is the boundary that matters: a job
// that exists, is live, and is readable by the person - but whose harness was
// not in this supervisor's bundle. A refusal for a job id that does not exist
// at all would pass even with the catalog check deleted, because the runner
// itself would answer 404.
func TestSuperviseAPIRefusesAJobItWasNotGiven(t *testing.T) {
	r, h := runningSupervisor(t)
	doc := "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: stranger}\nspec:\n" +
		"  runtime: claude-code\n  prompt: somebody else's business\n" +
		"  model: {name: m, endpoint: 'https://api.example'}\n" +
		"  permissions: {network: {egress: [{host: api.example, ports: [443]}]}}\n" +
		"  session: {idleTimeout: 5m}\n"
	other, err := r.Submit(harnessDoc(t, doc))
	if err != nil {
		t.Fatalf("the other job was refused: %v", err)
	}
	waitState(t, r, other, StateRunning)

	rec := supervisePost(t, h, "/hcc/v1/supervise/jobs/"+other+"/messages", `{"text":"hello?"}`)
	if rec.Code != http.StatusNotFound {
		t.Errorf("a supervisor could write to a job it was not given: %d %s", rec.Code, rec.Body)
	}
	evs, err := r.SessionEvents(other, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if strings.Contains(e.Text, "hello?") {
			t.Errorf("the message reached a stranger's conversation anyway:\n%v", evs)
		}
	}
	// Reading is refused the same way.
	if rec := superviseGet(t, h, "/hcc/v1/supervise/jobs/"+other+"/session"); rec.Code != http.StatusNotFound {
		t.Errorf("a supervisor could read a job it was not given: %d %s", rec.Code, rec.Body)
	}
}

// The supervise API lives behind the egress proxy's local handler. A
// supervisor without network has no door to mount it behind; validation
// makes that unbuildable today, and this guard keeps the invariant true
// at the place that depends on it even if the validation three packages
// away ever changes.
func TestEnqueueRefusesSupervisorWithoutNetwork(t *testing.T) {
	r := newRunner(t, newFakeProvider(), 1)
	// A supervisor exactly as spec.Parse accepts it, minus the egress that
	// policy would have pinned to its model's host.
	h := harness(t, "  model: {name: m, endpoint: 'https://api.example'}\n  session: {}\n  supervise: {maxStarts: 2}\n")
	if _, err := r.enqueue(h, enqueueOpts{}); err == nil || !strings.Contains(err.Error(), "supervise API") {
		t.Errorf("enqueue of a networkless supervisor: %v", err)
	}
}
