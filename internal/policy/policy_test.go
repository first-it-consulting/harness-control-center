package policy

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

const base = `
apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: test}
spec:
  runtime: claude-code
  prompt: do things
`

const granted = base + `
  permissions:
    network:
      egress:
        - host: gitlab.com
        - host: "*.npmjs.org"
          ports: [443, 80]
    credentials: [gitlab-main]
    tools:
      install: [ripgrep, node@22]
    subagents: {max: 2}
  approvals:
    requireFor: [git.push, delete.*]
`

// The reasons wear the prefix "Because it " wherever they are shown - the run
// dialog and the risk card - so every one must open with a verb. A reason
// that opens with "its" or "the" would read "Because it its…" or "Because it
// the…", which is what this holds the line against. The corpus triggers every
// reason the rating can say, so a line added later that opens with a
// pronoun or determiner fails here.
func TestRiskReasonsReadAfterBecauseIt(t *testing.T) {
	https := strings.Replace(modelOnHome, "http://mac-studio.fritz.box:8000", "https://mac-studio.fritz.box:8000", 1)
	docs := []string{
		base,
		granted,
		base + modelOnLan,
		base + modelOnHome,
		base + https,
		base + modelOnPublic,
		base + mcpStdioPlain,
		base + mcpStdioPinned,
		base + mcpStdioUnpinned,
		base + mcpStdioSecret,
		base + mcpStdioWildcard,
		base + mcpSSE,
		base + "  trigger: {schedule: '0 2 * * *'}\n",
		base + "  trigger: {loop: {maxIterations: 4, interval: 10m}}\n",
		base + "  permissions:\n    secrets: [{name: db-password, env: PGPASSWORD}]\n    network: {egress: [{host: api.github.com}]}\n",
	}
	// A word "Because it " already supplies, or a subject a sentence of its
	// own would open with, cannot follow it.
	bad := map[string]bool{
		"it": true, "its": true, "it's": true, "the": true, "this": true, "that": true,
		"these": true, "those": true, "a": true, "an": true, "his": true, "her": true,
		"their": true, "my": true, "your": true, "agent": true, "model": true,
		"server": true, "mcp": true, "runner": true, "sandbox": true, "harness": true,
	}
	seen := 0
	for _, doc := range docs {
		_, why := mustEngine(t, doc).Risk()
		for _, r := range why {
			seen++
			fields := strings.Fields(r)
			if len(fields) == 0 {
				t.Error("the rating said an empty reason")
				continue
			}
			first := strings.ToLower(strings.Trim(fields[0], ".,:;()"))
			if bad[first] {
				t.Errorf("the reason %q would read \"Because it %s\"", r, r)
			}
			if fields[0][0] < 'a' || fields[0][0] > 'z' {
				t.Errorf("the reason %q does not open with a lowercase verb: %q", r, fields[0])
			}
		}
	}
	if seen < 20 {
		t.Errorf("the corpus produced only %d reasons; it does not cover the lines", seen)
	}
}

func mustEngine(t *testing.T, doc string) *Engine {
	t.Helper()
	h, err := spec.Parse([]byte(doc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	e, err := New(h)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return e
}

func TestNewRejectsInvalid(t *testing.T) {
	if _, err := New(nil); err == nil {
		t.Error("New(nil) succeeded")
	}
	if _, err := New(&spec.Harness{}); err == nil {
		t.Error("New(unvalidated empty harness) succeeded")
	}
}

func TestDefaultDeniesEverything(t *testing.T) {
	e := mustEngine(t, base)
	checks := map[string]Decision{
		"egress":     e.CheckEgress("example.com", 443),
		"credential": e.CheckCredential("gitlab-main"),
		"tool":       e.CheckToolInstall("ripgrep"),
		"subagent":   e.CheckSpawnSubagent(0),
	}
	for name, d := range checks {
		if d.Allowed {
			t.Errorf("%s allowed by default: %s", name, d.Reason)
		}
		if d.Reason == "" {
			t.Errorf("%s: empty reason", name)
		}
	}
	if risk, _ := e.Risk(); risk != RiskSafe {
		t.Errorf("Risk = %v, want safe", risk)
	}
}

func TestCheckEgress(t *testing.T) {
	e := mustEngine(t, granted)
	tests := []struct {
		host string
		port int
		want bool
	}{
		{"gitlab.com", 443, true},
		{"GITLAB.com.", 443, true},
		{"gitlab.com", 80, false},
		{"gitlab.com", 22, false},
		{"evil.gitlab.com", 443, false}, // exact rule does not cover subdomains
		{"registry.npmjs.org", 443, true},
		{"registry.npmjs.org", 80, true},
		{"a.b.npmjs.org", 443, true},
		{"npmjs.org", 443, false},     // wildcard does not cover the apex
		{"evilnpmjs.org", 443, false}, // suffix must be on a label boundary
		{"npmjs.org.evil.com", 443, false},
		{"140.82.112.3", 443, false},
		{"[::1]", 443, false},
		{"169.254.169.254", 80, false},
		{"", 443, false},
		// Parser differentials: these suffix-match "*.npmjs.org" but a URL
		// or socket parser could resolve them to a different host.
		{"evil.com#.npmjs.org", 443, false},
		{"evil.com/.npmjs.org", 443, false},
		{"evil.com?.npmjs.org", 443, false},
		{"user@evil.com.npmjs.org", 443, false},
		{"evil.com:443.npmjs.org", 443, false},
		{"evil.com\x00.npmjs.org", 443, false},
		{"evil com.npmjs.org", 443, false},
		{"evil..npmjs.org", 443, false},
		{"*.npmjs.org", 443, false},
		{"gitlab.com:443", 443, false},
	}
	for _, tt := range tests {
		if got := e.CheckEgress(tt.host, tt.port); got.Allowed != tt.want {
			t.Errorf("CheckEgress(%q, %d) = %+v, want allowed=%v", tt.host, tt.port, got, tt.want)
		}
	}
}

func TestCheckCredentialAndTools(t *testing.T) {
	e := mustEngine(t, granted)
	if !e.CheckCredential("gitlab-main").Allowed || e.CheckCredential("github-main").Allowed {
		t.Error("credential checks wrong")
	}
	tools := map[string]bool{
		"ripgrep":    true,
		"ripgrep@14": true, // unpinned grant allows any version
		"node@22":    true,
		"node":       false, // pinned grant does not allow unpinned
		"node@23":    false,
		"curl":       false,
		// Malformed references are denied even when the name is granted.
		"ripgrep@14;rm -rf /": false,
		"ripgrep@$(id)":       false,
		"ripgrep@":            false,
		"ripgrep@14@15":       false,
		"ripgrep ":            false,
		"":                    false,
	}
	for pkg, want := range tools {
		if got := e.CheckToolInstall(pkg).Allowed; got != want {
			t.Errorf("CheckToolInstall(%q) = %v, want %v", pkg, got, want)
		}
	}
}

func TestCheckSpawnSubagent(t *testing.T) {
	e := mustEngine(t, granted)
	for running, want := range []bool{true, true, false, false} {
		if got := e.CheckSpawnSubagent(running).Allowed; got != want {
			t.Errorf("CheckSpawnSubagent(%d) = %v, want %v", running, got, want)
		}
	}
}

func TestRequiresApproval(t *testing.T) {
	e := mustEngine(t, granted)
	tests := map[string]bool{
		"git.push":        true,
		"git.push.force":  true, // a pattern covers what is below it
		"git.commit":      false,
		"delete":          true,
		"delete.file":     true,
		"delete.repo.all": true,
		"deleted.file":    false,
	}
	for action, want := range tests {
		if got := e.RequiresApproval(action); got != want {
			t.Errorf("RequiresApproval(%q) = %v, want %v", action, got, want)
		}
	}
}

// Every pattern the runner accepts must hold what it names: bare groups
// ("mcp", "mcp.<server>", "http") are prefixes too.
func TestBarePatternsMatch(t *testing.T) {
	for pattern, action := range map[string]string{
		"mcp":           "mcp.notes.delete_note",
		"mcp.notes":     "mcp.notes.delete_note",
		"http":          "http.delete",
		"git":           "git.push",
		"a2a":           "a2a.rev.send",
		"a2a.rev":       "a2a.rev.send",
		"mcp.notes.del": "", // not a dot boundary: no match
	} {
		e := mustEngine(t, base+"  approvals: {requireFor: ["+pattern+"]}\n")
		probe := action
		if probe == "" {
			probe = "mcp.notes.delete_note"
		}
		if got := e.RequiresApproval(probe); got != (action != "") {
			t.Errorf("pattern %q, action %q: %v", pattern, probe, got)
		}
	}
}

func TestCheckChildCanOnlyNarrow(t *testing.T) {
	e := mustEngine(t, granted)
	egress := func(host string, ports ...int) spec.Permissions {
		return spec.Permissions{Network: spec.Network{Egress: []spec.EgressRule{{Host: host, Ports: ports}}}}
	}
	tests := []struct {
		name  string
		child spec.Permissions
		want  bool
	}{
		{"nothing", spec.Permissions{}, true},
		{"same exact host", egress("gitlab.com", 443), true},
		{"default port", egress("gitlab.com"), true},
		{"other port", egress("gitlab.com", 80), false},
		{"host under wildcard", egress("registry.npmjs.org", 80), true},
		{"same wildcard", egress("*.npmjs.org", 443), true},
		{"narrower wildcard", egress("*.cdn.npmjs.org", 443), true},
		{"wildcard over exact", egress("*.gitlab.com", 443), false},
		{"other host", egress("example.com", 443), false},
		{"invalid host", egress("*", 443), false},
		{"private networks", spec.Permissions{Network: spec.Network{AllowPrivateNetworks: true}}, false},
		{"granted credential", spec.Permissions{Credentials: []string{"gitlab-main"}}, true},
		{"other credential", spec.Permissions{Credentials: []string{"aws-root"}}, false},
		{"granted tool", spec.Permissions{Tools: spec.Tools{Install: []string{"node@22"}}}, true},
		{"other tool", spec.Permissions{Tools: spec.Tools{Install: []string{"curl"}}}, false},
		{"fewer subagents", spec.Permissions{Subagents: spec.Subagents{Max: 1}}, true},
		{"more subagents", spec.Permissions{Subagents: spec.Subagents{Max: 3}}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := e.CheckChild(tt.child); got.Allowed != tt.want {
				t.Errorf("CheckChild = %+v, want allowed=%v", got, tt.want)
			}
		})
	}
}

func TestRisk(t *testing.T) {
	tests := []struct {
		name string
		doc  string
		want Risk
	}{
		{"offline", base, RiskSafe},
		{"network only", base + "  permissions: {network: {egress: [{host: a.com}]}}\n", RiskLow},
		{"credentials only", base + "  permissions: {credentials: [x]}\n", RiskLow},
		{"network and credentials", base + "  permissions: {network: {egress: [{host: a.com}]}, credentials: [x]}\n", RiskLow},
		{"private networks", base + "  permissions: {network: {allowPrivateNetworks: true, egress: [{host: nas.lan}]}}\n", RiskMedium},
		{"everything", granted, RiskHigh},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, why := mustEngine(t, tt.doc).Risk()
			if got != tt.want {
				t.Errorf("Risk = %v (%v), want %v", got, why, tt.want)
			}
			if got != RiskSafe && len(why) == 0 {
				t.Error("non-safe risk without reasons")
			}
		})
	}
}

// A risk line has to say what the grant actually is. An agent allowed to
// reach one named host on one port is not roaming the internet, and the
// person deciding whether to start it should not have to work that out from
// a phrase written for the wildcard case.
func TestRiskNamesWhatTheNetworkGrantIs(t *testing.T) {
	one := base + "  permissions: {network: {egress: [{host: api.example.com}]}}\n"
	if _, why := mustEngine(t, one).Risk(); !slices.Contains(why, "can connect to 1 named host") {
		t.Errorf("one named host: %v", why)
	}
	two := base + "  permissions: {network: {egress: [{host: api.example.com}, {host: files.example.com}]}}\n"
	if _, why := mustEngine(t, two).Risk(); !slices.Contains(why, "can connect to 2 named hosts") {
		t.Errorf("two named hosts: %v", why)
	}
	wide := base + "  permissions: {network: {egress: [{host: \"*.example.com\"}]}}\n"
	if _, why := mustEngine(t, wide).Risk(); !slices.Contains(why, "can reach the internet") ||
		!slices.Contains(why, "uses wildcard hosts") {
		t.Errorf("a wildcard still says what it opens: %v", why)
	}
	// The words changed, the tiers moved with the rules (ADR-0028): an
	// allowlist of named hosts is low, a wildcard is medium.
	for doc, want := range map[string]Risk{one: RiskLow, two: RiskLow, wide: RiskMedium} {
		if r, why := mustEngine(t, doc).Risk(); r != want {
			t.Errorf("the wording changed the tier (%v), want %s: %v", why, want, doc)
		}
	}
}

// The model's own plumbing, said without scoring: its host and port in the
// allowlist, the credential that talks to it, the network it sits on.
const modelOnLan = `  model: {name: m, endpoint: 'http://nas.lan:11434', credential: llm}
  permissions:
    credentials: [llm]
    network:
      allowPrivateNetworks: true
      egress: [{host: nas.lan, ports: [11434]}]
`

// A model on a home router's name, declared as the person's own network:
// the name says nothing reserved, so the declaration is what puts the model
// on the person's own network in the rating's words (ADR-0028).
const modelOnHome = `  model: {name: m, endpoint: 'http://mac-studio.fritz.box:8000', credential: llm, local: true}
  permissions:
    credentials: [llm]
    network:
      allowPrivateNetworks: true
      egress: [{host: mac-studio.fritz.box, ports: [8000]}]
`

const modelOnPublic = `  model: {name: m, endpoint: 'https://api.anthropic.com', credential: anthropic}
  permissions:
    credentials: [anthropic]
    network: {egress: [{host: api.anthropic.com}]}
`

// TestRiskTiers pins the four levels on harnesses shaped like the ones
// people actually run, and the boundary of every rule (ADR-0028): the
// model's plumbing is said without scoring, every other grant rates, and
// the highest matching tier wins.
func TestRiskTiers(t *testing.T) {
	tests := []struct {
		name string
		doc  string
		want Risk
		says []string // reasons that must be said, scored or not
	}{
		{"nothing at all", base, RiskSafe, nil},
		{"hello-offline", base + modelOnLan, RiskSafe, []string{
			"has its model on your own network, unencrypted (http)",
			"acts with its model's own credential",
			"reaches its model at nas.lan:11434",
		}},
		// The declaration puts a router name on the person's own network in
		// the rating's words: one own-network line, carrying the clear text
		// with it, and nothing scores (ADR-0028).
		{"declared own-network model, unencrypted", base + modelOnHome, RiskSafe, []string{
			"has its model on your own network, unencrypted (http)",
			"acts with its model's own credential",
			"reaches its model at mac-studio.fritz.box:8000",
		}},
		// The declaration is the model's own: a second private name beside
		// it is a grant like any other and keeps the medium.
		{"declared own-network model with another private host", base + strings.Replace(modelOnHome,
			"egress: [{host: mac-studio.fritz.box, ports: [8000]}]",
			"egress: [{host: mac-studio.fritz.box, ports: [8000]}, {host: truenas.lan}]", 1), RiskMedium, []string{
			"can reach your private network",
			"can connect to 1 named host",
		}},
		// The same declaration over https: the own-network words, and the
		// clear-text line gone because there is no clear text.
		{"declared own-network model over https", base + strings.Replace(modelOnHome,
			"http://mac-studio.fritz.box:8000", "https://mac-studio.fritz.box:8000", 1), RiskSafe, []string{
			"has its model on your own network",
		}},
		// The name itself says home: .fritz.box is reserved for home
		// routers, so the rating says own-network with no declaration at
		// all. The declaration still carries names that say nothing
		// reserved; this one needs it no more.
		{"home-name model not declared", base + strings.Replace(modelOnHome, ", local: true", "", 1), RiskSafe, []string{
			"has its model on your own network, unencrypted (http)",
			"acts with its model's own credential",
			"reaches its model at mac-studio.fritz.box:8000",
		}},
		{"write-me-poem", base + modelOnPublic, RiskSafe, []string{
			"acts with its model's own credential",
			"reaches its model at api.anthropic.com:443",
		}},
		{"tree-version", base + strings.Replace(modelOnPublic,
			"network: {egress: [{host: api.anthropic.com}]}",
			"network: {egress: [{host: api.anthropic.com}]}\n    tools: {install: [tree]}", 1), RiskSafe,
			[]string{"may make the runner fetch packages"}},
		// A named private host is scored with the grant: the flag lifts the
		// proxy's resolved-IP check, not the allowlist, so any allowed name
		// may answer a private address - a private model with a named
		// private host beside it is not low (ADR-0028).
		{"ping-truenas", base + strings.Replace(strings.Replace(modelOnLan,
			"credentials: [llm]", "credentials: [llm, truenas]", 1),
			"egress: [{host: nas.lan, ports: [11434]}]",
			"egress: [{host: nas.lan, ports: [11434]}, {host: truenas.lan}]", 1), RiskMedium, []string{
			"can connect to 1 named host",
			"can act with your credentials",
			"can reach your private network",
		}},
		{"my-harness", base + "  permissions:\n    secrets: [{name: db-password, env: PGPASSWORD}]\n", RiskHigh,
			[]string{"can read secrets itself"}},
		// The flag lifts the proxy's resolved-IP check, not the allowlist:
		// a public name may answer a private address (rebinding), so the
		// grant rates medium even with no private name in the allowlist
		// and a model that is not on the network (ADR-0028).
		{"rebinding reach", base + strings.Replace(modelOnPublic,
			"network: {egress: [{host: api.anthropic.com}]}",
			"network:\n      allowPrivateNetworks: true\n      egress: [{host: api.anthropic.com}, {host: files.example.com}]", 1),
			RiskMedium, []string{"can reach your private network", "can connect to 1 named host"}},
		// The model's host listed in the allowlist twice is still the
		// model's own plumbing, not a second grant.
		{"model host listed twice", base + strings.Replace(modelOnLan,
			"egress: [{host: nas.lan, ports: [11434]}]",
			"egress: [{host: nas.lan, ports: [11434]}, {host: nas.lan, ports: [11434]}]", 1), RiskSafe, nil},
		// A credential that serves more than the model is a grant of its
		// own, even when the model's plumbing is otherwise said.
		{"credential for the model and another host", base + strings.Replace(modelOnLan,
			"credentials: [llm]", "credentials: [llm, gitlab]", 1), RiskLow,
			[]string{"can act with your credentials"}},
		// A wildcard that covers the model's host is still a wildcard.
		{"wildcard covering the model host", base + `  model: {name: m, endpoint: 'http://llm.example.com:4000', credential: llm}
  permissions:
    credentials: [llm]
    network: {egress: [{host: "*.example.com", ports: [4000]}]}
`, RiskMedium, []string{
			"can reach the internet",
			"uses wildcard hosts",
		}},
		// The wildcard really covers the model's host and the rest of the
		// harness is scored - a named host and a credential that is not the
		// model's - so the wildcard still wins and the combination is the
		// exfiltration path: high, with both halves said.
		{"wildcard over the model host with scored grants", base + `  model: {name: m, endpoint: 'http://llm.example.com:4000', credential: llm}
  permissions:
    credentials: [llm, gitlab]
    network: {egress: [{host: "*.example.com", ports: [4000]}, {host: gitlab.com}]}
`, RiskHigh, []string{
			"can reach the internet with your credentials",
			"can connect to 1 named host",
		}},
		// The model's plumbing is said only while it stays the model's:
		// http to a model on a public host crosses someone else's network.
		{"unencrypted model on a public host", base + strings.Replace(strings.Replace(modelOnPublic,
			"https://api.anthropic.com", "http://api.anthropic.com", 1),
			"network: {egress: [{host: api.anthropic.com}]}",
			"network: {egress: [{host: api.anthropic.com, ports: [80]}]}", 1), RiskMedium,
			[]string{"talks to its model unencrypted (http)"}},
		// The exfiltration path: roam, and act as the person.
		{"wildcard with credentials", base + "  permissions: {network: {egress: [{host: \"*.example.com\"}]}, credentials: [x]}\n", RiskHigh,
			[]string{"can reach the internet with your credentials"}},
		// The private grant rates when the model does not sit on it.
		{"private network without a model on it", base + "  permissions: {network: {allowPrivateNetworks: true, egress: [{host: nas.lan}]}}\n", RiskMedium,
			[]string{"can reach your private network"}},
		{"subagents", base + "  permissions: {subagents: {max: 1}}\n", RiskLow, []string{"can start subagents"}},
		{"schedule", base + "  trigger: {schedule: '0 2 * * *'}\n", RiskLow, []string{"runs again and again without anyone watching"}},
		{"controls other agents", base + strings.Replace(modelOnPublic,
			"  permissions:", "  session: {}\n  permissions:", 1) + "  supervise: {maxStarts: 1}\n", RiskMedium,
			[]string{"controls other agents"}},
		{"decides approvals", base + strings.Replace(modelOnPublic,
			"  permissions:", "  session: {}\n  permissions:", 1) + "  supervise: {maxStarts: 1, approve: {enabled: true, maxPerDay: 7}}\n", RiskHigh,
			[]string{"decides approvals for other agents by its prompt"}},
	}
	// The model's own network is said once: over http the one line carries
	// the clear text with it, and the bare line stays for https. These cases
	// pin that the partner line never appears beside it (exact lines: the
	// http line contains the bare one as a prefix, so a substring check
	// could not tell them apart).
	once := map[string][]string{
		"hello-offline": {"has its model on your own network"},
		"declared own-network model, unencrypted": {"has its model on your own network"},
		"declared own-network model over https":   {"has its model on your own network, unencrypted (http)"},
		"home-name model not declared":            {"has its model on your own network"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, why := mustEngine(t, tt.doc).Risk()
			if got != tt.want {
				t.Errorf("Risk = %v (%v), want %v", got, why, tt.want)
			}
			joined := strings.Join(why, " | ")
			for _, want := range tt.says {
				if !strings.Contains(joined, want) {
					t.Errorf("the rating does not say %q: %v", want, why)
				}
			}
			for _, want := range once[tt.name] {
				for _, got := range why {
					if got == want {
						t.Errorf("the rating says %q beside its partner line: %v", want, why)
					}
				}
			}
			if got != RiskSafe && len(why) == 0 {
				t.Error("a rating without reasons")
			}
		})
	}
}

// An explanation is read out loud to yourself, not parsed: a duration reads
// "30m", not "30m0s".
func TestExplainPrintsDurationsBriefly(t *testing.T) {
	out := strings.Join(mustEngine(t, base).Explain(), "\n")
	if !strings.Contains(out, "Stops after 30m per run") {
		t.Errorf("the run's timeout is not brief:\n%s", out)
	}
	if strings.Contains(out, "30m0s") {
		t.Errorf("a raw duration is left in the explanation:\n%s", out)
	}
}

// An explanation names the local runner a pinned target names: a person
// reading it must know which machine the agent will run on.
func TestExplainNamesAPinnedLocalRunner(t *testing.T) {
	out := strings.Join(mustEngine(t, base+"  target: local:p2\n").Explain(), "\n")
	if !strings.Contains(out, "the local runner p2") {
		t.Errorf("the pinned explanation does not name the runner:\n%s", out)
	}
}

func TestExplain(t *testing.T) {
	offline := strings.Join(mustEngine(t, base).Explain(), "\n")
	for _, want := range []string{"this computer", "no network access", "no credentials", "Cannot start other agents", "$1.00", "1,000,000 tokens", "only when you start it", "hand back up to 4,096 MiB of artifacts"} {
		if !strings.Contains(offline, want) {
			t.Errorf("offline explanation missing %q:\n%s", want, offline)
		}
	}
	full := strings.Join(mustEngine(t, granted).Explain(), "\n")
	for _, want := range []string{"gitlab.com,", "any subdomain of npmjs.org (ports 443, 80)", "gitlab-main", "never sees these secrets", "up to 2 helper agents", "Asks you before: git.push, delete.*"} {
		if !strings.Contains(full, want) {
			t.Errorf("full explanation missing %q:\n%s", want, full)
		}
	}
}

// TestExplainNamesTheImage pins hcc-uw16: the explanation says which
// image the run boots, so a person sees where the agent lives - and
// which image a harness that names none gets.
func TestExplainNamesTheImage(t *testing.T) {
	out := strings.Join(mustEngine(t, base).Explain(), "\n")
	if !strings.Contains(out, "in the claude-code image.") {
		t.Errorf("the explanation does not name the defaulted image:\n%s", out)
	}
	named := base + "  sandbox: {image: base-dev}\n"
	out2 := strings.Join(mustEngine(t, named).Explain(), "\n")
	if !strings.Contains(out2, "in the base-dev image.") {
		t.Errorf("the explanation does not name the written image:\n%s", out2)
	}
}

func TestGroupDigits(t *testing.T) {
	for in, want := range map[int64]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567"} {
		if got := groupDigits(in); got != want {
			t.Errorf("groupDigits(%d) = %q, want %q", in, got, want)
		}
	}
}

// FuzzCheckEgress asserts the core wildcard property: an allowed host is
// always either an exact rule or a strict subdomain of a wildcard rule.
func FuzzCheckEgress(f *testing.F) {
	e, err := New(mustParse(f, granted))
	if err != nil {
		f.Fatal(err)
	}
	for _, s := range []string{"gitlab.com", "x.npmjs.org", "npmjs.org", "evilnpmjs.org", "1.1.1.1", ""} {
		f.Add(s, 443)
	}
	f.Fuzz(func(t *testing.T, host string, port int) {
		d := e.CheckEgress(host, port)
		if !d.Allowed {
			return
		}
		h := spec.NormalizeHost(host)
		if err := spec.ValidateHostName(h); err != nil {
			t.Fatalf("allowed host %q that is not a plain DNS name: %v", host, err)
		}
		if h != "gitlab.com" && !strings.HasSuffix(h, ".npmjs.org") {
			t.Fatalf("allowed unexpected host %q (%q): %s", host, h, d.Reason)
		}
		if port != 443 && port != 80 {
			t.Fatalf("allowed unexpected port %d", port)
		}
	})
}

func mustParse(tb testing.TB, doc string) *spec.Harness {
	tb.Helper()
	h, err := spec.Parse([]byte(doc))
	if err != nil {
		tb.Fatal(err)
	}
	return h
}

const modelHarness = base + `
  model:
    name: Ornith-1.5-35B-A3B-MLX
    endpoint: http://llm.example:4000
    credential: llm
    contextWindow: 262144
  permissions:
    credentials: [llm]
    network:
      allowPrivateNetworks: true
      egress:
        - host: llm.example
          ports: [4000]
`

func TestModelEndpointMustBeAllowed(t *testing.T) {
	e := mustEngine(t, modelHarness)
	risk, why := e.Risk()
	// The model is on a public host over http: the clear text crosses
	// someone else's network, so this scores (ADR-0028).
	if risk != RiskMedium || !slices.Contains(why, "talks to its model unencrypted (http)") {
		t.Errorf("risk %v %v", risk, why)
	}
	explained := strings.Join(e.Explain(), "\n")
	for _, want := range []string{"Uses the model Ornith-1.5-35B-A3B-MLX at http://llm.example:4000, authenticated with llm, with a context window of 262,144 tokens.", "UNENCRYPTED"} {
		if !strings.Contains(explained, want) {
			t.Errorf("explanation missing %q:\n%s", want, explained)
		}
	}
	params := mustEngine(t, strings.Replace(modelHarness, "    contextWindow: 262144\n", "    contextWindow: 262144\n    smallModel: qwen3-4b\n    maxOutputTokens: 32000\n    thinkingTokens: 16000\n", 1))
	explained = strings.Join(params.Explain(), "\n")
	for _, want := range []string{"Quick side tasks use qwen3-4b at the same endpoint", "at most 32,000 tokens long", "think for up to 16,000 tokens per answer"} {
		if !strings.Contains(explained, want) {
			t.Errorf("explanation missing %q:\n%s", want, explained)
		}
	}
	notAllowed := strings.Replace(modelHarness, "ports: [4000]", "ports: [443]", 1)
	h, err := spec.Parse([]byte(notAllowed))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(h); err == nil || !strings.Contains(err.Error(), "not in the egress allowlist") {
		t.Errorf("New with unreachable model endpoint = %v", err)
	}
}

func TestExplainTriggers(t *testing.T) {
	e := mustEngine(t, base+"  trigger: {loop: {maxIterations: 4, interval: 10m}}\n  budget: {maxTokens: 1000, maxCostUSD: 2}\n")
	text := strings.Join(e.Explain(), "\n")
	for _, want := range []string{"up to 4 times in a row (10m0s apart)", "4,000 tokens (or $8.00)", "first run that does not succeed"} {
		if !strings.Contains(text, want) {
			t.Errorf("loop explanation missing %q:\n%s", want, text)
		}
	}
	if risk, why := e.Risk(); risk != RiskLow || !slices.Contains(why, "runs again and again without anyone watching") {
		t.Errorf("loop risk = %s %v", risk, why)
	}
	e = mustEngine(t, base+"  trigger: {schedule: '0 2 * * *'}\n")
	if text := strings.Join(e.Explain(), "\n"); !strings.Contains(text, `cron schedule "0 2 * * *" (times in UTC)`) || !strings.Contains(text, "skipped while the previous one") {
		t.Errorf("schedule explanation:\n%s", text)
	}
}

func TestExplainSession(t *testing.T) {
	const model = "  model: {name: m, endpoint: 'https://api.anthropic.com'}\n" +
		"  permissions: {network: {egress: [{host: api.anthropic.com}]}}\n"
	e := mustEngine(t, base+model+"  session: {idleTimeout: 45m}\n")
	text := strings.Join(e.Explain(), "\n")
	const want = "Live session: people using this runner or the Control Center can send the agent messages while it runs. After each turn it waits up to 45m for a message, keeping its sandbox; the sandbox timeout still ends it."
	if !strings.Contains(text, want) {
		t.Errorf("session explanation missing %q:\n%s", want, text)
	}
	// Without the opt-in nothing may mention a live session.
	for _, line := range mustEngine(t, base+model).Explain() {
		if strings.HasPrefix(line, "Live session") {
			t.Errorf("harness without spec.session explains: %q", line)
		}
	}
	// A session adds no reach and no permission, so the risk rating must
	// not move: only people may write, and sandbox.timeout still bounds it.
	plain, _ := mustEngine(t, base+model).Risk()
	live, why := e.Risk()
	if live != plain {
		t.Errorf("Risk with a session = %s (%v), want the session-less risk %s", live, why, plain)
	}
}

func TestShortDur(t *testing.T) {
	for in, want := range map[time.Duration]string{
		45 * time.Minute: "45m", 2 * time.Hour: "2h", 90 * time.Minute: "1h30m",
		30 * time.Second: "30s", 24 * time.Hour: "24h", 1*time.Minute + 30*time.Second: "1m30s",
	} {
		if got := shortDur(in); got != want {
			t.Errorf("shortDur(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestApprovalVocabulary(t *testing.T) {
	patterns := func(mcp []string, p ...string) *spec.Spec {
		s := &spec.Spec{Approvals: spec.Approvals{RequireFor: p}}
		for _, m := range mcp {
			s.MCP.Servers = append(s.MCP.Servers, spec.MCPServer{Name: m, Plugin: "x"})
		}
		return s
	}
	if err := CheckApprovalPatterns(patterns(nil, "git.push", "http.delete", "http.*", "git.*", "http.other")); err != nil {
		t.Errorf("supported patterns refused: %v", err)
	}
	if err := CheckApprovalPatterns(patterns([]string{"gitlab"}, "mcp.*", "mcp", "mcp.gitlab.*", "mcp.gitlab.create_issue")); err != nil {
		t.Errorf("MCP patterns refused: %v", err)
	}
	for _, p := range []string{"git.push.default-branch", "delete.*", "shell.exec", "*", "http.connect", "gi.*", "mcp.*", "mcp.gitlab.x"} {
		if err := CheckApprovalPatterns(patterns(nil, p)); err == nil {
			t.Errorf("%q accepted", p)
		}
	}
	if err := CheckApprovalPatterns(patterns([]string{"gitlab"}, "mcp.github.*")); err == nil {
		t.Error("a pattern for an undeclared MCP server was accepted")
	}
	a2a := &spec.Spec{A2A: spec.A2A{Agents: []spec.A2AAgent{{Name: "rev", URL: "https://x.example.com"}}}}
	for p, want := range map[string]bool{"a2a.*": true, "a2a.rev.send": true, "a2a.rev.*": true, "a2a.rev.read": true,
		"a2a.rev.delete": false, "a2a.other.send": false, "a2a.rev.send.x": false} {
		a2a.Approvals.RequireFor = []string{p}
		if got := CheckApprovalPatterns(a2a) == nil; got != want {
			t.Errorf("A2A pattern %q accepted = %v", p, got)
		}
	}
	for m, want := range map[string]string{"message/send": "a2a.rev.send", "message/stream": "a2a.rev.send", "tasks/cancel": "a2a.rev.cancel",
		"tasks/get": "a2a.rev.read", "tasks/send": "a2a.rev.send", "tasks/sendSubscribe": "a2a.rev.send",
		"tasks/pushNotificationConfig/set": "a2a.rev.send", "something/new": "a2a.rev.send"} {
		if got := A2AAction("rev", m); got != want {
			t.Errorf("A2AAction(%s) = %s", m, got)
		}
	}
	if got := MCPAction("gitlab", "Create_Issue"); got != "mcp.gitlab.create_issue" {
		t.Errorf("MCPAction = %q", got)
	}
	for _, tt := range []struct {
		method, path string
		want         []string
	}{
		{"GET", "/api/v4/projects", []string{"http.get"}},
		{"POST", "/group/repo.git/git-receive-pack", []string{"http.post", "git.push"}},
		{"POST", "/group/repo.git/git-upload-pack", []string{"http.post"}},
		{"PROPFIND", "/", []string{"http.other"}},
		{"delete", "/x", []string{"http.delete"}},
	} {
		if got := HTTPActions(tt.method, tt.path); !slices.Equal(got, tt.want) {
			t.Errorf("HTTPActions(%s %s) = %v, want %v", tt.method, tt.path, got, tt.want)
		}
	}
	e := mustEngine(t, base+"  approvals: {requireFor: [git.*]}\n")
	if !e.RequiresApprovalAny(HTTPActions("POST", "/r.git/git-receive-pack")) || e.RequiresApprovalAny(HTTPActions("GET", "/r.git/info/refs")) {
		t.Error("git.* gate misclassified")
	}
}

func TestSecretsAreHighRiskAndExplained(t *testing.T) {
	e := mustEngine(t, base+`  permissions:
    secrets: [{name: db-password, env: PGPASSWORD}, {name: kubeconfig, file: .kube/config}]
`)
	risk, why := e.Risk()
	if risk != RiskHigh || !slices.Contains(why, "can read secrets itself (and could send them where it may connect)") {
		t.Errorf("risk %v %v", risk, why)
	}
	explained := strings.Join(e.Explain(), "\n")
	for _, want := range []string{"can READ the secret db-password (as the environment variable PGPASSWORD). It has no network",
		"the secret kubeconfig (in the file ~/.kube/config)"} {
		if !strings.Contains(explained, want) {
			t.Errorf("explanation missing %q:\n%s", want, explained)
		}
	}
}

func TestEnvIsExplainedWithoutRisk(t *testing.T) {
	e := mustEngine(t, base+"  env: {REGION: eu, DB_HOST: db.lan}\n")
	if risk, why := e.Risk(); risk != RiskSafe {
		t.Errorf("risk %v %v", risk, why)
	}
	if got := strings.Join(e.Explain(), "\n"); !strings.Contains(got, "Sets the environment variables DB_HOST, REGION for the agent (not secret") {
		t.Errorf("explanation:\n%s", got)
	}
}

// TestExplainTurnLimit: a turn limit is a cap on the agent, so the
// explanation says the run stops after that many turns - and says nothing
// about turns at all when the harness set no limit.
func TestExplainTurnLimit(t *testing.T) {
	out := strings.Join(mustEngine(t, base+"  budget: {maxTurns: 25}\n").Explain(), "\n")
	if !strings.Contains(out, "25 agent turns") {
		t.Errorf("the turn limit is not explained:\n%s", out)
	}
	offline := strings.Join(mustEngine(t, base).Explain(), "\n")
	if strings.Contains(offline, "turns") {
		t.Errorf("a harness with no limit grew a turn line:\n%s", offline)
	}
}
