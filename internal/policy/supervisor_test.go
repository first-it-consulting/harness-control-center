package policy

import (
	"strings"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// A supervisor is a harness that acts on other agents, so the person starting
// it has to be told two things plainly: which agents, and whether it decides
// their approval gates. Both belong in the risk rating and in
// "hcc explain" - not only in the harness file.

func supervisorHarness(t *testing.T, approve bool) *spec.Harness {
	t.Helper()
	doc := "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: boss}\nspec:\n" +
		"  runtime: claude-code\n  prompt: watch\n" +
		"  model: {name: m, endpoint: 'https://api.example', credential: modelkey}\n" +
		"  permissions:\n    credentials: [modelkey]\n    network:\n      egress:\n        - {host: api.example, ports: [443]}\n" +
		"  session: {}\n"
	if approve {
		doc += "  supervise: {maxStarts: 4, approve: {enabled: true, maxPerDay: 7}}\n"
	} else {
		doc += "  supervise: {maxStarts: 4}\n"
	}
	h, err := spec.Parse([]byte(doc))
	if err != nil {
		t.Fatalf("the supervisor harness was refused: %v", err)
	}
	return h
}

func agentHarness(t *testing.T) *spec.Harness {
	t.Helper()
	h, err := spec.Parse([]byte("apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: worker}\nspec:\n" +
		"  runtime: claude-code\n  prompt: work\n  model: {name: m, endpoint: 'https://api.example'}\n" +
		"  permissions: {network: {egress: [{host: api.example, ports: [443]}]}}\n" +
		"  supervisor: boss\n"))
	if err != nil {
		t.Fatalf("the agent harness was refused: %v", err)
	}
	return h
}

func engineWith(t *testing.T, h *spec.Harness, agents []*spec.Harness) *Engine {
	t.Helper()
	e, err := New(h)
	if err != nil {
		t.Fatalf("the engine refused the harness: %v", err)
	}
	if agents != nil {
		e = e.WithSupervised(agents)
	}
	return e
}

func joined(lines []string) string { return strings.Join(lines, "\n") }

// TestRiskSupervisorControlsOthers: watching and starting agents is one more
// thing a harness can do, and the rating says which.
func TestRiskSupervisorControlsOthers(t *testing.T) {
	r, why := engineWith(t, supervisorHarness(t, false), nil).Risk()
	if r < RiskMedium {
		t.Errorf("risk = %s, want at least medium for a harness that controls other agents", r)
	}
	if !strings.Contains(joined(why), "controls other agents") {
		t.Errorf("the rating does not say why:\n%s", joined(why))
	}
}

// TestRiskSupervisorApproving: deciding another agent's approval gates by a
// prompt is high, whatever else the harness holds.
func TestRiskSupervisorApproving(t *testing.T) {
	r, why := engineWith(t, supervisorHarness(t, true), nil).Risk()
	if r != RiskHigh {
		t.Errorf("risk = %s, want high when it decides approvals", r)
	}
	if !strings.Contains(joined(why), "decides approvals for other agents by its prompt") {
		t.Errorf("the rating does not say why:\n%s", joined(why))
	}
}

// TestExplainSupervisorNamesItsAgents: "it may control other agents" is not
// enough - a person has to see which ones.
func TestExplainSupervisorNamesItsAgents(t *testing.T) {
	lines := engineWith(t, supervisorHarness(t, false), []*spec.Harness{agentHarness(t)}).Explain()
	text := joined(lines)
	if !strings.Contains(text, "worker") {
		t.Errorf("the explanation does not name the agent it watches:\n%s", text)
	}
	if !strings.Contains(text, "4") {
		t.Errorf("the explanation does not give the start limit:\n%s", text)
	}
	if !strings.Contains(text, "cannot approve anything") {
		t.Errorf("the explanation does not say it cannot approve:\n%s", text)
	}
	// The catalog is a snapshot: an edit to the agent's harness after this
	// supervisor started must not look like it was approved.
	if !strings.Contains(text, "as it was when this supervisor started") {
		t.Errorf("the explanation does not say the runs start from the snapshot:\n%s", text)
	}
}

// TestExplainSupervisorApproving: what it may decide, how often, and that the
// person can take it back.
func TestExplainSupervisorApproving(t *testing.T) {
	text := joined(engineWith(t, supervisorHarness(t, true), []*spec.Harness{agentHarness(t)}).Explain())
	for _, want := range []string{"may approve or deny its agents' approval requests by the rules in its prompt", "7", "take this away"} {
		if !strings.Contains(text, want) {
			t.Errorf("the explanation is missing %q:\n%s", want, text)
		}
	}
}

// TestExplainSupervisorWithoutACatalog: a supervisor started with nothing to
// watch says so, instead of staying quiet about the one thing a person asked.
func TestExplainSupervisorWithoutACatalog(t *testing.T) {
	for name, e := range map[string]*Engine{
		"never told":       engineWith(t, supervisorHarness(t, false), nil),
		"told it is empty": engineWith(t, supervisorHarness(t, false), []*spec.Harness{}),
	} {
		t.Run(name, func(t *testing.T) {
			text := joined(e.Explain())
			if !strings.Contains(text, "no agents") {
				t.Errorf("an empty catalog is not said:\n%s", text)
			}
		})
	}
}

// TestExplainSupervisedAgent: the agent's own page has to say someone else
// can read and steer it, and whether that someone can approve for it.
func TestExplainSupervisedAgent(t *testing.T) {
	e, err := New(agentHarness(t))
	if err != nil {
		t.Fatalf("the engine refused the agent: %v", err)
	}
	e = e.WithSupervisor(supervisorHarness(t, false))
	text := joined(e.Explain())
	if !strings.Contains(text, "Supervised by boss") {
		t.Errorf("the agent's explanation does not name its supervisor:\n%s", text)
	}
	if !strings.Contains(text, "read this agent's conversation") || !strings.Contains(text, "start and stop it") {
		t.Errorf("the agent's explanation does not say what the supervisor may do:\n%s", text)
	}
	if strings.Contains(text, "decide its approval requests") {
		t.Errorf("a supervisor that cannot approve is described as approving:\n%s", text)
	}

	e2, err := New(agentHarness(t))
	if err != nil {
		t.Fatalf("the engine refused the agent: %v", err)
	}
	e2 = e2.WithSupervisor(supervisorHarness(t, true))
	if text := joined(e2.Explain()); !strings.Contains(text, "decide its approval requests") {
		t.Errorf("an approving supervisor is not said on the agent it watches:\n%s", text)
	}
}

// TestExplainUnsupervisedSaysNothing: the lines belong to the harnesses that
// opted in, and nowhere else.
func TestExplainUnsupervisedSaysNothing(t *testing.T) {
	h, err := spec.Parse([]byte("apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: plain}\nspec:\n" +
		"  runtime: claude-code\n  prompt: work\n"))
	if err != nil {
		t.Fatalf("a plain harness was refused: %v", err)
	}
	e, err := New(h)
	if err != nil {
		t.Fatalf("the engine refused a plain harness: %v", err)
	}
	text := joined(e.Explain())
	if strings.Contains(text, "Supervis") || strings.Contains(text, "supervis") {
		t.Errorf("a harness with nothing to do with supervision talks about it:\n%s", text)
	}
}
