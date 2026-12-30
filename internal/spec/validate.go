package spec

import (
	"errors"
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/first-it-consulting/harness-control-center/internal/cron"
)

var (
	nameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	// mcpEnvKeyRe is an MCP server's env key: an upper-case name, as every
	// env name in a harness is.
	mcpEnvKeyRe  = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,63}$`)
	labelRe      = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	imageRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,127}(:[A-Za-z0-9._-]{1,128})?$`)
	packageRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9._+-]{0,127}(@[A-Za-z0-9._-]{1,64})?$`)
	actionRe     = regexp.MustCompile(`^[a-z0-9_-]+(\.[a-z0-9_-]+)*(\.\*)?$`)
	mcpToolRe    = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	privateNames = []string{".localhost", ".local", ".internal", ".lan", ".home.arpa", ".corp", ".fritz.box"}
)

// FieldError reports a problem with one field, addressed by its YAML path.
type FieldError struct {
	Path string
	Msg  string
	// Detail keeps what a library said, for anyone reporting a bug. It is
	// shown under the plain sentence, never instead of it.
	Detail string
}

func (e *FieldError) Error() string {
	if e.Detail == "" {
		return e.Path + ": " + e.Msg
	}
	return e.Path + ": " + e.Msg + "\n        (" + e.Detail + ")"
}

// Validate checks every invariant of a defaulted harness and returns all
// problems at once (joined), so users can fix them in a single pass.
func (h *Harness) Validate() error {
	var errs []error
	add := func(path, format string, args ...any) {
		errs = append(errs, &FieldError{Path: path, Msg: fmt.Sprintf(format, args...)})
	}

	if h.APIVersion != APIVersion {
		add("apiVersion", "must be %q, got %q", APIVersion, h.APIVersion)
	}
	if h.Kind != Kind {
		add("kind", "must be %q, got %q", Kind, h.Kind)
	}
	if !nameRe.MatchString(h.Metadata.Name) {
		add("metadata.name", "must be 1-63 lowercase letters, digits or '-', starting and ending with a letter or digit")
	}

	s := &h.Spec
	if !nameRe.MatchString(s.Runtime) {
		add("spec.runtime", "must name an agent runtime, e.g. \"claude-code\"")
	}
	if strings.TrimSpace(s.Prompt) == "" {
		add("spec.prompt", "must not be empty")
	} else if len(s.Prompt) > MaxPromptBytes {
		add("spec.prompt", "must be at most %d bytes", MaxPromptBytes)
	}
	validateTarget(s.Target, add)
	validateTrigger(&s.Trigger, add)
	validateSession(s, add)
	validateSupervisor(s, add)
	validateSupervise(s, add)
	validateSandbox(&s.Sandbox, add)
	validateBase(&s.Sandbox, add)
	// An agent runtime needs an image that carries it. The base image
	// carries no agent: a VM that boots into one finds nobody home and
	// the run ends without the agent it asked for (hcc-uw16). The
	// defaults give runtime claude-code the claude-code image; this
	// refuses the combination when it is written down instead.
	if s.Runtime == RuntimeClaudeCode && s.Sandbox.Image == DefaultImage {
		add("spec.sandbox.image", "runtime claude-code needs an image that carries an agent, and the base image carries none: name one (e.g. \"claude-code\")")
	}
	validatePermissions(&s.Permissions, add)
	if s.Model != nil {
		validateModel(s.Model, &s.Permissions, add)
	}
	validateBudget(&s.Budget, add)
	validateEnv(s.Env, s.Permissions.Secrets, add)
	validateMCP(&s.MCP, &s.Permissions, s.Approvals.RequireFor, add)
	validateA2A(&s.A2A, &s.Permissions, add)
	for i, a := range s.Approvals.RequireFor {
		if !actionRe.MatchString(a) {
			add(fmt.Sprintf("spec.approvals.requireFor[%d]", i), "invalid action %q (expected e.g. \"git.push\" or \"git.*\")", a)
		}
	}
	return errors.Join(errs...)
}

type addFunc func(path, format string, args ...any)

// validateTarget accepts the three shapes a target wears: "local" (any
// local runner), "local:<runner>" (one named local runner) and
// "server:<name>" (one ssh runner). The name is the same shape a runner
// name wears, so a target can never carry a path or a shell word.
func validateTarget(t string, add addFunc) {
	if t == "local" {
		return
	}
	kind, name, ok := strings.Cut(t, ":")
	if !ok || (kind != "server" && kind != "local") || !nameRe.MatchString(name) {
		add("spec.target", "must be \"local\", \"local:<runner>\" or \"server:<name>\", got %q", t)
	}
}

func validateTrigger(t *Trigger, add addFunc) {
	if t.Schedule != "" && t.Loop != nil {
		add("spec.trigger", "schedule and loop are mutually exclusive")
	}
	if t.Schedule != "" {
		if _, err := cron.Parse(t.Schedule); err != nil {
			add("spec.trigger.schedule", "must be a 5-field cron expression in UTC, e.g. \"0 2 * * *\": %v", err)
		}
	}
	if t.Loop != nil {
		if t.Loop.MaxIterations < 1 || t.Loop.MaxIterations > MaxLoopIteration {
			add("spec.trigger.loop.maxIterations", "must be between 1 and %d", MaxLoopIteration)
		}
		if t.Loop.Interval.Duration < 0 || t.Loop.Interval.Duration > MaxLoopInterval {
			add("spec.trigger.loop.interval", "must be between 0 and %s", MaxLoopInterval)
		}
	}
}

// validateSession checks a live-session opt-in (ADR-0022). A session only
// exists for a claude-code harness with a model to talk through: the runner
// relays messages to that model conversation, and a loop run has no turn to
// wait after.
func validateSession(s *Spec, add addFunc) {
	if s.Session == nil {
		return
	}
	d := s.Session.IdleTimeout.Duration
	if d < MinSessionIdle || d > MaxSessionIdle {
		add("spec.session.idleTimeout", "must be between 1m and 24h")
	}
	if s.Trigger.Loop != nil {
		add("spec.session", "a live session cannot be combined with trigger.loop: a loop run has no turn to wait after")
	}
	if s.Runtime != RuntimeClaudeCode {
		add("spec.session", "a live session needs runtime claude-code, got %q", s.Runtime)
	}
	if s.Model == nil {
		add("spec.session", "a live session needs a model: messages go to the model conversation")
	}
}

func validateSandbox(sb *Sandbox, add addFunc) {
	// ".." is rejected because providers may map image names to paths.
	if !imageRe.MatchString(sb.Image) || strings.Contains(sb.Image, "..") {
		add("spec.sandbox.image", "invalid image reference %q", sb.Image)
	}
	checkRange(add, "spec.sandbox.cpus", sb.CPUs, 1, MaxCPUs)
	checkRange(add, "spec.sandbox.memoryMiB", sb.MemoryMiB, 128, MaxMemoryMiB)
	checkRange(add, "spec.sandbox.diskMiB", sb.DiskMiB, 256, MaxDiskMiB)
	if sb.Timeout.Duration <= 0 || sb.Timeout.Duration > MaxTimeout {
		add("spec.sandbox.timeout", "must be greater than 0 and at most %s", MaxTimeout)
	}
}

func validatePermissions(p *Permissions, add addFunc) {
	if len(p.Network.Egress) > MaxEgressRules {
		add("spec.permissions.network.egress", "at most %d rules allowed", MaxEgressRules)
	}
	for i, r := range p.Network.Egress {
		path := fmt.Sprintf("spec.permissions.network.egress[%d]", i)
		if err := ValidateEgressHost(r.Host, p.Network.AllowPrivateNetworks); err != nil {
			add(path+".host", "%v", err)
		}
		for j, port := range r.Ports {
			checkRange(add, fmt.Sprintf("%s.ports[%d]", path, j), port, 1, 65535)
		}
	}
	checkUnique(add, "spec.permissions.credentials", p.Credentials, nameRe, "a credential name")
	checkUnique(add, "spec.permissions.tools.install", p.Tools.Install, packageRe, "a package name, optionally with @version")
	validateSecrets(p.Secrets, add)
	checkRange(add, "spec.permissions.subagents.max", p.Subagents.Max, 0, MaxSubagents)
}

var (
	envNameRe     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	secretPathRe  = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+){0,7}$`)
	reservedEnvRe = regexp.MustCompile(`(?i)^(PATH|HOME|USER|LOGNAME|SHELL|TERM|PWD|IFS|ENV|BASH_ENV|PROMPT_COMMAND|NODE_OPTIONS|PYTHONSTARTUP|PYTHONPATH|NO_PROXY|[A-Z]*_PROXY|LD_.*|DYLD_.*|ANTHROPIC_.*|CLAUDE_.*|HCC_.*|MAX_THINKING_TOKENS|DISABLE_.*)$`)
	// Files the shell or the agent runtime read as instructions.
	reservedFileRe = regexp.MustCompile(`^(\.claude(/.*)?|\.claude\.json|\.(bash|zsh)rc|\.profile|\.bash_(profile|login|logout)|\.ssh/(rc|environment|authorized_keys))$`)
)

// CheckEnvName reports whether name may be given to an agent as a
// variable (spec.env, permissions.secrets[].env).
func CheckEnvName(name string) error {
	switch {
	case !envNameRe.MatchString(name):
		return fmt.Errorf("%q is not a variable name (letters, digits and _, not starting with a digit)", name)
	case reservedEnvRe.MatchString(name):
		return fmt.Errorf("%s is used by the sandbox or the agent runtime; choose another name", name)
	}
	return nil
}

// validateEnv checks the agent's variables: names as for secrets (not
// the sandbox's or runtime's own), short single values, and none a
// secret already sets.
func validateEnv(env map[string]string, secrets []Secret, add addFunc) {
	if len(env) > MaxEnv {
		add("spec.env", "at most %d variables", MaxEnv)
	}
	for name, value := range env {
		path := "spec.env." + name
		switch {
		case !envNameRe.MatchString(name):
			add("spec.env", "%q is not a variable name", name)
		case reservedEnvRe.MatchString(name):
			add(path, "%s is used by the sandbox or the agent runtime; choose another name", name)
		case slices.ContainsFunc(secrets, func(s Secret) bool { return strings.EqualFold(s.Env, name) }):
			add(path, "a secret sets %s already", name)
		}
		if len(value) > MaxEnvValueBytes || strings.ContainsAny(value, "\x00") {
			add(path, "must be text of at most %d bytes", MaxEnvValueBytes)
		}
	}
}

// validateSecrets checks the secrets handed to the agent: names of the
// store, each given once, as a variable the runtime does not use, or as a
// plain file below the agent's home.
func validateSecrets(secrets []Secret, add addFunc) {
	if len(secrets) > MaxSecrets {
		add("spec.permissions.secrets", "at most %d secrets", MaxSecrets)
	}
	targets := map[string]bool{}
	for i, s := range secrets {
		path := fmt.Sprintf("spec.permissions.secrets[%d]", i)
		if !nameRe.MatchString(s.Name) {
			add(path+".name", "must name a secret (lowercase letters, digits or '-')")
		}
		switch {
		case (s.Env == "") == (s.File == ""):
			add(path, "give it as exactly one of env (a variable) or file")
		case s.Env != "":
			if !envNameRe.MatchString(s.Env) {
				add(path+".env", "%q is not a variable name", s.Env)
			} else if reservedEnvRe.MatchString(s.Env) {
				add(path+".env", "%s is used by the sandbox or the agent runtime; choose another name", s.Env)
			}
		default:
			parts := strings.Split(s.File, "/")
			if !secretPathRe.MatchString(s.File) || slices.Contains(parts, "..") || slices.Contains(parts, ".") {
				add(path+".file", "%q must be a plain path below the agent's home, e.g. .kube/config", s.File)
			} else if reservedFileRe.MatchString(s.File) {
				add(path+".file", "%s is read by the shell or the agent runtime as instructions; choose another file", s.File)
			}
		}
		target := "env:" + strings.ToUpper(s.Env)
		if s.File != "" {
			target = "file:" + s.File
		}
		if targets[target] {
			add(path, "another secret is given there already")
		}
		targets[target] = true
	}
}

var (
	modelNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$`)
	urlPathRe   = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)*/?$`)
)

// ValidateModel checks m as spec.model is checked in a harness that
// grants its credential and, with allowPrivate, private networks: for
// models kept outside a harness (the Control Center's model catalog).
func ValidateModel(m *Model, allowPrivate bool) error {
	var errs []error
	add := func(path, format string, args ...any) {
		errs = append(errs, &FieldError{Path: path, Msg: fmt.Sprintf(format, args...)})
	}
	p := &Permissions{Network: Network{AllowPrivateNetworks: allowPrivate}}
	if m.Credential != "" {
		if !nameRe.MatchString(m.Credential) {
			add("spec.model.credential", "invalid credential name %q", m.Credential)
		}
		p.Credentials = []string{m.Credential}
	}
	validateModel(m, p, add)
	return errors.Join(errs...)
}

func validateModel(m *Model, p *Permissions, add addFunc) {
	if !modelNameRe.MatchString(m.Name) {
		add("spec.model.name", "invalid model name %q", m.Name)
	}
	u, err := url.Parse(m.Endpoint)
	switch {
	case err != nil:
		add("spec.model.endpoint", "invalid URL: %v", err)
		return
	case u.Scheme != "https" && u.Scheme != "http":
		add("spec.model.endpoint", "must be an http:// or https:// URL")
	case u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "":
		add("spec.model.endpoint", "must not contain credentials, a query or a fragment")
	case !urlPathRe.MatchString(u.EscapedPath()):
		add("spec.model.endpoint", "invalid path %q", u.Path)
	}
	if err := ValidateEgressHost(NormalizeHost(u.Hostname()), p.Network.AllowPrivateNetworks); err != nil {
		add("spec.model.endpoint", "%v", err)
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			add("spec.model.endpoint", "invalid port %q", port)
		}
	}
	if m.Credential != "" && !slices.Contains(p.Credentials, m.Credential) {
		add("spec.model.credential", "%q is not in permissions.credentials", m.Credential)
	}
	if w := m.ContextWindow; w != 0 && (w < MinContextWindow || w > MaxContextWindow) {
		add("spec.model.contextWindow", "must be between %d and %d tokens", MinContextWindow, MaxContextWindow)
	}
	if m.SmallModel != "" && !modelNameRe.MatchString(m.SmallModel) {
		add("spec.model.smallModel", "invalid model name %q", m.SmallModel)
	}
	if m.Effort != "" && !slices.Contains(EffortLevels, m.Effort) {
		add("spec.model.effort", "must be one of %s", strings.Join(EffortLevels, ", "))
	}
	if n := m.MaxOutputTokens; n != 0 && (n < MinOutputTokens || n > MaxOutputTokens) {
		add("spec.model.maxOutputTokens", "must be between %d and %d tokens", MinOutputTokens, MaxOutputTokens)
	}
	if n := m.ThinkingTokens; n != 0 && (n < MinThinkingTokens || n > MaxThinkingTokens) {
		add("spec.model.thinkingTokens", "must be between %d and %d tokens", MinThinkingTokens, MaxThinkingTokens)
	}
	// Thinking counts toward an answer's output.
	if m.ThinkingTokens != 0 && m.MaxOutputTokens != 0 && m.ThinkingTokens >= m.MaxOutputTokens {
		add("spec.model.thinkingTokens", "must be less than maxOutputTokens (%d)", m.MaxOutputTokens)
	}
}

func validateMCP(m *MCP, p *Permissions, approvals []string, add addFunc) {
	if len(m.Servers) > MaxMCPServers {
		add("spec.mcp.servers", "at most %d servers", MaxMCPServers)
	}
	seen := map[string]bool{}
	for i, s := range m.Servers {
		path := fmt.Sprintf("spec.mcp.servers[%d]", i)
		if !nameRe.MatchString(s.Name) {
			add(path+".name", "must be 1-63 lowercase letters, digits or '-'")
		} else if seen[s.Name] {
			add(path+".name", "%q is listed twice", s.Name)
		}
		seen[s.Name] = true
		switch s.Type {
		case "", "stdio", "http", "sse":
		default:
			add(path+".type", "must be \"stdio\", \"http\" or \"sse\", got %q", s.Type)
		}
		set := 0
		for _, one := range []string{s.URL, s.Plugin, s.Command} {
			if one != "" {
				set++
			}
		}
		// Without a written type the standard format decides: exactly one
		// of url, plugin or command.
		if s.Type == "" && set != 1 {
			add(path, "exactly one of url, plugin or command")
		}
		switch s.Transport() {
		case "http", "sse":
			switch {
			case s.URL == "":
				add(path+".url", "a %s server needs its url", s.Transport())
			case s.Plugin != "" || s.Command != "":
				add(path, "exactly one of url, plugin or command")
			default:
				validateRemoteURL(path+".url", s.URL, p, add)
			}
			if s.Credential != "" && !nameRe.MatchString(s.Credential) {
				add(path+".credential", "must be 1-63 lowercase letters, digits or '-'")
			}
			// SSE cannot be filtered: the relay sees the whole toolset, so
			// a tool list or a gate naming it would promise a filter that
			// does not run.
			if s.Type == "sse" {
				if len(s.Tools) > 0 {
					add(path+".tools", "SSE cannot be filtered: drop the tool list or use streamable HTTP")
				}
				for _, a := range approvals {
					if a == "mcp."+s.Name || strings.HasPrefix(a, "mcp."+s.Name+".") {
						add("spec.approvals", "SSE cannot be filtered: drop the tool list or use streamable HTTP")
					}
				}
			}
		case "stdio":
			if s.Type == "stdio" && s.URL != "" {
				add(path+".url", "a stdio server takes command and args, not url")
			}
			if s.Type == "stdio" && s.Plugin != "" {
				add(path+".plugin", "a stdio server takes command and args, not plugin")
			}
			if s.Command == "" {
				add(path+".command", "a stdio server needs its command")
			}
			if s.Credential != "" {
				add(path+".credential", "credential is for remote servers; a stdio server gets secrets in env")
			}
			validateMCPStdio(path, s, add)
		case "plugin":
			if s.URL != "" || s.Command != "" {
				add(path, "exactly one of url, plugin or command")
			}
			if !nameRe.MatchString(s.Plugin) {
				add(path+".plugin", "invalid plugin name %q", s.Plugin)
			}
		}
		validateMCPTools(path+".tools", s.Name, s.Tools, add)
	}
}

// ValidateMCPServer checks one server definition the way a harness's
// spec.mcp.servers entry is checked, with no harness around it: the
// Control Center's catalogue saves its entries this way. The checks that
// need a harness are relaxed here - a private host passes, because whether
// it may be reached is the resolving harness's decision, checked when the
// reference is resolved.
func ValidateMCPServer(s MCPServer) error {
	var errs []error
	validateMCP(&MCP{Servers: []MCPServer{s}}, &Permissions{Network: Network{AllowPrivateNetworks: true}}, nil,
		func(path, format string, args ...any) {
			errs = append(errs, &FieldError{Path: path, Msg: fmt.Sprintf(format, args...)})
		})
	return errors.Join(errs...)
}

// validateMCPStdio checks a stdio server's own fields: the arguments that
// may not choose a registry, the bounds of args, the line breaks the command
// and the args may not hold (an inline server runs as a plugin, whose
// command items may not), env, egress and cwd, and where the server runs.
func validateMCPStdio(path string, s MCPServer, add addFunc) {
	if strings.ContainsAny(s.Command, "\x00\n\r") {
		add(path+".command", "must be 1-1024 characters, without line breaks")
	}
	if len(s.Args) > MaxMCPArgs {
		add(path+".args", "at most %d arguments", MaxMCPArgs)
	}
	for i, a := range s.Args {
		p := fmt.Sprintf("%s.args[%d]", path, i)
		switch {
		case len(a) > MaxMCPArgBytes:
			add(p, "an argument is at most %d bytes", MaxMCPArgBytes)
		case a == "" || strings.ContainsAny(a, "\x00\n\r"):
			add(p, "must be 1-1024 characters, without line breaks")
		case a == "--registry" || strings.HasPrefix(a, "--registry=") ||
			a == "--index-url" || strings.HasPrefix(a, "--index-url=") ||
			a == "--extra-index-url" || strings.HasPrefix(a, "--extra-index-url="):
			add(p, "may not choose a package registry")
		}
	}
	if len(s.Env) > MaxMCPEnv {
		add(path+".env", "at most %d environment variables", MaxMCPEnv)
	}
	keys := make([]string, 0, len(s.Env))
	for k := range s.Env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if !mcpEnvKeyRe.MatchString(k) {
			add(path+".env", "env keys are upper-case names like GITHUB_TOKEN, got %q", k)
		}
	}
	if len(s.Egress) > MaxMCPEgress {
		add(path+".egress", "at most %d egress hosts", MaxMCPEgress)
	}
	for i, h := range s.Egress {
		if err := ValidateEgressHost(NormalizeHost(h), false); err != nil {
			add(fmt.Sprintf("%s.egress[%d]", path, i), "%v", err)
		}
	}
	if s.Cwd != "" && (strings.HasPrefix(s.Cwd, "/") || slices.Contains(strings.Split(s.Cwd, "/"), "..")) {
		add(path+".cwd", "cwd must be relative and without '..'")
	}
	switch s.Run {
	case "", "own-sandbox":
	case "agent-sandbox":
		add(path+".run", "runs in the agent's sandbox: not available yet")
	default:
		add(path+".run", "must be \"own-sandbox\" or \"agent-sandbox\", got %q", s.Run)
	}
}

// validateMCPTools checks a server's tool allowlist: 1..MaxMCPTools
// names, each of [A-Za-z0-9_.-] (up to 64), none equal to another after
// lower-casing (calls are compared case-insensitively, so "Send" and
// "send" would be one tool written twice). An empty list means the agent
// may call nothing: such a server is asked for nothing, so the name is
// refused and the person told to leave it out.
func validateMCPTools(path, server string, tools []string, add addFunc) {
	// An omitted field leaves tools nil; "tools: []" decodes to a
	// non-nil empty slice. Only the written empty list is the error.
	if tools == nil {
		return
	}
	if len(tools) == 0 || (len(tools) == 1 && strings.TrimSpace(tools[0]) == "") {
		add(path, "an empty list of tools allows nothing: leave the MCP server %s out instead", server)
		return
	}
	if len(tools) > MaxMCPTools {
		add(path, "at most %d tools per server", MaxMCPTools)
	}
	seen := make(map[string]bool, len(tools))
	for i, t := range tools {
		p := fmt.Sprintf("%s[%d]", path, i)
		switch {
		case !mcpToolRe.MatchString(t):
			add(p, "%q is not a tool name (1-64 letters, digits, '_', '.' or '-')", t)
		case seen[strings.ToLower(t)]:
			add(p, "duplicate %q", t)
		}
		seen[strings.ToLower(t)] = true
	}
}

func validateA2A(a *A2A, p *Permissions, add addFunc) {
	if len(a.Agents) > MaxA2AAgents {
		add("spec.a2a.agents", "at most %d agents", MaxA2AAgents)
	}
	seen := map[string]bool{}
	for i, ag := range a.Agents {
		path := fmt.Sprintf("spec.a2a.agents[%d]", i)
		if !nameRe.MatchString(ag.Name) {
			add(path+".name", "must be 1-63 lowercase letters, digits or '-'")
		} else if seen[ag.Name] {
			add(path+".name", "%q is listed twice", ag.Name)
		}
		seen[ag.Name] = true
		validateRemoteURL(path+".url", ag.URL, p, add)
	}
}

// validateRemoteURL checks an https endpoint of a remote server.
//
// A token in the URL path cannot be told from a legal path segment, so no
// check can refuse one: the rule is that a token lives in a credential
// (the broker adds it as a header) or in an env reference, and a URL
// carries only the endpoint. The import that reads a pasted block refuses
// the shapes it can recognise - userinfo, a query or a fragment, a query
// parameter whose name looks like a credential's - and no error echoes
// what it refused, so a refused URL never becomes a logged token.
func validateRemoteURL(path, raw string, p *Permissions, add addFunc) {
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		add(path, "invalid URL: %v", err)
		return
	case u.Scheme != "https":
		add(path, "must be an https:// URL")
	case u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "":
		add(path, "must not contain credentials, a query or a fragment")
	case !urlPathRe.MatchString(u.EscapedPath()):
		add(path, "invalid path %q", u.Path)
	}
	if err := ValidateEgressHost(NormalizeHost(u.Hostname()), p.Network.AllowPrivateNetworks); err != nil {
		add(path, "%v", err)
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			add(path, "invalid port %q", port)
		}
	}
}

func validateBudget(b *Budget, add addFunc) {
	if math.IsNaN(b.MaxCostUSD) || b.MaxCostUSD <= 0 || b.MaxCostUSD > MaxCostUSD {
		add("spec.budget.maxCostUSD", "must be greater than 0 and at most %.0f", MaxCostUSD)
	}
	if b.MaxTokens <= 0 || b.MaxTokens > MaxTokens {
		add("spec.budget.maxTokens", "must be greater than 0 and at most %d", MaxTokens)
	}
	// Zero is no limit and stays one; anything else is a limit and is
	// refused outside 1..MaxTurns rather than clamped into one.
	if n := b.MaxTurns; n != 0 && (n < 1 || n > MaxTurns) {
		add("spec.budget.maxTurns", "must be 0 (no limit) or between 1 and %d", MaxTurns)
	}
}

func checkRange(add addFunc, path string, v, lo, hi int) {
	if v < lo || v > hi {
		add(path, "must be between %d and %d, got %d", lo, hi, v)
	}
}

func checkUnique(add addFunc, path string, items []string, re *regexp.Regexp, what string) {
	seen := make(map[string]bool, len(items))
	for i, it := range items {
		p := fmt.Sprintf("%s[%d]", path, i)
		switch {
		case !re.MatchString(it):
			add(p, "%q is not %s", it, what)
		case seen[it]:
			add(p, "duplicate %q", it)
		}
		seen[it] = true
	}
}

// NormalizeHost lowercases a host name and strips one trailing dot, so
// "GitLab.com." and "gitlab.com" are treated as the same host.
func NormalizeHost(h string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
}

// ValidateEgressHost checks that host is a fully qualified DNS name, or a
// single leading wildcard over at least two labels ("*.example.com").
// IP literals are always rejected: rules are names so they can be
// reviewed, and the egress proxy re-checks the resolved addresses.
// Names that are internal by convention are rejected unless
// allowPrivate is set.
func ValidateEgressHost(host string, allowPrivate bool) error {
	if host != NormalizeHost(host) {
		return fmt.Errorf("host %q must be lowercase without a trailing dot", host)
	}
	if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return fmt.Errorf("IP addresses are not allowed, use a host name")
	}
	name, wildcard := strings.CutPrefix(host, "*.")
	if err := ValidateHostName(name); err != nil {
		if wildcard && !strings.Contains(name, ".") {
			return fmt.Errorf("wildcard %q is too broad, use e.g. \"*.example.com\"", host)
		}
		return err
	}
	if !allowPrivate && isPrivateName(name) {
		return fmt.Errorf("host %q looks internal; set network.allowPrivateNetworks to allow it", host)
	}
	return nil
}

// ValidateHostName checks that name is a normalized, fully qualified DNS
// name made only of valid labels: no wildcards, no IP literals, and none
// of the characters ('/', '#', '@', ':', NUL ...) that URL or socket
// parsers might interpret differently from the policy engine.
func ValidateHostName(name string) error {
	if _, err := netip.ParseAddr(strings.Trim(name, "[]")); err == nil {
		return fmt.Errorf("host %q is an IP address, not a name", name)
	}
	if len(name) == 0 || len(name) > 253 {
		return fmt.Errorf("host %q has an invalid length", name)
	}
	labels := strings.Split(name, ".")
	if len(labels) < 2 {
		return fmt.Errorf("host %q must be a fully qualified name", name)
	}
	for _, l := range labels {
		if !labelRe.MatchString(l) {
			return fmt.Errorf("host %q contains an invalid label %q", name, l)
		}
	}
	return nil
}

// ValidName reports whether s is a valid name (metadata.name rules).
func ValidName(s string) bool { return nameRe.MatchString(s) }

// ValidPackage reports whether pkg is a well-formed package reference
// ("name" or "name@version"), using the same rules as the spec.
func ValidPackage(pkg string) bool {
	return packageRe.MatchString(pkg)
}

// IsPrivateName reports whether name is internal by convention (a home
// or company network's name, such as "nas.lan" or "localhost").
func IsPrivateName(name string) bool { return isPrivateName(name) }

func isPrivateName(name string) bool {
	if name == "localhost" {
		return true
	}
	for _, suffix := range privateNames {
		if strings.HasSuffix("."+name, suffix) {
			return true
		}
	}
	return false
}

// validateSupervisor checks the one name an agent gives to the harness that
// watches it. A wrong name here means a person believes someone is keeping
// watch over an agent that nobody is watching, so it is checked as strictly
// as a harness name.
func validateSupervisor(s *Spec, add addFunc) {
	if s.Supervisor == "" {
		return
	}
	if !nameRe.MatchString(s.Supervisor) {
		add("spec.supervisor", "%q is not a harness name. Use the letters, numbers and dashes a name is made of.", s.Supervisor)
	}
}

// validateSupervise checks a harness that says it will watch other agents
// (ADR-0023). Two rules hold it: it has to stay reachable, so it must be a
// live session; and it reads text its agents read and wrote, so everything
// that could carry that text out - a secret, a credential, a tool, another
// host than its model's - is refused here rather than left to the prompt.
// The local network is allowed only around the model's exact host and port,
// which is where most people's model server lives. Each refusal says what
// was taken away and why, in the sentence a person reads.
func validateSupervise(s *Spec, add addFunc) {
	su := s.Supervise
	if su == nil {
		return
	}
	if s.Session == nil {
		add("spec.supervise", "a supervisor has to be a live session as well, so add spec.session. Without one the job ends after its first turn and there is nothing left to watch.")
	}
	if s.Supervisor != "" {
		add("spec.supervisor", "a supervisor cannot be supervised itself (here by %q). Two of them naming each other, or one naming itself, turns \"who decides for this agent\" into a question with no answer - and a supervisor that approves for itself is the one thing this is not for.",
			s.Supervisor)
	}
	if su.MaxStarts < MinSuperviseStarts || su.MaxStarts > MaxSuperviseStarts {
		add("spec.supervise.maxStarts", "must be a whole number of runs from %d to %d, and %d is not.",
			MinSuperviseStarts, MaxSuperviseStarts, su.MaxStarts)
	}
	if su.Approve.MaxPerDay < MinSuperviseApprovals || su.Approve.MaxPerDay > MaxSuperviseApprovals {
		add("spec.supervise.approve.maxPerDay", "must be a whole number of decisions from %d to %d, and %d is not.",
			MinSuperviseApprovals, MaxSuperviseApprovals, su.Approve.MaxPerDay)
	}

	// Everything below is the lockdown: what a reader of untrusted text may
	// not be handed.
	why := "a supervisor reads what its agents read and wrote, so anything it can send out could go with text it only repeated"
	if len(s.Permissions.Secrets) > 0 {
		add("spec.permissions.secrets", "a supervisor cannot be given secrets: %s.", why)
	}
	if len(s.Permissions.Tools.Install) > 0 {
		add("spec.permissions.tools.install", "a supervisor cannot have tools installed: %s.", why)
	}
	if s.Permissions.Subagents.Max > 0 {
		add("spec.permissions.subagents", "a supervisor cannot spawn subagents: %s.", why)
	}
	if len(s.MCP.Servers) > 0 {
		add("spec.mcp", "a supervisor cannot use MCP servers: %s.", why)
	}
	if len(s.A2A.Agents) > 0 {
		add("spec.a2a", "a supervisor cannot talk to A2A agents: %s.", why)
	}
	// The local network is allowed only in the one shape the egress checks
	// below already pin down: every rule is the model's own host and port.
	// The flag lets an allowlisted name resolve to a private address and
	// nothing else, so with only the model named it opens exactly the
	// model server - which is where most people's model lives.
	if s.Permissions.Network.AllowPrivateNetworks && len(s.Permissions.Network.Egress) == 0 {
		add("spec.permissions.network.allowPrivateNetworks", "a supervisor that reaches no host cannot open the local network: the box would promise a way out that nothing uses. Name the host of its model under egress instead, or leave the box off.")
	}
	// The model's own credential and its own host and port are not a
	// widening: they are how the supervisor thinks at all. Everything else
	// on that machine, and every name under the domain it lives in, is.
	mHost, mPort := "", 0
	if s.Model != nil {
		_, h, port := s.Model.EndpointHostPort()
		mHost, mPort = NormalizeHost(h), port
	}
	allowed := ""
	if s.Model != nil {
		allowed = s.Model.Credential
	}
	for _, c := range s.Permissions.Credentials {
		if c != allowed {
			add("spec.permissions.credentials", "a supervisor may only be given the credential of its own model%s: %s.",
				named(allowed), why)
			break
		}
	}
	for _, r := range s.Permissions.Network.Egress {
		if strings.HasPrefix(r.Host, "*.") {
			add("spec.permissions.network.egress", "a supervisor cannot use a wildcard host (%s): %s. It may only reach the host of its own model (%s), named exactly.",
				r.Host, why, mHost)
			break
		}
		if mHost == "" || NormalizeHost(r.Host) != mHost {
			add("spec.permissions.network.egress", "a supervisor may only reach the host of its own model%s: %s.",
				named(mHost), why)
			break
		}
		if len(r.Ports) != 1 || r.Ports[0] != mPort {
			add("spec.permissions.network.egress", "a supervisor may only reach the host of its own model (%s) on the port its model is reached on (%d), and this rule names %s. Another port there opens whatever else answers on that machine: %s.",
				mHost, mPort, portList(r.Ports), why)
			break
		}
	}
}

// named puts a value in a sentence, or says there was none to name.
func named(v string) string {
	if v == "" {
		return ""
	}
	return " (" + v + ")"
}

// portList puts the ports of one rule in a sentence.
func portList(ports []int) string {
	parts := make([]string, 0, len(ports))
	for _, p := range ports {
		parts = append(parts, strconv.Itoa(p))
	}
	return strings.Join(parts, ", ")
}

// validateBase checks the distribution a sandbox asks for. The set is fixed:
// a base is a whole image to build, verify and keep current, not a string.
func validateBase(sb *Sandbox, add addFunc) {
	const path = "spec.sandbox.base"
	switch {
	case sb.Base == "":
	case slices.Contains(plannedBases, sb.Base):
		add(path, "%s is planned but not available yet; use one of %s", sb.Base, strings.Join(Bases, ", "))
	case !slices.Contains(Bases, sb.Base):
		add(path, "must be one of %s", strings.Join(Bases, ", "))
	case sb.Base == BaseAlpine:
	case sb.Image == DefaultImage:
		add(path, "the base image carries no agent and exists on %s only", BaseAlpine)
	default:
		if _, b := SplitImage(sb.Image); b != BaseAlpine {
			add(path, "the image %q names its base already; leave one of the two out", sb.Image)
		}
	}
}
