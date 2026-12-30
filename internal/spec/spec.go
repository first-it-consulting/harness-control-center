// Package spec defines the Harness specification: the declarative,
// versioned description of what an agent may do, where it runs and
// within which limits.
//
// Safety principles enforced by this package:
//   - Everything is denied unless explicitly granted (no network, no
//     credentials, no subagents, no tool installs).
//   - Every harness is bounded: a timeout and a budget always apply, and
//     neither can be disabled.
//   - Parsing is strict: unknown fields are an error, so a typo in a
//     permission can never be silently ignored.
package spec

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"go.yaml.in/yaml/v4"
)

// APIVersion is the only spec version this build understands.
const APIVersion = "hcc/v1alpha1"

// Kind is the only document kind this package parses.
const Kind = "Harness"

// RuntimeClaudeCode is the agent runtime the images carry: its harnesses
// need an image with an agent in it, which the defaults give them and
// Validate protects when the image is written down.
const RuntimeClaudeCode = "claude-code"

// Harness is the top-level document.
type Harness struct {
	APIVersion string   `yaml:"apiVersion"`
	Kind       string   `yaml:"kind"`
	Metadata   Metadata `yaml:"metadata"`
	Spec       Spec     `yaml:"spec"`
}

// Metadata identifies a harness.
type Metadata struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description,omitempty"`
}

// Spec is the body of a harness.
type Spec struct {
	// Runtime selects the agent runtime plugin, e.g. "claude-code".
	Runtime string `yaml:"runtime"`
	// Prompt is the task given to the agent.
	Prompt string `yaml:"prompt"`
	// Model selects the model and the endpoint the runtime talks to; nil
	// means the runtime's default.
	Model *Model `yaml:"model,omitempty"`
	// Target is "local" (any local runner), "local:<runner>" (one named
	// local runner) or "server:<name>".
	Target      string      `yaml:"target,omitempty"`
	Trigger     Trigger     `yaml:"trigger,omitempty"`
	Sandbox     Sandbox     `yaml:"sandbox,omitempty"`
	Permissions Permissions `yaml:"permissions,omitempty"`
	Budget      Budget      `yaml:"budget,omitempty"`
	Approvals   Approvals   `yaml:"approvals,omitempty"`
	// Session makes this harness a live session (ADR-0022): people can
	// message the running agent and it waits between turns. nil, the
	// default, means the job runs unattended exactly as before.
	Session *Session `yaml:"session,omitempty"`
	// Supervisor names the harness that watches this agent (ADR-0023): it
	// may read this conversation, send messages here and start runs of this
	// harness. One name, so exactly one agent is in charge of it.
	Supervisor string `yaml:"supervisor,omitempty"`
	// Supervise makes this live session the supervisor of the harnesses
	// that name it (ADR-0023). nil, the default, means it supervises
	// nothing.
	Supervise *Supervise `yaml:"supervise,omitempty"`
	// MCP lists the MCP servers the agent may use (ADR-0014).
	MCP MCP `yaml:"mcp,omitempty"`
	// A2A lists the A2A agents the agent may talk to (ADR-0015).
	A2A A2A `yaml:"a2a,omitempty"`
	// Env sets environment variables for the agent: values that are not
	// secret (they are part of the harness, and shown in it). Secrets go
	// in permissions.secrets.
	Env map[string]string `yaml:"env,omitempty"`
}

// Supervise opts a live session into being a supervisor (ADR-0023). What it
// may do is bounded here and checked on the runner; what it decides is
// written in its own prompt, which is why its own harness is locked down.
type Supervise struct {
	// MaxStarts is how many runs of its agents one supervisor job may
	// start. It is not a rate: it is the ceiling on what one job can set in
	// motion.
	MaxStarts int `yaml:"maxStarts,omitempty"`
	// Approve lets it decide its agents' approval gates by the rules in its
	// prompt. Off by default, because it then acts on text it only read.
	Approve SuperviseApprove `yaml:"approve,omitempty"`
}

// SuperviseApprove is the approval opt-in of a supervisor.
type SuperviseApprove struct {
	// Enabled is the switch: off, the endpoints do not exist for it.
	Enabled bool `yaml:"enabled,omitempty"`
	// MaxPerDay is how many decisions it may make in a rolling 24 hours;
	// past that a decision goes to the person.
	MaxPerDay int `yaml:"maxPerDay,omitempty"`
}

// Session opts a harness into live sessions (ADR-0022).
type Session struct {
	// IdleTimeout is how long the job stays up after a finished turn
	// waiting for a message before the session ends cleanly.
	IdleTimeout Duration `yaml:"idleTimeout,omitempty"`
}

// A2A lists other agents, reached with the Agent2Agent protocol.
type A2A struct {
	Agents []A2AAgent `yaml:"agents,omitempty"`
}

// A2AAgent is a remote A2A agent: its JSON-RPC endpoint (https). Its
// host and port must be in the egress allowlist; a credential for that
// host is added by the broker.
type A2AAgent struct {
	// Name is how the agent and approval actions (a2a.<name>.send) refer
	// to it.
	Name string `yaml:"name"`
	URL  string `yaml:"url"`
}

// EndpointHostPort returns the agent's host, port and path.
func (a A2AAgent) EndpointHostPort() (host string, port int, path string) {
	return MCPServer{URL: a.URL}.EndpointHostPort()
}

// MCP lists MCP servers.
type MCP struct {
	Servers []MCPServer `yaml:"servers,omitempty"`
}

// MCPServer is one MCP server an agent may use: remote (URL) or an
// installed mcp-server plugin of the runner (Plugin).
type MCPServer struct {
	// Name is how the agent and approval actions (mcp.<name>.<tool>)
	// refer to it.
	Name string `yaml:"name" json:"name"`
	// URL is a remote server's endpoint (streamable HTTP, https). Its host
	// and port must be in the egress allowlist; a credential for that host
	// is added by the broker.
	URL string `yaml:"url,omitempty" json:"url,omitempty"`
	// Plugin is an installed mcp-server plugin, started for each job in a
	// sandbox of its own, with its own permissions.
	Plugin string `yaml:"plugin,omitempty" json:"plugin,omitempty"`
	// Tools names the tools of this server the agent may call (1..100
	// names, compared case-insensitively). Omitted: every tool the server
	// offers, as before; an empty list is a spec error.
	Tools []string `yaml:"tools,omitempty" json:"tools,omitempty"`
	// Type is the transport: "stdio", "http" or "sse". Absent, a server
	// with command is stdio and a server with url is http, as in the
	// standard format; absent with plugin it is a plugin, as before.
	Type string `yaml:"type,omitempty" json:"type,omitempty"`
	// Command and args start a stdio server: the program and its
	// arguments, as the standard format writes them.
	Command string   `yaml:"command,omitempty" json:"command,omitempty"`
	Args    []string `yaml:"args,omitempty" json:"args,omitempty"`
	// Env is the server's environment: a plain non-secret value or a
	// reference to a secret in the store. A literal token belongs in the
	// store, not here; the import that reads a pasted block moves one
	// there and writes the reference.
	Env map[string]EnvValue `yaml:"env,omitempty" json:"env,omitempty"`
	// Cwd is the working directory the server starts in, relative to its
	// own sandbox.
	Cwd string `yaml:"cwd,omitempty" json:"cwd,omitempty"`
	// Run is where a stdio server runs: "own-sandbox" (the default, a VM
	// of its own like a plugin) or "agent-sandbox" (phase 2, refused for
	// now).
	Run string `yaml:"run,omitempty" json:"run,omitempty"`
	// Egress is what the server itself may reach, by name, in its own
	// sandbox. The registry of its launcher is added to it, and said.
	Egress []string `yaml:"egress,omitempty" json:"egress,omitempty"`
	// Sandbox bounds the server's own VM, as a plugin's does.
	Sandbox *PluginSandbox `yaml:"sandbox,omitempty" json:"sandbox,omitempty"`
	// Credential names the credential the broker adds for a remote
	// server's host; it never enters any VM.
	Credential string `yaml:"credential,omitempty" json:"credential,omitempty"`
}

// EnvValue is one environment value of an MCP server: a plain non-secret
// string, or a reference to a secret in the store. The parser cannot know
// whether a plain value is a secret in disguise - only the operator can -
// so a literal is valid here; the import that reads a pasted block moves
// literals into the store and writes a reference instead.
type EnvValue struct {
	Value  string
	Secret string
}

// UnmarshalYAML implements yaml.Unmarshaler: a scalar is the plain value,
// a one-key map {secret: NAME} the reference.
func (v *EnvValue) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		return n.Decode(&v.Value)
	case yaml.MappingNode:
		if len(n.Content) != 2 || n.Content[0].Value != "secret" {
			return fmt.Errorf("env value must be a plain string or {secret: NAME}")
		}
		if err := n.Content[1].Decode(&v.Secret); err != nil {
			return err
		}
		if v.Secret == "" {
			return fmt.Errorf("env value {secret: NAME} needs a name")
		}
		return nil
	}
	return fmt.Errorf("env value must be a plain string or {secret: NAME}")
}

// UnmarshalJSON implements json.Unmarshaler for the same two shapes.
func (v *EnvValue) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		v.Value = s
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal(data, &m); err != nil || len(m) != 1 {
		return fmt.Errorf("env value must be a plain string or {\"secret\": NAME}")
	}
	name, ok := m["secret"]
	if !ok || name == "" {
		return fmt.Errorf("env value {\"secret\": NAME} needs a name")
	}
	v.Secret = name
	return nil
}

// MarshalYAML implements yaml.Marshaler: the mirror of UnmarshalYAML, so
// a server the import produced round-trips through the catalogue file.
func (v EnvValue) MarshalYAML() (any, error) {
	if v.Secret != "" {
		return map[string]string{"secret": v.Secret}, nil
	}
	return v.Value, nil
}

// MarshalJSON implements json.Marshaler for the same two shapes.
func (v EnvValue) MarshalJSON() ([]byte, error) {
	if v.Secret != "" {
		return json.Marshal(map[string]string{"secret": v.Secret})
	}
	return json.Marshal(v.Value)
}

// Transport is the server's transport: "stdio", "http", "sse" or
// "plugin". type wins when written; otherwise command means stdio, plugin
// means a plugin and url means http, as in the standard format.
func (s MCPServer) Transport() string {
	switch s.Type {
	case "stdio", "http", "sse":
		return s.Type
	}
	switch {
	case s.Command != "":
		return "stdio"
	case s.Plugin != "":
		return "plugin"
	case s.URL != "":
		return "http"
	}
	return ""
}

// EndpointHostPort returns a remote server's host and port.
func (s MCPServer) EndpointHostPort() (host string, port int, path string) {
	u, err := url.Parse(s.URL)
	if err != nil {
		return "", 0, ""
	}
	port = 443
	if p := u.Port(); p != "" {
		port, _ = strconv.Atoi(p)
	}
	path = u.EscapedPath()
	if path == "" {
		path = "/"
	}
	return NormalizeHost(u.Hostname()), port, path
}

// Model is the model an agent runtime uses.
type Model struct {
	// Name is the model's identifier at the endpoint.
	Name string `yaml:"name"`
	// Endpoint is the API base URL, e.g. https://api.anthropic.com. Its
	// host and port must be in the egress allowlist.
	Endpoint string `yaml:"endpoint"`
	// Credential names the granted credential that authenticates to the
	// endpoint (added by the egress proxy; the agent never sees it).
	Credential string `yaml:"credential,omitempty"`
	// Local says the endpoint sits in the person's own network, as the
	// connection in models.yaml declares it and the Control Center copies
	// in when a harness takes the model. It changes the rating's words and
	// nothing else: the egress allowlist and the proxy's resolved-IP check
	// never read it (ADR-0028).
	Local bool `yaml:"local,omitempty"`
	// ContextWindow is the model's context window in tokens, for a model
	// the runtime does not know (it then assumes one; Claude Code assumes
	// 200k). Zero leaves it to the runtime.
	ContextWindow int `yaml:"contextWindow,omitempty"`
	// SmallModel is the model at the same endpoint the runtime uses for
	// quick side tasks (Claude Code: summaries, titles); empty means Name.
	SmallModel string `yaml:"smallModel,omitempty"`
	// MaxOutputTokens bounds one answer of the model; zero leaves it to
	// the runtime.
	MaxOutputTokens int `yaml:"maxOutputTokens,omitempty"`
	// ThinkingTokens is the budget for the model's extended thinking per
	// answer; zero leaves it to the runtime (Claude Code: no thinking
	// unless asked). It must be below MaxOutputTokens when both are set.
	ThinkingTokens int `yaml:"thinkingTokens,omitempty"`
	// Effort is how hard the model works per answer, one of EffortLevels;
	// empty leaves it to the runtime. The set is Claude Code's own and is
	// checked here, so a level it does not know is refused before a run
	// rather than left to whatever the agent does with it.
	Effort string `yaml:"effort,omitempty"`
}

// EffortLevels are the effort levels a harness may ask for, as Claude Code
// names them.
var EffortLevels = []string{"low", "medium", "high", "xhigh", "max"}

// EndpointHostPort returns the endpoint's host and port (default 443 for
// https, 80 for http). The endpoint must have been validated.
func (m *Model) EndpointHostPort() (scheme, host string, port int) {
	u, err := url.Parse(m.Endpoint)
	if err != nil {
		return "", "", 0
	}
	port = 443
	if u.Scheme == "http" {
		port = 80
	}
	if p := u.Port(); p != "" {
		port, _ = strconv.Atoi(p)
	}
	return u.Scheme, NormalizeHost(u.Hostname()), port
}

// Trigger decides when a harness runs. With neither field set, it runs
// only when started manually.
type Trigger struct {
	// Schedule is a standard 5-field cron expression.
	Schedule string `yaml:"schedule,omitempty"`
	Loop     *Loop  `yaml:"loop,omitempty"`
}

// Loop re-runs the agent until it reports completion or a limit is hit.
type Loop struct {
	MaxIterations int      `yaml:"maxIterations"`
	Interval      Duration `yaml:"interval,omitempty"`
}

// Sandbox describes the isolated environment the agent runs in.
type Sandbox struct {
	Image string `yaml:"image,omitempty"`
	// Base is the distribution the image is built on, one of Bases; empty is
	// the default. The image booted is ImageName().
	Base      string `yaml:"base,omitempty"`
	CPUs      int    `yaml:"cpus,omitempty"`
	MemoryMiB int    `yaml:"memoryMiB,omitempty"`
	// DiskMiB bounds the files the agent can hand back (see ADR-0006).
	DiskMiB int      `yaml:"diskMiB,omitempty"`
	Timeout Duration `yaml:"timeout,omitempty"`
}

// Permissions lists everything the agent is granted beyond an empty,
// offline sandbox.
type Permissions struct {
	Network Network `yaml:"network,omitempty"`
	// Credentials are names of secrets stored in the Control Center. They
	// are injected by the egress proxy and never enter the sandbox.
	Credentials []string `yaml:"credentials,omitempty"`
	// Secrets are handed to the agent itself (ADR-0020): unlike
	// credentials, it can read them, so it could also send them to any
	// host it may reach. Each is a secret of the runner's store, given as
	// an environment variable or a file in the agent's home.
	Secrets   []Secret  `yaml:"secrets,omitempty"`
	Tools     Tools     `yaml:"tools,omitempty"`
	Subagents Subagents `yaml:"subagents,omitempty"`
}

// Secret hands one secret to the agent: as the environment variable Env,
// or as the file File (relative to the agent's home). Exactly one is set.
type Secret struct {
	Name string `yaml:"name"`
	Env  string `yaml:"env,omitempty"`
	File string `yaml:"file,omitempty"`
}

// Network controls egress. Ingress is never allowed.
type Network struct {
	Egress []EgressRule `yaml:"egress,omitempty"`
	// AllowPrivateNetworks permits internal names (e.g. "gitlab.lan") and,
	// at the proxy, private resolved addresses. Off by default because it
	// opens the user's own network to the agent.
	AllowPrivateNetworks bool `yaml:"allowPrivateNetworks,omitempty"`
}

// EgressRule allows connections to Host on the given Ports.
// Host is a DNS name or a single leading wildcard ("*.example.com").
type EgressRule struct {
	Host  string `yaml:"host"`
	Ports []int  `yaml:"ports,omitempty"`
}

// Tools lists packages the agent may install inside the sandbox.
type Tools struct {
	Install []string `yaml:"install,omitempty"`
}

// Subagents controls whether the agent may spawn children. Children always
// receive a subset of the parent's permissions and share its budget.
type Subagents struct {
	Max int `yaml:"max,omitempty"`
}

// Budget caps resource spend. It covers the whole subagent tree.
type Budget struct {
	MaxCostUSD float64 `yaml:"maxCostUSD,omitempty"`
	MaxTokens  int64   `yaml:"maxTokens,omitempty"`
	// MaxTurns caps how many agent turns one job may take. It caps the
	// agent, not the model, so it sits with the other caps; zero leaves
	// the agent unlimited, as it is today.
	MaxTurns int `yaml:"maxTurns,omitempty"`
}

// Approvals lists actions that pause the agent until a human approves.
type Approvals struct {
	RequireFor []string `yaml:"requireFor,omitempty"`
}

// Duration is a time.Duration that (un)marshals as a Go duration string
// such as "30m" or "2h".
type Duration struct {
	time.Duration
}
