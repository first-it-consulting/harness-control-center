package spec

import "time"

// Defaults applied when a field is omitted. They are deliberately small:
// a newcomer who writes only a prompt gets a short, cheap, offline run.
const (
	DefaultTarget     = "local"
	DefaultImage      = "base"
	DefaultCPUs       = 1
	DefaultMemoryMiB  = 1024
	DefaultDiskMiB    = 4096
	DefaultTimeout    = 30 * time.Minute
	DefaultMaxCostUSD = 1.0
	DefaultMaxTokens  = 1_000_000
	DefaultEgressPort = 443
	// DefaultSessionIdle is how long a live session waits for a message
	// after a turn ends (ADR-0022).
	DefaultSessionIdle = 30 * time.Minute
)

// Hard ceilings. A harness exceeding them is rejected rather than clamped,
// so the user always sees exactly what will run.
const (
	MaxCPUs          = 16
	MaxMemoryMiB     = 64 * 1024
	MaxDiskMiB       = 256 * 1024
	MaxTimeout       = 24 * time.Hour
	MaxCostUSD       = 1000.0
	MaxTokens        = 1_000_000_000
	MaxTurns         = 1000
	MaxSubagents     = 16
	MaxLoopIteration = 1000
	MaxLoopInterval  = 7 * 24 * time.Hour
	MaxPromptBytes   = 256 * 1024
	MaxEgressRules   = 64
	MaxMCPServers    = 16
	// MaxMCPArgs and MaxMCPArgBytes bound a stdio server's arguments: many
	// arguments or one long one is a command line, not a config.
	MaxMCPArgs     = 64
	MaxMCPArgBytes = 1024
	// MaxMCPEnv bounds one server's environment, MaxMCPEgress its allowlist.
	MaxMCPEnv    = 64
	MaxMCPEgress = 32
	// MaxMCPTools bounds one server's tool allowlist (spec.mcp.servers[].tools).
	MaxMCPTools = 100
	// Bounds of spec.model.contextWindow, in tokens.
	MinContextWindow = 8 * 1024
	MaxContextWindow = 1_000_000
	// Bounds of spec.model.maxOutputTokens and thinkingTokens, in tokens.
	MinOutputTokens   = 1024
	MaxOutputTokens   = 256 * 1024
	MinThinkingTokens = 1024
	MaxThinkingTokens = 256 * 1024
	MaxA2AAgents      = 16
	MaxSecrets        = 32
	MaxEnv            = 64
	MaxEnvValueBytes  = 4096
	// Bounds of spec.session.idleTimeout (ADR-0022).
	// DefaultSuperviseStarts is how many runs a supervisor job may start
	// when its harness does not say.
	DefaultSuperviseStarts = 5
	// MinSuperviseStarts / MaxSuperviseStarts bound that number.
	MinSuperviseStarts = 1
	MaxSuperviseStarts = 50
	// DefaultSuperviseApprovals is how many approval decisions a supervisor
	// may make in a rolling 24 hours when approving is on.
	DefaultSuperviseApprovals = 50
	// MinSuperviseApprovals / MaxSuperviseApprovals bound that number.
	MinSuperviseApprovals = 1
	MaxSuperviseApprovals = 500

	MinSessionIdle = time.Minute
	MaxSessionIdle = 24 * time.Hour
)

// ApplyDefaults fills omitted fields in place. It never widens a
// permission: every permission default is "none".
func (h *Harness) ApplyDefaults() {
	s := &h.Spec
	for i := range s.MCP.Servers {
		if s.MCP.Servers[i].Run == "" {
			s.MCP.Servers[i].Run = "own-sandbox"
		}
	}
	if s.Target == "" {
		s.Target = DefaultTarget
	}
	if s.Sandbox.Image == "" {
		// An agent runtime needs an image that carries it: runtime
		// claude-code with no image named runs the claude-code image, not
		// the empty base one. A base VM finds no agent and the run ends
		// without one (hcc-uw16); Validate refuses the combination when
		// it is written down instead of defaulted.
		if s.Runtime == RuntimeClaudeCode {
			s.Sandbox.Image = RuntimeClaudeCode
		} else {
			s.Sandbox.Image = DefaultImage
		}
	}
	if s.Sandbox.CPUs == 0 {
		s.Sandbox.CPUs = DefaultCPUs
	}
	if s.Sandbox.MemoryMiB == 0 {
		s.Sandbox.MemoryMiB = DefaultMemoryMiB
	}
	if s.Sandbox.DiskMiB == 0 {
		s.Sandbox.DiskMiB = DefaultDiskMiB
	}
	if s.Sandbox.Timeout.Duration == 0 {
		s.Sandbox.Timeout.Duration = DefaultTimeout
	}
	if s.Budget.MaxCostUSD == 0 {
		s.Budget.MaxCostUSD = DefaultMaxCostUSD
	}
	if s.Budget.MaxTokens == 0 {
		s.Budget.MaxTokens = DefaultMaxTokens
	}
	// Only a harness that opted in gets a session; nil stays "no session".
	if s.Supervise != nil {
		if s.Supervise.MaxStarts == 0 {
			s.Supervise.MaxStarts = DefaultSuperviseStarts
		}
		if s.Supervise.Approve.MaxPerDay == 0 {
			s.Supervise.Approve.MaxPerDay = DefaultSuperviseApprovals
		}
	}
	if s.Session != nil && s.Session.IdleTimeout.Duration == 0 {
		s.Session.IdleTimeout.Duration = DefaultSessionIdle
	}
	for i := range s.Permissions.Network.Egress {
		r := &s.Permissions.Network.Egress[i]
		r.Host = NormalizeHost(r.Host)
		if len(r.Ports) == 0 {
			r.Ports = []int{DefaultEgressPort}
		}
	}
}
