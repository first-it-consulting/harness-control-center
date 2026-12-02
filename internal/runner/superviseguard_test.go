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
	r, h, _ := runningSupervisor(t)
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
