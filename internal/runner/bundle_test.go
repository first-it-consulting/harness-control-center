package runner

import (
	"strings"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// A supervisor is submitted with the agents it is in charge of, in one file,
// and the runner keeps those documents as that job's catalog: what a person
// approved at submit time is what may be started later, not whatever the
// library holds under those names by then.

// supBundle is a supervisor and the two agents that name it. The extra target
// goes on the second agent, because a bundle that carries an agent for another
// runner must be refused whole.
func supBundle(t *testing.T, secondTarget string) (*spec.Harness, []*spec.Harness) {
	t.Helper()
	target := ""
	if secondTarget != "" {
		target = "  target: server:" + secondTarget + "\n"
	}
	docs := "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: boss}\nspec:\n" +
		"  runtime: claude-code\n  prompt: watch over them\n" +
		"  model: {name: m, endpoint: 'https://api.example', credential: modelkey}\n" +
		"  permissions:\n    credentials: [modelkey]\n    network:\n      egress:\n        - {host: api.example, ports: [443]}\n" +
		"  session: {}\n  supervise: {maxStarts: 4}\n" +
		"---\napiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: worker}\nspec:\n" +
		"  runtime: claude-code\n  prompt: work\n  model: {name: m, endpoint: 'https://api.example'}\n" +
		"  permissions: {network: {egress: [{host: api.example, ports: [443]}]}}\n  supervisor: boss\n" +
		"---\napiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: other}\nspec:\n" +
		"  runtime: claude-code\n  prompt: work too\n  model: {name: m, endpoint: 'https://api.example'}\n" +
		"  permissions: {network: {egress: [{host: api.example, ports: [443]}]}}\n  supervisor: boss\n" + target
	sup, agents, err := spec.ParseBundle([]byte(docs))
	if err != nil {
		t.Fatalf("the bundle was refused: %v", err)
	}
	return sup, agents
}

func TestSubmitBundleKeepsTheCatalog(t *testing.T) {
	r, _, _ := sessionRunner(t, 0)
	sup, agents := supBundle(t, "")
	id, err := r.SubmitBundle(sup, agents)
	if err != nil {
		t.Fatalf("SubmitBundle: %v", err)
	}
	waitState(t, r, id, StateRunning)
	got := r.Supervised(id)
	if strings.Join(got, ",") != "other,worker" {
		t.Errorf("the catalog of %s is %q, want the two agent names", id, got)
	}
	// The agents themselves are not started by the submission: a supervisor
	// starts them, and each start counts against its own limit.
	for _, j := range r.List() {
		if j.Harness != "boss" {
			t.Errorf("submitting a bundle started %s (%s); only the supervisor runs", j.Harness, j.ID)
		}
	}
}

// TestSubmitBundleRefusesAnotherTarget: an agent meant for another runner
// cannot travel with this one, and half a bundle is not a bundle - the
// supervisor is not started either, because it would then watch a catalog that
// is missing the agent a person read.
func TestSubmitBundleRefusesAnotherTarget(t *testing.T) {
	r, _, _ := sessionRunner(t, 0)
	sup, agents := supBundle(t, "other-box")
	if _, err := r.SubmitBundle(sup, agents); err == nil {
		t.Fatal("a bundle with an agent for another runner was accepted")
	} else if !strings.Contains(err.Error(), "server:other-box") {
		t.Errorf("the refusal does not name the target:\n%v", err)
	}
	if jobs := r.List(); len(jobs) != 0 {
		t.Errorf("the supervisor was started anyway: %d jobs", len(jobs))
	}
}

// TestSubmitBundleWithNoAgents: a supervisor with nothing to watch runs and
// says so; an empty catalog is a state, not an error.
func TestSubmitBundleWithNoAgents(t *testing.T) {
	r, _, _ := sessionRunner(t, 0)
	sup, agents := supBundle(t, "")
	id, err := r.SubmitBundle(sup, agents[:0])
	if err != nil {
		t.Fatalf("a supervisor with no agents was refused: %v", err)
	}
	waitState(t, r, id, StateRunning)
	if got := r.Supervised(id); len(got) != 0 {
		t.Errorf("the catalog is %q, want empty", got)
	}
}

// TestSubmitRefusesASupervisorAlone: a harness that supervises has to come with
// its bundle, because Submit cannot record a catalog it was never given.
func TestSubmitRefusesASupervisorAlone(t *testing.T) {
	r, _, _ := sessionRunner(t, 0)
	sup, _ := supBundle(t, "")
	_, err := r.Submit(sup)
	if err == nil {
		t.Fatal("a supervisor was submitted without its bundle")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "bundle") {
		t.Errorf("the refusal does not say what to do instead:\n%v", err)
	}
}
