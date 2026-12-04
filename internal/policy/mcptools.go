package policy

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// MCP tool allowlists (spec.mcp.servers[].tools): which tools of a
// server an agent may call. The Engine is the single point where that is
// decided; the egress proxy and the runner relay ask it and never
// interpret the list themselves. A server without a list keeps today's
// behaviour: every tool it offers.

// mcpTools maps each MCP server of the harness to its allowlist (nil
// when the server lists none).
func (e *Engine) mcpTools() map[string][]string {
	out := make(map[string][]string, len(e.h.Spec.MCP.Servers))
	for _, s := range e.h.Spec.MCP.Servers {
		if len(s.Tools) > 0 {
			out[s.Name] = s.Tools
		}
	}
	return out
}

// MCPToolLimited reports whether the MCP server named server has a tool
// list: the proxy then inspects that server's traffic even without MCP
// approval gates, because refusals and tool lists must be seen to be
// enforced.
func (e *Engine) MCPToolLimited(server string) bool {
	return len(e.mcpTools()[server]) > 0
}

// AllowsMCPTool reports whether the agent may call tool on the MCP
// server named server: true when that server lists no tools (every
// tool, as before), otherwise only the listed names, compared
// case-insensitively (approval actions already lower-case tool names).
// A tool call always belongs to a server the relay or the proxy already
// matched against the harness, so a name no server of this harness has
// is denied: fail closed.
func (e *Engine) AllowsMCPTool(server, tool string) bool {
	list, limited := e.mcpTools()[server]
	for _, s := range e.h.Spec.MCP.Servers {
		if s.Name != server {
			continue
		}
		if !limited {
			return true // this server, no list: every tool
		}
		return slices.ContainsFunc(list, func(t string) bool { return strings.EqualFold(t, tool) })
	}
	return false // no such server in this harness
}

// ExplainMCPTools is the plain-language line about one server's tool
// list, for hcc explain and the UI. With no list it says so plainly
// too: "every tool it offers" is a fact about the grant.
func (e *Engine) ExplainMCPTools(server string) string {
	list := e.mcpTools()[server]
	if len(list) == 0 {
		return "It can call every tool the server offers."
	}
	return fmt.Sprintf("Can call only these tools of the MCP server %s: %s.", server, strings.Join(list, ", "))
}

// checkMCPToolGates reports approval patterns that name a tool a server
// with a list does not allow: such a call is refused by the allowlist,
// so there is nothing left for a person to approve.
func checkMCPToolGates(s *spec.Spec) error {
	var errs []error
	for _, p := range s.Approvals.RequireFor {
		parts := strings.Split(p, ".")
		if len(parts) != 3 || parts[0] != "mcp" || strings.HasSuffix(p, ".*") {
			continue
		}
		tool := parts[2]
		for _, srv := range s.MCP.Servers {
			if srv.Name != parts[1] || len(srv.Tools) == 0 {
				continue
			}
			if !slices.ContainsFunc(srv.Tools, func(t string) bool { return strings.EqualFold(t, tool) }) {
				errs = append(errs, fmt.Errorf("approval for %q cannot be enforced: %s does not allow %s, so there is nothing to approve (its tools are: %s)",
					p, srv.Name, tool, strings.Join(srv.Tools, ", ")))
			}
		}
	}
	return errors.Join(errs...)
}
