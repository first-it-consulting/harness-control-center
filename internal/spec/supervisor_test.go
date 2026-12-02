package spec

import (
	"strconv"
	"strings"
	"testing"
)

// A supervisor is a live agent that watches, messages and starts the agents
// that name it, and may decide their approval gates only when its harness
// says so. Because it reads text its agents read, its own harness is locked
// down by validation rather than by convention: every refusal below is a
// capability a person has to take away from it deliberately.

// supervisorDoc is a supervisor harness that is valid on its own; extras are
// appended under spec with two more spaces of indentation.
func supervisorDoc(deep string, extras ...string) string {
	doc := "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: boss}\nspec:\n" +
		"  runtime: claude-code\n  prompt: watch over them\n" +
		"  model: {name: m, endpoint: 'https://api.example', credential: modelkey}\n" +
		"  permissions:\n    network:\n      egress:\n        - {host: api.example, ports: [443]}\n" +
		"    credentials: [modelkey]\n" +
		"  session: {}\n  supervise: {}\n"
	// deep goes inside the egress rules of the base harness (eight spaces),
	// the rest before the session line: four spaces land under permissions,
	// two at the top of the spec.
	if deep != "" {
		doc = strings.Replace(doc, "- {host: api.example, ports: [443]}\n",
			"- {host: api.example, ports: [443]}\n"+deep+"\n", 1)
	}
	for _, e := range extras {
		doc = strings.Replace(doc, "  session: {}\n", e+"\n  session: {}\n", 1)
	}
	return doc
}

// agentDoc is one supervised harness naming supervisor as its supervisor.
func agentDoc(name, supervisor string) string {
	return "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: " + name + "}\nspec:\n" +
		"  runtime: claude-code\n  prompt: do the thing\n" +
		"  model: {name: m, endpoint: 'https://api.example'}\n" +
		"  supervisor: " + supervisor + "\n"
}

// parseDoc reports what Parse says about a document, keeping the shape the
// tests below read: only the refusal matters.
func parseDoc(t *testing.T, doc string) error {
	t.Helper()
	_, err := Parse([]byte(doc))
	return err
}

// TestSuperviseDefaults: opting in is enough to get a bounded supervisor,
// approving stays off until a person turns it on, and a zero left in the file
// means the same as leaving the line out.
func TestSuperviseDefaults(t *testing.T) {
	doc := strings.Replace(supervisorDoc(""), "  supervise: {}\n",
		"  supervise: {maxStarts: 0, approve: {maxPerDay: 0}}\n", 1)
	h, err := Parse([]byte(doc))
	if err != nil {
		t.Fatalf("a plain supervisor was refused: %v", err)
	}
	if h.Spec.Supervise == nil {
		t.Fatal("supervise: {} did not give a supervise section")
	}
	if h.Spec.Supervise.MaxStarts != DefaultSuperviseStarts {
		t.Errorf("MaxStarts = %d, want the default %d", h.Spec.Supervise.MaxStarts, DefaultSuperviseStarts)
	}
	if h.Spec.Supervise.Approve.Enabled {
		t.Error("approve is on by default; a supervisor must not decide gates until someone says so")
	}
	if h.Spec.Supervise.Approve.MaxPerDay != DefaultSuperviseApprovals {
		t.Errorf("MaxPerDay = %d, want the default %d", h.Spec.Supervise.Approve.MaxPerDay, DefaultSuperviseApprovals)
	}
}

// TestSuperviseNeedsSession: a supervisor that ends after one turn cannot
// watch anything, so the opt-in needs a live session.
func TestSuperviseNeedsSession(t *testing.T) {
	doc := strings.Replace(supervisorDoc(""), "  session: {}\n", "", 1)
	err := parseDoc(t, doc)
	if err == nil {
		t.Fatal("a supervisor without a session was accepted")
	}
	if !strings.Contains(err.Error(), "session") {
		t.Errorf("the refusal does not say what is missing:\n%s", err)
	}
	if strings.Contains(err.Error(), "yaml:") {
		t.Errorf("the refusal speaks the library's words:\n%s", err)
	}
}

// TestSuperviseLockdown: what a supervisor may not have, because everything
// it reads is untrusted - its agents read it and wrote it.
func TestSuperviseLockdown(t *testing.T) {
	cases := []struct {
		name  string
		extra string
		deep  string
		say   string
	}{
		{
			name:  "a secret of its own",
			extra: "    secrets:\n      - {name: keys, env: KEYS}",
			say:   "secret",
		},
		{
			name:  "an MCP server",
			extra: "  mcp:\n    servers:\n      - {name: tools, url: 'https://mcp.example'}",
			say:   "MCP",
		},
		{
			name:  "an A2A agent",
			extra: "  a2a:\n    agents:\n      - {name: peer, url: 'https://peer.example'}",
			say:   "A2A",
		},
		{
			name:  "a tool installed",
			extra: "    tools:\n      install: [curl]",
			say:   "tool",
		},
		{
			name:  "subagents",
			extra: "    subagents: {max: 2}",
			say:   "subagent",
		},
		{
			name: "egress beyond its model",
			deep: "        - {host: other.example, ports: [443]}",
			say:  "egress",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := parseDoc(t, supervisorDoc(tc.deep, tc.extra))
			if err == nil {
				t.Fatalf("a supervisor was accepted with %s:\n%s", tc.name, supervisorDoc(tc.deep, tc.extra))
			}
			first, _, _ := strings.Cut(err.Error(), "\n")
			if !strings.Contains(strings.ToLower(first), strings.ToLower(tc.say)) {
				t.Errorf("the refusal does not name %s:\n%s", tc.say, first)
			}
			if strings.Contains(first, "yaml:") {
				t.Errorf("the refusal speaks the library's words:\n%s", first)
			}
		})
	}
}

// The one local-network exception (ADR-0023): a supervisor may open the
// private network exactly when its only egress is the host and port of its
// own model - for most users the model lives on their own network. The
// proxy still checks every resolved address per connection; the flag only
// lets an allowlisted name resolve to a private address, and the lockdown
// leaves no other name to abuse it. Anything wider is refused.
func TestSupervisePrivateNetwork(t *testing.T) {
	t.Run("the model's own host on the local network", func(t *testing.T) {
		if err := parseDoc(t, supervisorDoc("      allowPrivateNetworks: true")); err != nil {
			t.Fatalf("a supervisor reaching only its model was refused:\n%v", err)
		}
	})
	t.Run("with a second host", func(t *testing.T) {
		err := parseDoc(t, supervisorDoc("        - {host: other.example, ports: [443]}\n      allowPrivateNetworks: true"))
		if err == nil || !strings.Contains(err.Error(), "egress") {
			t.Fatalf("private network with a second host: %v", err)
		}
	})
	t.Run("with a wildcard", func(t *testing.T) {
		err := parseDoc(t, supervisorDoc("        - {host: '*.example', ports: [443]}\n      allowPrivateNetworks: true"))
		if err == nil || !strings.Contains(err.Error(), "wildcard") {
			t.Fatalf("private network with a wildcard: %v", err)
		}
	})
	t.Run("with no egress at all", func(t *testing.T) {
		doc := strings.Replace(supervisorDoc(""), "      egress:\n        - {host: api.example, ports: [443]}\n",
			"      allowPrivateNetworks: true\n", 1)
		err := parseDoc(t, doc)
		if err == nil || !strings.Contains(err.Error(), "local network") {
			t.Fatalf("private network with nothing to reach: %v", err)
		}
	})
}

// TestSuperviseLockdownCredential: the model's own credential is allowed and
// a second one is not. This is its own test because the case has to replace
// the base line rather than add another credentials key - adding one makes the
// document a duplicate key, which is refused for the wrong reason and leaves
// the rule itself untested.
func TestSuperviseLockdownCredential(t *testing.T) {
	doc := strings.Replace(supervisorDoc(""), "credentials: [modelkey]", "credentials: [modelkey, github]", 1)
	err := parseDoc(t, doc)
	if err == nil {
		t.Fatalf("a supervisor with a second credential was accepted:\n%s", doc)
	}
	first, _, _ := strings.Cut(err.Error(), "\n")
	if !strings.Contains(first, "credential") {
		t.Errorf("the refusal does not name the credential rule:\n%s", first)
	}
	// A credential with nothing of its own to compare against: the model has
	// none, so none is allowed.
	bare := strings.Replace(strings.Replace(supervisorDoc(""), ", credential: modelkey", "", 1),
		"credentials: [modelkey]", "credentials: [github]", 1)
	if err := parseDoc(t, bare); err == nil {
		t.Error("a supervisor with a credential and no model credential was accepted")
	}
}

// TestSuperviseLockdownKeepsWhatItAllows: the model's own credential and its
// own host are not a widening, so they stay allowed - otherwise the rule
// would refuse the supervisor it describes.
func TestSuperviseLockdownKeepsWhatItAllows(t *testing.T) {
	if err := parseDoc(t, supervisorDoc("")); err != nil {
		t.Fatalf("the plain supervisor was refused: %v", err)
	}
	doc := strings.Replace(strings.Replace(supervisorDoc(""), ", credential: modelkey", "", 1),
		"credentials: [modelkey]", "credentials: []", 1)
	if err := parseDoc(t, doc); err != nil {
		t.Fatalf("a supervisor with no credential was refused: %v", err)
	}
}

// TestSuperviseBounds: the two numbers are bounded and the bound is named, so
// a person can fix the file. Zero is not a number out of range - it is the
// field left out, and it takes the default.
func TestSuperviseBounds(t *testing.T) {
	cases := []struct{ doc, say string }{
		{"  supervise: {maxStarts: 51}", "50"},
		{"  supervise: {approve: {enabled: true, maxPerDay: 501}}", "500"},
	}
	for _, tc := range cases {
		doc := strings.Replace(supervisorDoc(""), "  supervise: {}\n", tc.doc+"\n", 1)
		err := parseDoc(t, doc)
		if err == nil {
			t.Errorf("%s was accepted", tc.doc)
			continue
		}
		if !strings.Contains(err.Error(), tc.say) {
			t.Errorf("%s: the refusal does not say %s:\n%s", tc.doc, tc.say, err)
		}
	}
}

// TestSupervisorNameOnAnAgent: the agent side names one supervisor, and the
// name has to be a harness name.
func TestSupervisorNameOnAnAgent(t *testing.T) {
	h, err := Parse([]byte(agentDoc("worker", "boss")))
	if err != nil {
		t.Fatalf("an agent naming its supervisor was refused: %v", err)
	}
	if h.Spec.Supervisor != "boss" {
		t.Errorf("Supervisor = %q, want boss", h.Spec.Supervisor)
	}
	_, err = Parse([]byte(agentDoc("worker", "Boss One")))
	if err == nil {
		t.Fatal("a supervisor name that is not a harness name was accepted")
	}
	if !strings.Contains(err.Error(), "supervisor") {
		t.Errorf("the refusal does not name the setting:\n%s", err)
	}
}

// bundleOf joins harness documents the way a person writes them: one file,
// documents separated by ---.
func bundleOf(docs ...string) []byte {
	return []byte(strings.Join(docs, "\n---\n"))
}

func bundleNames(list []*Harness) string {
	parts := make([]string, 0, len(list))
	for _, h := range list {
		parts = append(parts, h.Metadata.Name)
	}
	return strings.Join(parts, ",")
}

// TestParseBundleAcceptsItsAgents: the first document is the supervisor and
// the rest are the agents it is in charge of.
func TestParseBundleAcceptsItsAgents(t *testing.T) {
	b, agents, err := ParseBundle(bundleOf(supervisorDoc(""), agentDoc("worker", "boss"), agentDoc("other", "boss")))
	if err != nil {
		t.Fatalf("a good bundle was refused: %v", err)
	}
	if b.Metadata.Name != "boss" {
		t.Errorf("the first document is %q, want the supervisor boss", b.Metadata.Name)
	}
	if bundleNames(agents) != "worker,other" {
		t.Errorf("the agents are %q, want worker,other", bundleNames(agents))
	}
}

// TestParseBundleWithNoAgents: a supervisor with nothing to watch still runs,
// and says so - the empty catalog is a state, not an error.
func TestParseBundleWithNoAgents(t *testing.T) {
	_, agents, err := ParseBundle(bundleOf(supervisorDoc("")))
	if err != nil {
		t.Fatalf("a supervisor on its own was refused: %v", err)
	}
	if len(agents) != 0 {
		t.Errorf("agents = %q, want none", bundleNames(agents))
	}
}

// TestParseBundleNeedsTheSupervisorFirst: the file has to say who is in
// charge, and a file that starts with an agent is not a bundle.
func TestParseBundleNeedsTheSupervisorFirst(t *testing.T) {
	_, _, err := ParseBundle(bundleOf(agentDoc("worker", "boss"), supervisorDoc("")))
	if err == nil {
		t.Fatal("a bundle whose first document is not a supervisor was accepted")
	}
	if !strings.Contains(err.Error(), "supervisor") {
		t.Errorf("the refusal does not say what is wrong with the first document:\n%s", err)
	}
}

// TestParseBundleRefusesAnAgentThatNamesAnother: a harness smuggled into a
// bundle that belongs to someone else must not travel with it.
func TestParseBundleRefusesAnAgentThatNamesAnother(t *testing.T) {
	_, _, err := ParseBundle(bundleOf(supervisorDoc(""), agentDoc("worker", "someone-else")))
	if err == nil {
		t.Fatal("an agent naming another supervisor was accepted")
	}
	if !strings.Contains(err.Error(), "someone-else") {
		t.Errorf("the refusal does not name the supervisor it was given:\n%s", err)
	}
}

// TestParseBundleRefusesAnAgentWithoutASupervisor: an agent that names nobody
// is not part of this bundle.
func TestParseBundleRefusesAnAgentWithoutASupervisor(t *testing.T) {
	plain := strings.Replace(agentDoc("worker", "boss"), "  supervisor: boss\n", "", 1)
	_, _, err := ParseBundle(bundleOf(supervisorDoc(""), plain))
	if err == nil {
		t.Fatal("an agent naming no supervisor was accepted")
	}
	if !strings.Contains(err.Error(), "supervisor") {
		t.Errorf("the refusal does not name the setting:\n%s", err)
	}
}

// TestParseBundleRefusesDuplicateNames: two documents cannot be the same
// agent, and an agent cannot be its own supervisor.
func TestParseBundleRefusesDuplicateNames(t *testing.T) {
	cases := map[string][]string{
		"the same agent twice": {supervisorDoc(""), agentDoc("worker", "boss"), agentDoc("worker", "boss")},
		"an agent called boss": {supervisorDoc(""), agentDoc("boss", "boss")},
	}
	for name, docs := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := ParseBundle(bundleOf(docs...))
			if err == nil {
				t.Fatal("a bundle with two of one name was accepted")
			}
			if !strings.Contains(err.Error(), "twice") && !strings.Contains(err.Error(), "same name") {
				t.Errorf("the refusal does not say the name is given twice:\n%s", err)
			}
		})
	}
}

// TestParseBundleRefusesTooManyAgents: a bundle is read by a person before it
// runs, so it has a size it has to fit.
func TestParseBundleRefusesTooManyAgents(t *testing.T) {
	docs := []string{supervisorDoc("")}
	for i := range MaxBundleAgents + 1 {
		docs = append(docs, agentDoc("worker-"+strconv.Itoa(i), "boss"))
	}
	_, _, err := ParseBundle(bundleOf(docs...))
	if err == nil {
		t.Fatalf("%d agents were accepted", MaxBundleAgents+1)
	}
	if !strings.Contains(err.Error(), strconv.Itoa(MaxBundleAgents)) {
		t.Errorf("the refusal does not say the limit:\n%s", err)
	}
}

// TestParseBundleKeepsTheSizeLimit: the whole bundle is one document for the
// size limit, so a bundle cannot be 32 files of the largest allowed size.
func TestParseBundleKeepsTheSizeLimit(t *testing.T) {
	big := supervisorDoc("") + strings.Repeat("# padding to make this document large\n", 40000)
	_, _, err := ParseBundle([]byte(big))
	if err == nil {
		t.Fatal("a bundle over the size limit was accepted")
	}
	if !strings.Contains(err.Error(), "big") && !strings.Contains(err.Error(), "size") {
		t.Errorf("the refusal does not say the bundle is too big:\n%s", err)
	}
}

// FuzzParseBundle walks the multi-document reader: what may not reach the
// runner is a catalog that was half read, a name given twice, or an agent
// that belongs to another supervisor.
func FuzzParseBundle(f *testing.F) {
	f.Add(bundleOf(supervisorDoc(""), agentDoc("worker", "boss")))
	f.Add(bundleOf(supervisorDoc("")))
	f.Add(bundleOf(agentDoc("worker", "boss"), supervisorDoc("")))
	f.Add(bundleOf(supervisorDoc(""), agentDoc("worker", "someone-else")))
	f.Add(bundleOf(supervisorDoc(""), agentDoc("worker", "boss"), agentDoc("worker", "boss")))
	f.Add(bundleOf(supervisorDoc(""), agentDoc("worker", "boss"), supervisorDoc("")))
	f.Add([]byte("a: &a [*a, *a]\n---\nspec: hello\n"))
	f.Add([]byte("apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: b}\nspec:\n  runtime: c\n  prompt: p\n  session: {}\n  supervise: {maxStarts: 3}\n---\n\x80\x80\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		sup, agents, err := ParseBundle(data)
		if err != nil {
			return
		}
		if len(data) > MaxDocumentBytes {
			t.Fatalf("a bundle over the size limit was accepted")
		}
		if sup == nil || sup.Spec.Supervise == nil {
			t.Fatalf("a bundle without a supervisor first was accepted")
		}
		if len(agents) > MaxBundleAgents {
			t.Fatalf("%d agents accepted, the most is %d", len(agents), MaxBundleAgents)
		}
		seen := map[string]bool{sup.Metadata.Name: true}
		for _, a := range agents {
			if a.Spec.Supervisor != sup.Metadata.Name {
				t.Fatalf("agent %q names %q, not the supervisor", a.Metadata.Name, a.Spec.Supervisor)
			}
			if a.Spec.Supervise != nil {
				t.Fatalf("agent %q is a supervisor itself", a.Metadata.Name)
			}
			if seen[a.Metadata.Name] {
				t.Fatalf("the name %q is given twice", a.Metadata.Name)
			}
			seen[a.Metadata.Name] = true
		}
	})
}

// TestSuperviseEgressIsExactlyTheModel: "only the model host" has to mean the
// host and the port, or the lockdown is a suggestion. A wildcard one level
// above the model host opens every name under it, and a rule naming the model
// host on another port opens whatever else answers there.
func TestSuperviseEgressIsExactlyTheModel(t *testing.T) {
	cases := []struct {
		name string
		rule string
		say  string
	}{
		{"a wildcard above the model host", "        - {host: '*.example', ports: [443]}", "wildcard"},
		{"another port on the model host", "        - {host: api.example, ports: [22]}", "443"},
		{"the model port and one more", "        - {host: api.example, ports: [443, 22]}", "22"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := parseDoc(t, supervisorDoc(tc.rule))
			if err == nil {
				t.Fatalf("a supervisor was accepted with %s:\n%s", tc.name, supervisorDoc(tc.rule))
			}
			if !strings.Contains(err.Error(), tc.say) {
				t.Errorf("the refusal does not say %s:\n%s", tc.say, err)
			}
		})
	}
}

// TestSuperviseEgressComparesTheHostNameNotItsSpelling: an endpoint written
// with capitals or a trailing dot names the same host the egress rule has to
// be written as, and a refusal that echoes the raw spelling tells a person to
// write something that will never match.
// TestSuperviseEgressAllowsThePlainRule: a rule naming only the model host
// takes the secure port the defaults give it, which is the port the model is
// reached on - the lockdown has to allow the file a person writes without
// thinking about it.
func TestSuperviseEgressAllowsThePlainRule(t *testing.T) {
	if err := parseDoc(t, supervisorDoc("        - {host: api.example}")); err != nil {
		t.Errorf("a rule naming only the model host was refused:\n%v", err)
	}
}

func TestSuperviseEgressComparesTheHostNameNotItsSpelling(t *testing.T) {
	doc := strings.Replace(supervisorDoc(""), "endpoint: 'https://api.example'", "endpoint: 'https://API.Example.'", 1)
	if err := parseDoc(t, doc); err != nil {
		t.Errorf("a supervisor whose endpoint differs only in spelling was refused:\n%v", err)
	}
}

// TestSupervisorCannotBeSupervised: a supervisor that names a supervisor is
// either a chain nobody asked for or an agent approving its own gates, and
// "who is in charge of this one" stops being one question.
func TestSupervisorCannotBeSupervised(t *testing.T) {
	for _, name := range []string{"someone-else", "boss"} {
		t.Run(name, func(t *testing.T) {
			doc := strings.Replace(supervisorDoc(""), "  supervise: {}\n",
				"  supervisor: "+name+"\n  supervise: {}\n", 1)
			err := parseDoc(t, doc)
			if err == nil {
				t.Fatalf("a supervisor naming %q as its supervisor was accepted", name)
			}
			if !strings.Contains(err.Error(), "supervisor") {
				t.Errorf("the refusal does not name the setting:\n%s", err)
			}
		})
	}
}

// TestParseBundleNamesTheSettingInALaterDocument: a multi-document file is
// still a file a person has to fix, so the sentence from #53 has to name the
// setting there too, not just point at a line.
func TestParseBundleNamesTheSettingInALaterDocument(t *testing.T) {
	bad := "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: third}\nspec:\n" +
		"  runtime: claude-code\n  prompt: work\n  pretendField: 3\n"
	_, _, err := ParseBundle(bundleOf(supervisorDoc(""), agentDoc("worker", "boss"), bad))
	if err == nil {
		t.Fatal("a bundle with an unknown setting in its third document was accepted")
	}
	text := err.Error()
	if !strings.Contains(text, "pretendField") {
		t.Errorf("the refusal does not name the setting:\n%s", text)
	}
	if strings.Contains(text, "at the top level") {
		t.Errorf("the refusal says the wrong place for a setting under spec:\n%s", text)
	}
	if !strings.Contains(text, "spec") {
		t.Errorf("the refusal does not name the setting it is under:\n%s", text)
	}
}
