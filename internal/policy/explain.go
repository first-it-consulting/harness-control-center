package policy

import (
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// Risk is a coarse, explainable rating shown to the user before a
// harness starts. It is a UX aid, not a security boundary.
type Risk int

// Risk levels, from least to most dangerous.
const (
	RiskSafe Risk = iota
	RiskLow
	RiskMedium
	RiskHigh
)

func (r Risk) String() string {
	switch r {
	case RiskSafe:
		return "safe"
	case RiskLow:
		return "low"
	case RiskMedium:
		return "medium"
	default:
		return "high"
	}
}

// Risk rates the harness's permissions by explicit rules; the highest
// matching tier wins and every rule that matched says itself in the
// reasons, so the rating is never a bare word (ADR-0028):
//
//	safe    nothing scored: only its model, no other grant at all
//	low     named hosts besides the model, credentials, subagents,
//	        a schedule or loop
//	medium  wildcard hosts, the private network when the model does not
//	        sit on it, an unencrypted model on a public host, controls
//	        other agents
//	high    secrets in the sandbox, wildcard hosts together with
//	        credentials, decides approvals for other agents
//
// A reason may also be said without scoring: some things are worth telling
// the person deciding whether to start a harness even though they add no
// risk of their own. Those are marked where they are added. The model's
// own plumbing - reaching the model, the credential that talks to it, the
// private network the model sits on - is said, not scored: it is why the
// harness exists, and scoring it rated every harness with a model medium
// or high no matter how little else it could do.
func (e *Engine) Risk() (Risk, []string) {
	p := e.h.Spec.Permissions
	risk := RiskSafe
	var why []string
	// rate adds a reason and lifts the rating to at least tier.
	rate := func(tier Risk, reason string) {
		if tier > risk {
			risk = tier
		}
		why = append(why, reason)
	}
	// say adds a reason without lifting the rating.
	say := func(reason string) { why = append(why, reason) }

	// The model's own endpoint, to tell the model's plumbing apart from
	// every other grant.
	modelHost, modelPort, modelScheme := "", 0, ""
	if m := e.h.Spec.Model; m != nil {
		modelScheme, modelHost, modelPort = m.EndpointHostPort()
	}
	// The model counts as sitting on the person's own network when its
	// name says so or when the person declared it so (the connection's
	// `local`, copied in when the harness took the model). The declaration
	// reaches these words and nothing else: the allowlist and the proxy's
	// resolved-IP check never read it (ADR-0028).
	modelPrivate := modelHost != "" && (isPrivateHost(modelHost) || (e.h.Spec.Model != nil && e.h.Spec.Model.Local))
	// A rule is the model's own when it names the model's host and either
	// only the model's port or no port list at all: the model's machine and
	// nothing else.
	isModelRule := func(r spec.EgressRule) bool {
		return r.Host == modelHost && (len(r.Ports) == 0 || (len(r.Ports) == 1 && r.Ports[0] == modelPort))
	}
	wildcard, named, modelRules, privateNamed := 0, 0, 0, false
	for _, r := range p.Network.Egress {
		switch {
		case r.Host == "*" || strings.HasPrefix(r.Host, "*."):
			wildcard++
		case isModelRule(r):
			modelRules++
		default:
			named++
			if isPrivateHost(r.Host) {
				privateNamed = true
			}
		}
	}
	if wildcard > 0 {
		rate(RiskMedium, "can reach the internet")
		rate(RiskMedium, "uses wildcard hosts")
	}
	if named > 0 {
		if named == 1 {
			rate(RiskLow, "can connect to 1 named host")
		} else {
			rate(RiskLow, fmt.Sprintf("can connect to %d named hosts", named))
		}
	}
	// The model's own credential is said, not scored: without it the model
	// cannot answer. Any other credential is a grant of its own.
	credsModelOnly := false
	if m := e.h.Spec.Model; m != nil && m.Credential != "" && len(p.Credentials) > 0 {
		credsModelOnly = true
		for _, c := range p.Credentials {
			if c != m.Credential {
				credsModelOnly = false
				break
			}
		}
	}
	if len(p.Credentials) > 0 {
		if credsModelOnly {
			say("acts with its model's own credential")
		} else {
			rate(RiskLow, "can act with your credentials")
			if wildcard > 0 {
				// The exfiltration path: roam, and act as the person.
				rate(RiskHigh, "can reach the internet with your credentials")
			}
		}
	}
	if len(p.Secrets) > 0 {
		rate(RiskHigh, "can read secrets itself (and could send them where it may connect)")
	}
	if p.Subagents.Max > 0 {
		rate(RiskLow, "can start subagents")
	}
	if p.Network.AllowPrivateNetworks {
		// The flag lifts the proxy's resolved-IP check, not the allowlist:
		// the names still limit what may be reached, but any of them - a
		// named private host, or a public or wildcard name whose DNS
		// answers a private address - may land on the person's network
		// once the flag is set. The grant scores when anything but the
		// model is private; the model's own network is said below, once,
		// whatever the scheme, so the two lines never repeat each other.
		if privateNamed || !modelPrivate {
			rate(RiskMedium, "can reach your private network")
		}
	}
	if len(p.Tools.Install) > 0 {
		// Said, but not scored (ADR-0026, ADR-0027): the runner host reaches
		// its mirror at job time to fetch what the image's catalog does not
		// carry, and that mirror may be Alpine's community repository, which
		// is not reviewed as closely as main. Both are worth telling someone
		// deciding whether to start this. Neither is a risk the agent gains -
		// it cannot install packages itself, and every package is checked
		// before it is installed - so they add no score and cannot raise the
		// rating on their own.
		say("may make the runner fetch packages from its mirror, which may be Alpine's community repository, reviewed less closely than main")
	}
	// The model's own network is said here and only here, once: over http
	// the sentence carries the clear text with it, so the private-network
	// grant above never repeats it and the bare line stays for https. On a
	// public host the clear text scores instead: prompts, code and the
	// credential cross someone else's network in the open.
	if modelPrivate {
		if modelScheme == "http" {
			say("has its model on your own network, unencrypted (http)")
		} else {
			say("has its model on your own network")
		}
	}
	if modelScheme == "http" && !modelPrivate {
		rate(RiskMedium, "talks to its model unencrypted (http)")
	}
	if modelScheme != "" && modelRules > 0 {
		say(fmt.Sprintf("reaches its model at %s:%d", modelHost, modelPort))
	}
	if t := e.h.Spec.Trigger; t.Schedule != "" || t.Loop != nil {
		rate(RiskLow, "runs again and again without anyone watching")
	}
	// A supervisor acts on other agents, and approving for them is the
	// dangerous half: it decides by a prompt, on text it only read.
	if su := e.h.Spec.Supervise; su != nil {
		rate(RiskMedium, "controls other agents")
		if su.Approve.Enabled {
			rate(RiskHigh, "decides approvals for other agents by its prompt")
		}
	}
	// Every MCP server the agent uses says what it adds: the highest tier
	// wins over the harness's own rules and the servers' alike.
	for _, srv := range e.h.Spec.MCP.Servers {
		rateMCPServer(srv, rate, say)
	}
	return risk, why
}

// rateMCPServer rates one MCP server the agent uses and says what it adds
// (the design's risk table, section 7). A plugin server adds nothing here:
// a plugin's risk is the plugin's own - its manifest's permissions, rated
// where plugins are rated - and the server entry only names it. The
// agent-sandbox rows of the table are refused by the validator in phase 1,
// so they carry no rules yet either.
func rateMCPServer(srv spec.MCPServer, rate func(Risk, string), say func(string)) {
	switch srv.Transport() {
	case "http", "sse":
		// The remote server is reached through the agent's own network
		// access, which is already rated above: what the server adds is
		// the address and, when it acts as the person, the credential
		// the runner adds.
		host, _, _ := srv.EndpointHostPort()
		reason := fmt.Sprintf("can use the MCP server %s at %s", srv.Name, host)
		if srv.Credential != "" {
			reason += fmt.Sprintf(" with your credential %s (added by the runner; the agent never sees it)", srv.Credential)
		}
		rate(RiskLow, reason)
		if srv.Transport() == "sse" {
			// SSE cannot be filtered by the relay, so a tool list or a
			// gate would promise a filter that does not run (the spec
			// refuses both): the whole toolset is open. Worth saying; it
			// adds no score of its own.
			say("may call every tool the server offers (SSE cannot be filtered)")
		}
	case "stdio":
		rateStdioMCPServer(srv, rate, say)
	}
}

// RateMCPServer rates one server definition on its own - the tier it adds
// to a harness that uses it, and the reasons - as the Control Center's
// catalogue lists its servers. It runs the same rule the harness rating
// runs per server, so the two never disagree.
func RateMCPServer(srv spec.MCPServer) (Risk, []string) {
	risk := RiskSafe
	var why []string
	rate := func(tier Risk, reason string) {
		if tier > risk {
			risk = tier
		}
		why = append(why, reason)
	}
	say := func(reason string) { why = append(why, reason) }
	rateMCPServer(srv, rate, say)
	return risk, why
}

// rateStdioMCPServer rates a stdio server: the program the runner starts in
// a sandbox of its own, what that sandbox may reach (its allowlist plus the
// registry its launcher fetches the package from) and which secrets it
// holds. The sandbox is the server's, not the agent's: what it can do is
// what the server's own code and package do.
func rateStdioMCPServer(srv spec.MCPServer, rate func(Risk, string), _ func(string)) {
	var secrets []string
	for _, k := range sortedEnvKeys(srv.Env) {
		if v := srv.Env[k]; v.Secret != "" {
			secrets = append(secrets, v.Secret)
		}
	}
	var wildcard, named []string
	for _, h := range srv.Egress {
		if strings.HasPrefix(h, "*") {
			wildcard = append(wildcard, h)
		} else {
			named = append(named, h)
		}
	}
	pkg, hasPkg := srv.Package()
	reach := mcpReach(srv)
	if len(secrets) == 0 && len(wildcard) == 0 && len(named) == 0 && !hasPkg {
		rate(RiskSafe, fmt.Sprintf("runs the MCP server %s in a sandbox of its own, with no network", srv.Name))
		return
	}
	for _, secret := range secrets {
		if len(reach) == 0 {
			rate(RiskMedium, fmt.Sprintf("holds your secret %s; it has no network, so it cannot send it anywhere", secret))
			continue
		}
		rate(RiskMedium, fmt.Sprintf("holds your secret %s; it could send it to %s", secret, strings.Join(reach, ", ")))
	}
	for _, h := range wildcard {
		rate(RiskMedium, fmt.Sprintf("can reach %s through the MCP server %s", describeEgress(h, nil), srv.Name))
	}
	if len(named) > 0 {
		rate(RiskLow, fmt.Sprintf("can reach %s through the MCP server %s", strings.Join(named, ", "), srv.Name))
	}
	if hasPkg {
		if pkg.Pinned {
			rate(RiskLow, fmt.Sprintf("fetches %s %s from %s at every run", pkg.Name, pkg.Version, strings.Join(srv.RegistryHosts(), ", ")))
		} else {
			rate(RiskMedium, fmt.Sprintf("fetches the newest version of %s at every run (not pinned)", pkg.Name))
		}
	}
}

// mcpReach is everything a stdio server's own sandbox may reach: its
// allowlist, plus the registry its launcher fetches the package from.
func mcpReach(srv spec.MCPServer) []string {
	reach := append(slices.Clone(srv.Egress), srv.RegistryHosts()...)
	slices.Sort(reach)
	return slices.Compact(reach)
}

// sortedEnvKeys are an MCP server's env keys in order, so the reasons and
// the explanation say the same things every run.
func sortedEnvKeys(env map[string]spec.EnvValue) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// isPrivateHost says whether a host can only mean a machine on the
// person's own network: a private or loopback address literal, or a name
// in a suffix reserved for home and local networks. The suffixes are the
// parser's own list, asked through spec.IsPrivateName, so the rating and
// everything else that classifies a name never disagree about what
// "internal" means. The proxy decides for real at connection time; this
// is for the rating's words.
func isPrivateHost(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsPrivate() || ip.IsLoopback()
	}
	return spec.IsPrivateName(strings.ToLower(host))
}

// HarnessDisplayName is a harness's name as a person reads it: the runtime
// key ("claude-code") becomes the product name ("Claude Code"). An unknown
// runtime is shown as it is, never guessed.
func HarnessDisplayName(name string) string {
	if name == spec.RuntimeClaudeCode {
		return "Claude Code"
	}
	return name
}

// Explain describes in plain language what the harness can do. It is
// shown to the user before every start and must stay understandable
// for someone who has never read the spec.
func (e *Engine) Explain() []string {
	s := e.h.Spec
	p := s.Permissions
	lines := []string{
		fmt.Sprintf("Runs the %s agent on %s, in the %s.", s.Runtime, describeTarget(s.Target), describeImage(s.Sandbox)),
		fmt.Sprintf("Stops after %s per run, or once its model has used %s tokens (or cost $%.2f, for models the runner has a price for).",
			shortDur(s.Sandbox.Timeout.Duration), groupDigits(s.Budget.MaxTokens), s.Budget.MaxCostUSD),
	}
	// A turn limit is a cap on the agent, so it belongs with the other
	// things that end the run; no limit means no words about turns.
	if n := s.Budget.MaxTurns; n > 0 {
		turns := fmt.Sprintf("%s agent turns", groupDigits(int64(n)))
		if n == 1 {
			turns = "one agent turn"
		}
		lines = append(lines, "Stops after "+turns+", whatever it has done by then.")
	}
	lines = append(lines, fmt.Sprintf("When it finishes, it can hand back up to %s MiB of artifacts (plain files and folders only; nothing else is kept).",
		groupDigits(int64(s.Sandbox.DiskMiB))))

	if m := s.Model; m != nil {
		line := fmt.Sprintf("Uses the model %s at %s", m.Name, m.Endpoint)
		if m.Credential != "" {
			line += ", authenticated with " + m.Credential
		}
		if m.ContextWindow > 0 {
			line += ", with a context window of " + groupDigits(int64(m.ContextWindow)) + " tokens"
		}
		line += "."
		if m.SmallModel != "" && m.SmallModel != m.Name {
			line += " Quick side tasks use " + m.SmallModel + " at the same endpoint (its tokens count toward the budget; the cost limit uses " + m.Name + "'s price)."
		}
		if m.MaxOutputTokens > 0 {
			line += " Each answer is at most " + groupDigits(int64(m.MaxOutputTokens)) + " tokens long."
		}
		switch {
		case m.ThinkingTokens > 0:
			line += " It may think for up to " + groupDigits(int64(m.ThinkingTokens)) + " tokens per answer, a limit " + HarnessDisplayName(s.Runtime) + " applies (they count toward the budget)."
		default:
			line += " It may think as much as " + HarnessDisplayName(s.Runtime) + " decides (they count toward the budget)."
		}
		if m.Effort != "" {
			line += " It works at " + m.Effort + " effort: how hard it reasons per answer, which costs more the higher the level."
		}
		if scheme, _, _ := m.EndpointHostPort(); scheme == "http" {
			line += " UNENCRYPTED: prompts, code and the credential cross the network in clear text."
		}
		lines = append(lines, line)
	}

	switch {
	case s.Trigger.Schedule != "":
		lines = append(lines, fmt.Sprintf("Starts automatically on the cron schedule %q (times in UTC), without anyone watching, "+
			"until you pause or delete the schedule. A run is skipped while the previous one is still going. Every run has the limits above. "+
			"If nobody contacts its runner for a while (72 hours unless the runner is set otherwise), the schedule pauses.",
			s.Trigger.Schedule))
	case s.Trigger.Loop != nil:
		n := s.Trigger.Loop.MaxIterations
		gap := "back to back"
		if d := s.Trigger.Loop.Interval.Duration; d > 0 {
			gap = d.String() + " apart"
		}
		lines = append(lines, fmt.Sprintf("Runs up to %d times in a row (%s), without anyone watching, until the agent reports the task complete; "+
			"it stops at the first run that does not succeed. Every run has the limits above, so all runs together may use up to %s tokens (or $%.2f).",
			n, gap, groupDigits(int64(n)*s.Budget.MaxTokens), float64(n)*s.Budget.MaxCostUSD))
	default:
		lines = append(lines, "Starts only when you start it.")
	}

	if s.Session != nil {
		lines = append(lines, "Live session: people using this runner or the Control Center can send the agent messages while it runs. "+
			"After each turn it waits up to "+shortDur(s.Session.IdleTimeout.Duration)+
			" for a message, keeping its sandbox; the sandbox timeout still ends it.")
	}

	if su := s.Supervise; su != nil {
		lines = append(lines, explainSupervises(su, e.supervised)...)
	}
	if sup := e.supervisor; sup != nil {
		word := "Supervised by " + sup.Metadata.Name + ": it may read this agent's conversation, send it messages, start and stop it."
		if sup.Spec.Supervise != nil && sup.Spec.Supervise.Approve.Enabled {
			word = strings.TrimSuffix(word, ".") + ", and decide its approval requests."
		}
		lines = append(lines, word)
	}

	if len(p.Network.Egress) == 0 {
		lines = append(lines, "Has no network access at all.")
	} else {
		hosts := make([]string, 0, len(p.Network.Egress))
		for _, r := range p.Network.Egress {
			hosts = append(hosts, describeEgress(r.Host, r.Ports))
		}
		lines = append(lines, "Can connect only to: "+strings.Join(hosts, ", ")+".")
	}
	if p.Network.AllowPrivateNetworks {
		lines = append(lines, "Can reach machines on your private network.")
	}

	if len(p.Credentials) == 0 {
		lines = append(lines, "Has no credentials.")
	} else {
		lines = append(lines, fmt.Sprintf("Can act as you using: %s. The agent never sees these secrets.",
			strings.Join(p.Credentials, ", ")))
	}
	if len(s.Env) > 0 {
		names := make([]string, 0, len(s.Env))
		for n := range s.Env {
			names = append(names, n)
		}
		slices.Sort(names)
		lines = append(lines, "Sets the environment variables "+strings.Join(names, ", ")+" for the agent (not secret: their values are part of this harness).")
	}
	for _, s := range p.Secrets {
		where := "as the environment variable " + s.Env
		if s.File != "" {
			where = "in the file ~/" + s.File
		}
		reach := "It has no network, so it cannot send it anywhere."
		if len(p.Network.Egress) > 0 {
			reach = "It could send it to any host it may reach."
		}
		lines = append(lines, fmt.Sprintf("The agent can READ the secret %s (%s). %s", s.Name, where, reach))
	}

	if len(p.Tools.Install) > 0 {
		// Both sources are named because the policy cannot know which runner
		// will run this, and so cannot know whether a pick is already in the
		// image's catalog or has to be fetched (ADR-0026). The mirror's
		// repositories are named for the same reason: the policy cannot know
		// which repository carries a pick, and community is not reviewed as
		// closely as main, which is worth knowing before starting (ADR-0027).
		lines = append(lines, "Gets these tools installed before it starts: "+strings.Join(p.Tools.Install, ", ")+
			". They come from the runner's image catalog, or the runner fetches them from its pinned Alpine mirror - from its main repository, or from community, which Alpine does not review as closely - and checks them against that mirror's signed index. Either way apk inside the sandbox verifies each package's own signature before it installs it. The agent cannot install system packages itself; what it can download is limited by its network access.")
	}

	if p.Subagents.Max == 0 {
		lines = append(lines, "Cannot start other agents.")
	} else {
		helpers := fmt.Sprintf("up to %d helper agents", p.Subagents.Max)
		if p.Subagents.Max == 1 {
			helpers = "one helper agent"
		}
		lines = append(lines, "May start "+helpers+" in total (helpers of helpers included). Each runs in its own sandbox "+
			"with at most these permissions, no bigger sandbox and no more time, asks you before the same actions, "+
			"shares this budget, and stops when this agent ends.")
	}

	for _, m := range s.MCP.Servers {
		switch m.Transport() {
		case "http", "sse":
			line := fmt.Sprintf("Can use the MCP server %s at %s (through its network access above).", m.Name, m.URL)
			if m.Credential != "" {
				line += fmt.Sprintf(" It acts with your credential %s for that host (added by the runner; the agent never sees it).", m.Credential)
			}
			lines = append(lines, line)
		case "stdio":
			lines = append(lines, explainStdioMCPServer(m)...)
		default:
			lines = append(lines, fmt.Sprintf("Can use the MCP server %s: the runner's plugin %s, started for this job in a sandbox "+
				"of its own with its own permissions (see \"hcc plugins\"). It sees what the agent sends it.", m.Name, m.Plugin))
		}
		// The tool grant, said plainly: a list names what remains, its
		// absence says the server's whole toolset is open.
		if len(m.Tools) > 0 {
			lines = append(lines, e.ExplainMCPTools(m.Name))
		} else {
			lines = append(lines, "It can call every tool of the MCP server "+m.Name+".")
		}
	}

	for _, a := range s.A2A.Agents {
		lines = append(lines, fmt.Sprintf("Can talk to the A2A agent %s at %s (through its network access above). "+
			"What it sends there leaves your control; what comes back is untrusted.", a.Name, a.URL))
	}

	if len(s.Approvals.RequireFor) > 0 {
		lines = append(lines, "Asks you before: "+strings.Join(s.Approvals.RequireFor, ", ")+
			". To catch these, every connection it makes is inspected (only HTTPS works then). While it waits, the job pauses but its time limit keeps running; "+
			"if nobody decides in time (30 minutes by default), the action is refused.")
	}
	return lines
}

// explainStdioMCPServer says where a stdio server runs, what its own
// sandbox may reach and which secrets it holds: the plan the risk rating
// summarises, in the lines a person reads before starting.
func explainStdioMCPServer(m spec.MCPServer) []string {
	lines := []string{fmt.Sprintf("Runs the MCP server %s in a sandbox of its own, started for this job like a plugin: "+
		"it sees what the agent sends it, and nothing else of the agent's.", m.Name)}
	reg := m.RegistryHosts()
	reach := mcpReach(m)
	switch {
	case len(reach) == 0:
		lines = append(lines, "Its sandbox has no network: it cannot reach any host.")
	case len(reg) > 0:
		lines = append(lines, fmt.Sprintf("Its sandbox may reach only: %s - the runner fetches its package from the registry at every run.", strings.Join(reach, ", ")))
	default:
		lines = append(lines, fmt.Sprintf("Its sandbox may reach only: %s.", strings.Join(reach, ", ")))
	}
	var secrets []string
	for _, k := range sortedEnvKeys(m.Env) {
		if v := m.Env[k]; v.Secret != "" {
			secrets = append(secrets, v.Secret)
		}
	}
	if len(secrets) > 0 {
		word := "secret"
		if len(secrets) > 1 {
			word = "secrets"
		}
		lines = append(lines, fmt.Sprintf("It holds your %s %s (in its own environment; the agent never sees it).", word, strings.Join(secrets, ", ")))
	}
	return lines
}

func describeTarget(t string) string {
	if name, ok := strings.CutPrefix(t, "server:"); ok {
		return "server " + name
	}
	if name, ok := strings.CutPrefix(t, "local:"); ok {
		return "the local runner " + name
	}
	return "this computer"
}

func describeEgress(host string, ports []int) string {
	if suffix, ok := strings.CutPrefix(host, "*."); ok {
		host = "any subdomain of " + suffix
	}
	if len(ports) == 1 && ports[0] == 443 {
		return host
	}
	ps := make([]string, len(ports))
	for i, p := range ports {
		ps[i] = strconv.Itoa(p)
	}
	return host + " (ports " + strings.Join(ps, ", ") + ")"
}

// shortDur writes a duration the way a person would: 45m, 2h, 1h30m, 1m30s.
// Go's own format ("45m0s", "2h0m0s") is precise but reads like a config
// file, and these lines are meant to read like English.
func shortDur(d time.Duration) string {
	s := d.String() // 45m0s, 2h0m0s, 1h30m0s, 1m30s, 30s
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s") // 45m0s -> 45m, 2h0m0s -> 2h0m
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m") // 2h0m -> 2h
	}
	return s
}

func groupDigits(n int64) string {
	s := strconv.FormatInt(n, 10)
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// ReachHost is one address a harness lets its sandbox ask to reach, as
// written in the harness.
type ReachHost struct {
	Host  string `json:"host"`
	Ports []int  `json:"ports,omitempty"`
}

// Reach is what a harness may ask to reach, for reporting it: "hcc explain"
// and the web UI show it so a person can see what an agent may touch without
// re-reading prose. It says what the harness asked for; whether any given
// connection is allowed is still decided by CheckEgress.
type Reach struct {
	Hosts []ReachHost `json:"hosts,omitempty"`
	// Private: the harness may also reach names on your own network, which
	// is a separate grant and worth naming on its own.
	Private bool `json:"private,omitempty"`
}

// Reach reports the harness's network permissions. A harness that asks for
// no network reports nothing, which is the honest empty state.
func (e *Engine) Reach() Reach {
	net := e.h.Spec.Permissions.Network
	r := Reach{Private: net.AllowPrivateNetworks}
	for _, h := range net.Egress {
		r.Hosts = append(r.Hosts, ReachHost{Host: h.Host, Ports: slices.Clone(h.Ports)})
	}
	return r
}

// explainSupervises says what a supervisor may do to the agents it was
// started with, and what it may not. The names matter: "it can control other
// agents" is not a fact a person can weigh, "it can control gmail-triage and
// nightly-triage" is.
func explainSupervises(su *spec.Supervise, agents []*spec.Harness) []string {
	var lines []string
	if len(agents) == 0 {
		lines = append(lines, "Supervises no agents in this run: it has nothing to watch.")
	} else {
		names := make([]string, 0, len(agents))
		for _, a := range agents {
			names = append(names, a.Metadata.Name)
		}
		lines = append(lines, fmt.Sprintf("Supervises %d agents: %s.", len(agents), strings.Join(names, ", "))+
			fmt.Sprintf(" It may read their conversations, send them messages and start up to %d runs of them, "+
				"and each run starts from the harness as it was when this supervisor started, not from whatever the library holds under that name later.",
				su.MaxStarts))
	}
	if su.Approve.Enabled {
		lines = append(lines, fmt.Sprintf("It may approve or deny its agents' approval requests by the rules in its prompt, "+
			"at most %d per day; you can take this away at any time.", su.Approve.MaxPerDay))
	} else {
		lines = append(lines, "It cannot approve anything: every gate its agent reaches goes to a person.")
	}
	return lines
}

// describeImage names the image a sandbox boots, with its base where that is
// not the one everybody gets (ADR-0035).
func describeImage(sb spec.Sandbox) string {
	if name := sb.ImageName(); name != sb.Image {
		return name + " image (" + spec.BaseWords(sb.Base) + ")"
	}
	return sb.Image + " image"
}
