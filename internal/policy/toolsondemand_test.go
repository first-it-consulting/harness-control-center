// Tools on demand (ADR-0026): a pick the image's catalog does not carry is
// fetched by the runner from its pinned mirror, so the explanation has to
// name both places a tool can come from and the rating has to say that the
// runner reaches out to do it. The policy cannot know which runner will run
// the harness, so it cannot know which of the two a pick will use.

package policy

import (
	"strings"
	"testing"
)

const toolsBase = `
apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: m}
spec:
  runtime: claude-code
  prompt: p
  permissions:
    tools:
      install: [bc, nodejs]
`

// noToolsBase is toolsBase with the grant taken away: the denied path.
const noToolsBase = `
apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: m}
spec:
  runtime: claude-code
  prompt: p
`

// TestExplainNamesBothToolSources: "the runner's own catalog" stopped being
// the whole truth when the runner learned to fetch. A person reading this is
// deciding whether to trust what gets installed, so where it came from and
// who checked it both have to be there.
func TestExplainNamesBothToolSources(t *testing.T) {
	text := joined(mustEngine(t, toolsBase).Explain())
	for _, want := range []string{
		"Gets these tools installed before it starts: bc, nodejs",
		"the runner's image catalog",
		"fetches them from its pinned Alpine mirror",
		// Which repositories, and how differently they are reviewed
		// (ADR-0027): the policy cannot know which one carries a pick, so
		// it names both.
		"from its main repository, or from community, which Alpine does not review as closely",
		"checks them against that mirror's signed index",
		"apk inside the sandbox verifies each package's own signature",
		// The grant does not hand the agent an installer.
		"The agent cannot install system packages itself",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the explanation does not say %q:\n%s", want, text)
		}
	}
	// The old wording is gone: it described only the static catalog.
	if strings.Contains(text, "the runner's own catalog") {
		t.Errorf("the explanation still says the tools come from the runner's own catalog:\n%s", text)
	}
}

// TestExplainWithoutToolsSaysNothing: a harness that grants no tools must
// not gain a line about them.
func TestExplainWithoutToolsSaysNothing(t *testing.T) {
	text := joined(mustEngine(t, noToolsBase).Explain())
	if strings.Contains(text, "Gets these tools") {
		t.Errorf("a harness without tools still explains tools:\n%s", text)
	}
}

// TestRiskSaysTheRunnerFetchesButDoesNotScore: the runner host reaching its
// mirror is a consequence worth saying (ADR-0026, Consequences), and not a
// risk the agent gains - it cannot install packages itself and every package
// is checked before it is installed. So the reason is there and the level is
// whatever the rest of the harness earns.
func TestRiskSaysTheRunnerFetchesButDoesNotScore(t *testing.T) {
	r, why := mustEngine(t, toolsBase).Risk()
	if !strings.Contains(joined(why), "may make the runner fetch packages from its mirror, which may be Alpine's community repository") {
		t.Errorf("the rating does not say why:\n%s", joined(why))
	}
	// Nothing else in this harness: the reason alone must not lift it.
	if r != RiskLow {
		t.Errorf("risk = %s, want low: fetching packages adds no risk of its own", r)
	}
}

// TestRiskToolsReasonAloneIsTheOnlyOne: the reason is said even when it is
// the only thing to say, and it is the only thing said - a scoring reason
// could never reach this case, because a score of 0 returns with whatever
// reasons it had collected and no more.
func TestRiskToolsReasonAloneIsTheOnlyOne(t *testing.T) {
	_, list := mustEngine(t, toolsBase).Risk()
	if len(list) != 1 || !strings.HasPrefix(list[0], "may make the runner fetch packages from its mirror") {
		t.Errorf("risk reasons = %q, want exactly the fetch reason", list)
	}
}

// TestRiskWithoutToolsHasNoFetchReason: the denied path for the reason.
func TestRiskWithoutToolsHasNoFetchReason(t *testing.T) {
	r, why := mustEngine(t, noToolsBase).Risk()
	if strings.Contains(joined(why), "fetch packages") {
		t.Errorf("a harness without tools still says the runner fetches:\n%s", joined(why))
	}
	if r != RiskLow || len(why) != 0 {
		t.Errorf("risk = %s with reasons %q, want low and none", r, why)
	}
}
