package policy

import (
	"strings"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// The servers of the tier table, each a harness of its own so the rating
// comes from the server alone. A remote URL's host must be in the
// harness's allowlist (New refuses it otherwise), which the harness rules
// name low beside the server's own reason - never above it.

const mcpRemote = `
  mcp:
    servers:
      - {name: jira, type: http, url: 'https://jira.example.com/mcp'}
  permissions:
    network: {egress: [{host: jira.example.com}]}
`

//nolint:gosec // a credential NAME in a test harness, not a credential value
const mcpRemoteCred = `
  mcp:
    servers:
      - {name: jira, type: http, url: 'https://jira.example.com/mcp', credential: jira}
  permissions:
    network: {egress: [{host: jira.example.com}]}
`

const mcpStdioPlain = `
  mcp:
    servers:
      - {name: notes, command: notes-server}
`

const mcpStdioPinned = `
  mcp:
    servers:
      - {name: gh, command: npx, args: ['-y', '@scope/server@1.2.3']}
`

const mcpStdioUnpinned = `
  mcp:
    servers:
      - {name: gh, command: npx, args: ['-y', '@scope/server']}
`

//nolint:gosec // a secret NAME in a test harness, not a secret value
const mcpStdioSecret = `
  mcp:
    servers:
      - {name: github, command: node, args: [server.js], egress: [api.github.com], env: {GITHUB_PAT: {secret: github-pat}}}
`

const mcpStdioWildcard = `
  mcp:
    servers:
      - {name: broad, command: node, args: [server.js], egress: ['*.example.com']}
`

const mcpSSE = `
  mcp:
    servers:
      - {name: events, type: sse, url: 'https://sse.example.com/events'}
  permissions:
    network: {egress: [{host: sse.example.com}]}
`

// TestMCPServerRisk pins what each kind of MCP server adds to the rating
// and to the reasons (the design's table, section 7): the highest tier
// wins over the harness's own rules and the servers' alike, and every
// rule says itself.
func TestMCPServerRisk(t *testing.T) {
	tests := []struct {
		name string
		doc  string
		want Risk
		says []string
	}{
		{"remote http, named host", base + mcpRemote, RiskLow, []string{
			"can use the MCP server jira at jira.example.com",
		}},
		{"remote with a credential", base + mcpRemoteCred, RiskLow, []string{
			"can use the MCP server jira at jira.example.com",
			"with your credential jira (added by the runner; the agent never sees it)",
		}},
		{"stdio from the image, no network", base + mcpStdioPlain, RiskSafe, []string{
			"runs the MCP server notes in a sandbox of its own, with no network",
		}},
		{"stdio pinned", base + mcpStdioPinned, RiskLow, []string{
			"fetches @scope/server 1.2.3 from registry.npmjs.org at every run",
		}},
		{"stdio unpinned", base + mcpStdioUnpinned, RiskMedium, []string{
			"fetches the newest version of @scope/server at every run (not pinned)",
		}},
		{"stdio with a secret", base + mcpStdioSecret, RiskMedium, []string{
			"holds your secret github-pat; it could send it to api.github.com",
		}},
		{"stdio with a wildcard", base + mcpStdioWildcard, RiskMedium, []string{
			"can reach any subdomain of example.com",
			"through the MCP server broad",
		}},
		{"sse", base + mcpSSE, RiskLow, []string{
			"can use the MCP server events at sse.example.com",
			"may call every tool the server offers (SSE cannot be filtered)",
		}},
		// The agent's overall tier is the highest of its own rules and
		// its servers': a named host is low, an unpinned fetch is medium.
		{"the highest tier wins", base + mcpStdioUnpinned +
			"  permissions:\n    network: {egress: [{host: gitlab.com}]}\n", RiskMedium, []string{
			"can connect to 1 named host",
			"fetches the newest version of @scope/server at every run (not pinned)",
		}},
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
			if got != RiskSafe && len(why) == 0 {
				t.Error("a rating without reasons")
			}
		})
	}
}

// TestRateMCPServerAlone pins the catalogue's per-server rating: a server
// definition rated on its own, without a harness around it, says the same
// words and adds the same tier the harness rating gives it.
func TestRateMCPServerAlone(t *testing.T) {
	tests := []struct {
		name string
		srv  spec.MCPServer
		want Risk
		says []string
	}{
		{"remote http", spec.MCPServer{Name: "jira", Type: "http", URL: "https://jira.example.com/mcp"}, RiskLow,
			[]string{"can use the MCP server jira at jira.example.com"}},
		{"remote with a credential", spec.MCPServer{Name: "jira", Type: "http", URL: "https://jira.example.com/mcp", Credential: "jira"}, RiskLow,
			[]string{"with your credential jira (added by the runner; the agent never sees it)"}},
		{"stdio from the image", spec.MCPServer{Name: "notes", Command: "notes-server"}, RiskSafe,
			[]string{"runs the MCP server notes in a sandbox of its own, with no network"}},
		{"stdio pinned", spec.MCPServer{Name: "gh", Command: "npx", Args: []string{"-y", "@scope/server@1.2.3"}}, RiskLow,
			[]string{"fetches @scope/server 1.2.3 from registry.npmjs.org at every run"}},
		{"stdio unpinned", spec.MCPServer{Name: "gh", Command: "npx", Args: []string{"-y", "@scope/server"}}, RiskMedium,
			[]string{"fetches the newest version of @scope/server at every run (not pinned)"}},
		{"stdio with a secret", spec.MCPServer{Name: "github", Command: "node", Args: []string{"server.js"},
			Egress: []string{"api.github.com"}, Env: map[string]spec.EnvValue{"GITHUB_PAT": {Secret: "github-pat"}}}, RiskMedium,
			[]string{"holds your secret github-pat; it could send it to api.github.com"}},
		{"sse", spec.MCPServer{Name: "events", Type: "sse", URL: "https://sse.example.com/events"}, RiskLow,
			[]string{"may call every tool the server offers (SSE cannot be filtered)"}},
		// A plugin server adds no tier of its own: the plugin's risk is
		// the plugin's own, rated where plugins are rated.
		{"plugin", spec.MCPServer{Name: "notes", Plugin: "notes-mcp"}, RiskSafe, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, why := RateMCPServer(tt.srv)
			if got != tt.want {
				t.Errorf("Risk = %v (%v), want %v", got, why, tt.want)
			}
			joined := strings.Join(why, " | ")
			for _, want := range tt.says {
				if !strings.Contains(joined, want) {
					t.Errorf("the rating does not say %q: %v", want, why)
				}
			}
			if got != RiskSafe && len(why) == 0 {
				t.Error("a rating without reasons")
			}
		})
	}
}

// TestExplainMCPServers pins the block hcc explain prints per server:
// where it runs, what its own sandbox may reach, which secrets it holds.
func TestExplainMCPServers(t *testing.T) {
	t.Run("stdio", func(t *testing.T) {
		joined := strings.Join(mustEngine(t, base+mcpStdioSecret).Explain(), "\n")
		for _, want := range []string{
			"Runs the MCP server github in a sandbox of its own, started for this job like a plugin",
			"Its sandbox may reach only: api.github.com.",
			"It holds your secret github-pat (in its own environment; the agent never sees it).",
			"It can call every tool of the MCP server github.",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("explain lacks %q:\n%s", want, joined)
			}
		}
	})

	t.Run("stdio pinned", func(t *testing.T) {
		joined := strings.Join(mustEngine(t, base+mcpStdioPinned).Explain(), "\n")
		if !strings.Contains(joined, "Its sandbox may reach only: registry.npmjs.org - the runner fetches its package from the registry at every run.") {
			t.Errorf("explain lacks the registry line:\n%s", joined)
		}
	})

	t.Run("stdio without network", func(t *testing.T) {
		joined := strings.Join(mustEngine(t, base+mcpStdioPlain).Explain(), "\n")
		if !strings.Contains(joined, "Its sandbox has no network: it cannot reach any host.") {
			t.Errorf("explain lacks the no-network line:\n%s", joined)
		}
	})

	t.Run("remote with a credential", func(t *testing.T) {
		joined := strings.Join(mustEngine(t, base+mcpRemoteCred).Explain(), "\n")
		for _, want := range []string{
			"Can use the MCP server jira at https://jira.example.com/mcp (through its network access above).",
			"It acts with your credential jira for that host (added by the runner; the agent never sees it).",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("explain lacks %q:\n%s", want, joined)
			}
		}
	})
}
