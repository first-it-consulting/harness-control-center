package spec

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const mcpDoc = `
apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: m}
spec:
  runtime: claude-code
  prompt: p
  mcp:
    servers:
      - {name: docs, url: "https://mcp.example.com/v1/mcp"}
      - {name: notes, plugin: notes-mcp}
  permissions:
    network:
      egress: [{host: mcp.example.com}]
`

func TestMCPServers(t *testing.T) {
	h, err := Parse([]byte(mcpDoc))
	if err != nil {
		t.Fatal(err)
	}
	host, port, path := h.Spec.MCP.Servers[0].EndpointHostPort()
	if host != "mcp.example.com" || port != 443 || path != "/v1/mcp" {
		t.Errorf("endpoint = %s %d %s", host, port, path)
	}
	for name, tt := range map[string]struct{ old, new, want string }{
		"both":       {"plugin: notes-mcp", "plugin: notes-mcp, url: \"https://x.example.com\"", "exactly one"},
		"neither":    {", plugin: notes-mcp", "", "exactly one"},
		"http":       {"https://mcp.example.com", "http://mcp.example.com", "https://"},
		"userinfo":   {"https://mcp.example.com", "https://u:p@mcp.example.com", "credentials"},
		"query":      {"/v1/mcp\"", "/v1/mcp?k=v\"", "query"},
		"ip":         {"https://mcp.example.com", "https://10.0.0.1", "url"},
		"dup":        {"name: notes", "name: docs", "listed twice"},
		"bad name":   {"name: notes", "name: Notes", "name"},
		"bad plugin": {"plugin: notes-mcp", "plugin: ../x", "plugin"},
	} {
		_, err := Parse([]byte(strings.Replace(mcpDoc, tt.old, tt.new, 1)))
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want %q", name, err, tt.want)
		}
	}
}

func TestMCPServerTools(t *testing.T) {
	ok := strings.Replace(mcpDoc, "{name: docs, url:", "{name: docs, tools: [search_threads, get_thread, Send_Message], url:", 1)
	h, err := Parse([]byte(ok))
	if err != nil {
		t.Fatal(err)
	}
	if got := h.Spec.MCP.Servers[0].Tools; len(got) != 3 || got[2] != "Send_Message" {
		t.Errorf("tools = %v", got)
	}
	// An omitted list stays nil: every tool, as before.
	if h.Spec.MCP.Servers[1].Tools != nil {
		t.Errorf("server without tools = %v, want nil", h.Spec.MCP.Servers[1].Tools)
	}
	for name, list := range map[string]string{
		"empty":    "[]",
		"blank":    "[\"\"]",
		"bad name": "[send_message, \"send message\"]",
		"too long": "[\"" + strings.Repeat("x", 65) + "\"]",
		"dup":      "[send_message, Send_Message]",
		"too many": "[" + strings.TrimSuffix(strings.Repeat("t, ", MaxMCPTools+1), ", ") + "]",
	} {
		doc := strings.Replace(mcpDoc, "{name: docs, url:", "{name: docs, tools: "+list+", url:", 1)
		_, err := Parse([]byte(doc))
		want := "tools"
		if name == "empty" || name == "blank" {
			want = "leave the MCP server docs out instead"
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
}

func TestA2AAgents(t *testing.T) {
	doc := `
apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: a}
spec:
  runtime: claude-code
  prompt: p
  a2a:
    agents: [{name: reviewer, url: "https://agents.example.com/a2a"}]
  permissions:
    network:
      egress: [{host: agents.example.com}]
`
	h, err := Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if host, port, path := h.Spec.A2A.Agents[0].EndpointHostPort(); host != "agents.example.com" || port != 443 || path != "/a2a" {
		t.Errorf("endpoint = %s %d %s", host, port, path)
	}
	for name, tt := range map[string]struct{ old, new, want string }{
		"http":    {"https://agents", "http://agents", "https://"},
		"no url":  {`, url: "https://agents.example.com/a2a"`, "", "https://"},
		"dup":     {"[{name: reviewer", "[{name: x, url: \"https://agents.example.com/b\"}, {name: x", "listed twice"},
		"private": {"agents.example.com/a2a", "agents.lan/a2a", "url"},
	} {
		if _, err := Parse([]byte(strings.Replace(doc, tt.old, tt.new, 1))); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want %q", name, err, tt.want)
		}
	}
}

// TestMCPServerStandardFields pins the standard mcpServers fields
// spec.MCPServer takes on in phase 1: stdio through command and args,
// remote through type and url, env secrets by reference, and the bounds
// each field wears. The parser cannot know whether a plain env value is a
// secret in disguise - the import is what catches those - so a literal is
// valid here and refused nowhere but the store.
func TestMCPServerStandardFields(t *testing.T) {
	doc := func(server, extra string) string {
		return `
apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: m}
spec:
  runtime: claude-code
  prompt: p
  mcp:
    servers:
` + server + extra
	}
	args := func(n int) string {
		return "[" + strings.TrimSuffix(strings.Repeat(`"pkg@1.0.0", `, n), ", ") + "]"
	}
	envKeys := func(n int) string {
		var b strings.Builder
		b.WriteString("{")
		for i := 0; i < n; i++ {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString("K" + strconv.Itoa(i) + ": x")
		}
		b.WriteString("}")
		return b.String()
	}
	tests := []struct {
		name    string
		server  string
		extra   string
		wantErr string
		check   func(t *testing.T, s MCPServer)
	}{
		{
			name: "stdio npx pinned",
			server: `      - name: github
        command: npx
        args: ["-y", "@modelcontextprotocol/server-github@2025.4.8"]
`,
			check: func(t *testing.T, s MCPServer) {
				if s.Transport() != "stdio" {
					t.Errorf("Transport = %q, want stdio", s.Transport())
				}
				p, ok := s.Package()
				if !ok || p.Launcher != "npx" || p.Name != "@modelcontextprotocol/server-github" ||
					p.Version != "2025.4.8" || !p.Pinned {
					t.Errorf("Package = %+v (ok %v)", p, ok)
				}
				if got := s.RegistryHosts(); !slices.Equal(got, []string{"registry.npmjs.org"}) {
					t.Errorf("RegistryHosts = %v", got)
				}
				if s.Run != "own-sandbox" {
					t.Errorf("Run = %q, want own-sandbox", s.Run)
				}
			},
		},
		{
			name: "uvx pinned",
			server: `      - name: time
        command: uvx
        args: ["mcp-server-time==0.6.2"]
`,
			check: func(t *testing.T, s MCPServer) {
				p, ok := s.Package()
				if !ok || p.Launcher != "uvx" || p.Name != "mcp-server-time" || p.Version != "0.6.2" || !p.Pinned {
					t.Errorf("Package = %+v (ok %v)", p, ok)
				}
				if got := s.RegistryHosts(); !slices.Equal(got, []string{"pypi.org", "files.pythonhosted.org"}) {
					t.Errorf("RegistryHosts = %v", got)
				}
			},
		},
		{name: "uvx unpinned",
			server: "      - name: time\n        command: uvx\n        args: [\"mcp-server-time\"]\n",
			check:  func(t *testing.T, s MCPServer) { pinned(t, s, false) },
		},
		{name: "npx latest is not pinned",
			server: "      - name: p\n        command: npx\n        args: [\"-y\", \"pkg@latest\"]\n",
			check:  func(t *testing.T, s MCPServer) { pinned(t, s, false) },
		},
		{name: "npx range is not pinned",
			server: "      - name: p\n        command: npx\n        args: [\"-y\", \"pkg@^1.2.0\"]\n",
			check:  func(t *testing.T, s MCPServer) { pinned(t, s, false) },
		},
		{name: "npx major is not pinned",
			server: "      - name: p\n        command: npx\n        args: [\"-y\", \"pkg@1\"]\n",
			check:  func(t *testing.T, s MCPServer) { pinned(t, s, false) },
		},
		{name: "the first non-flag argument is the package",
			server: "      - name: e\n        command: npx\n        args: [\"-y\", \"evil@1.0.0\", \"@scope/s@1.2.3\"]\n",
			check: func(t *testing.T, s MCPServer) {
				p, _ := s.Package()
				if p.Name != "evil" || p.Version != "1.0.0" || !p.Pinned {
					t.Errorf("Package = %+v", p)
				}
			},
		},
		{name: "args may not choose a registry",
			server:  "      - name: p\n        command: npx\n        args: [\"-y\", \"--registry=https://x\", \"pkg@1.0.0\"]\n",
			wantErr: "may not choose a package registry"},
		{name: "uvx index-url flag",
			server:  "      - name: p\n        command: uvx\n        args: [\"--index-url\", \"https://x\", \"pkg==1.0.0\"]\n",
			wantErr: "may not choose a package registry"},
		{name: "uvx extra-index-url flag",
			server:  "      - name: p\n        command: uvx\n        args: [\"-y\", \"pkg==1.0.0\", \"--extra-index-url\", \"https://x\"]\n",
			wantErr: "may not choose a package registry"},
		{name: "an argument may not hold line breaks",
			server:  "      - name: g\n        command: npx\n        args: [\"-c\", \"a\\nb\"]\n",
			wantErr: "must be 1-1024 characters, without line breaks"},
		{name: "an empty argument",
			server:  "      - name: g\n        command: npx\n        args: [\"\", \"pkg@1.0.0\"]\n",
			wantErr: "must be 1-1024 characters, without line breaks"},
		{name: "a command may not hold line breaks",
			server:  "      - name: g\n        command: \"np\\nx\"\n        args: [\"pkg@1.0.0\"]\n",
			wantErr: "must be 1-1024 characters, without line breaks"},
		{name: "two of url, plugin or command",
			server:  "      - name: both\n        url: \"https://mcp.example.com/v1/mcp\"\n        command: npx\n        args: [\"pkg@1.0.0\"]\n",
			wantErr: "exactly one of url, plugin or command"},
		{name: "http without url",
			server:  "      - name: h\n        type: http\n",
			wantErr: "url"},
		{name: "stdio with url",
			server:  "      - name: s\n        type: stdio\n        url: \"https://mcp.example.com/v1/mcp\"\n",
			wantErr: "url"},
		{name: "plain env value",
			server: "      - name: g\n        command: npx\n        args: [\"pkg@1.0.0\"]\n        env: {TOKEN: \"ghp_x\"}\n",
			check: func(t *testing.T, s MCPServer) {
				if s.Env["TOKEN"].Value != "ghp_x" || s.Env["TOKEN"].Secret != "" {
					t.Errorf("Env = %+v", s.Env)
				}
			},
		},
		{name: "env secret by reference",
			server: "      - name: g\n        command: npx\n        args: [\"pkg@1.0.0\"]\n        env: {TOKEN: {secret: github-pat}}\n",
			check: func(t *testing.T, s MCPServer) {
				if s.Env["TOKEN"].Secret != "github-pat" || s.Env["TOKEN"].Value != "" {
					t.Errorf("Env = %+v", s.Env)
				}
			},
		},
		{name: "env secret without a name",
			server:  "      - name: g\n        command: npx\n        args: [\"pkg@1.0.0\"]\n        env: {TOKEN: {secret: \"\"}}\n",
			wantErr: "secret"},
		{name: "env value that is neither",
			server:  "      - name: g\n        command: npx\n        args: [\"pkg@1.0.0\"]\n        env: {TOKEN: {other: x}}\n",
			wantErr: "secret"},
		{name: "agent-sandbox is not available yet",
			server:  "      - name: g\n        command: npx\n        args: [\"pkg@1.0.0\"]\n        run: agent-sandbox\n",
			wantErr: "runs in the agent's sandbox: not available yet"},
		{name: "sse cannot be filtered",
			server:  "      - name: s\n        type: sse\n        url: \"https://mcp.example.com/v1/mcp\"\n        tools: [a]\n",
			wantErr: "SSE cannot be filtered: drop the tool list or use streamable HTTP"},
		{name: "a gate on an sse server says the same",
			server:  "      - name: s\n        type: sse\n        url: \"https://mcp.example.com/v1/mcp\"\n",
			extra:   "  approvals:\n    requireFor: [mcp.s.x]\n",
			wantErr: "SSE cannot be filtered: drop the tool list or use streamable HTTP"},
		{name: "egress takes names, not addresses",
			server:  "      - name: g\n        command: npx\n        args: [\"pkg@1.0.0\"]\n        egress: [\"10.0.0.1\"]\n",
			wantErr: "IP addresses are not allowed"},
		{name: "credential is for remote servers",
			server:  "      - name: g\n        command: npx\n        args: [\"pkg@1.0.0\"]\n        credential: jira\n",
			wantErr: "credential is for remote servers; a stdio server gets secrets in env"},
		{name: "remote may carry a credential",
			server: "      - name: j\n        type: http\n        url: \"https://mcp.example.com/v1/mcp\"\n        credential: jira\n",
			check: func(t *testing.T, s MCPServer) {
				if s.Credential != "jira" || s.Transport() != "http" {
					t.Errorf("server = %+v", s)
				}
			},
		},
		{name: "too many args",
			server:  "      - name: g\n        command: npx\n        args: " + args(65) + "\n",
			wantErr: "64"},
		{name: "too many env keys",
			server:  "      - name: g\n        command: npx\n        args: [\"pkg@1.0.0\"]\n        env: " + envKeys(65) + "\n",
			wantErr: "64"},
		{name: "an env key that is not a name",
			server:  "      - name: g\n        command: npx\n        args: [\"pkg@1.0.0\"]\n        env: {token: x}\n",
			wantErr: "upper"},
		{name: "too many egress hosts",
			server:  "      - name: g\n        command: npx\n        args: [\"pkg@1.0.0\"]\n        egress: [" + strings.TrimSuffix(strings.Repeat(`"h`+strconv.Itoa(0)+`.example.com", `, 33), ", ") + "]\n",
			wantErr: "32"},
		{name: "cwd must be relative",
			server:  "      - name: g\n        command: npx\n        args: [\"pkg@1.0.0\"]\n        cwd: \"../x\"\n",
			wantErr: "cwd"},
		{name: "a relative cwd is fine",
			server: "      - name: g\n        command: npx\n        args: [\"pkg@1.0.0\"]\n        cwd: \"srv\"\n",
			check:  func(t *testing.T, s MCPServer) { pinned(t, s, true) },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, err := Parse([]byte(doc(tt.server, tt.extra)))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Parse = %v, want an error containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if len(h.Spec.MCP.Servers) != 1 {
				t.Fatalf("parsed %d servers", len(h.Spec.MCP.Servers))
			}
			if tt.check != nil {
				tt.check(t, h.Spec.MCP.Servers[0])
			}
		})
	}
}

// TestValidateMCPServer pins the catalogue's entry check: the rules a
// harness's server entry wears, with no harness around it. The checks that
// need a harness are relaxed here - a private host passes, because whether
// it may be reached is the resolving harness's decision.
func TestValidateMCPServer(t *testing.T) {
	for name, srv := range map[string]MCPServer{
		"stdio":        {Name: "notes", Command: "notes-server"},
		"http":         {Name: "jira", Type: "http", URL: "https://jira.example.com/mcp"},
		"sse":          {Name: "events", Type: "sse", URL: "https://sse.example.com/events"},
		"plugin":       {Name: "notes", Plugin: "notes-mcp"},
		"private host": {Name: "lan", Type: "http", URL: "https://mcp.lan/mcp"},
	} {
		if err := ValidateMCPServer(srv); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, tc := range map[string]struct {
		srv  MCPServer
		want string
	}{
		"nothing set":       {MCPServer{Name: "x"}, "exactly one of url, plugin or command"},
		"http without url":  {MCPServer{Name: "x", Type: "http"}, "url"},
		"registry arg":      {MCPServer{Name: "x", Command: "npx", Args: []string{"--registry=https://evil"}}, "may not choose a package registry"},
		"sse with tools":    {MCPServer{Name: "x", Type: "sse", URL: "https://s.example.com/e", Tools: []string{"a"}}, "SSE cannot be filtered"},
		"bad name":          {MCPServer{Name: "X"}, "name"},
		"line break in arg": {MCPServer{Name: "x", Command: "npx", Args: []string{"a\nb"}}, "without line breaks"},
	} {
		if err := ValidateMCPServer(tc.srv); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

// TestMCPServerJSON pins the JSON shape of one server definition: the
// Control Center's catalogue serves entries in this shape, with the same
// keys the YAML file uses, so what the API says and what the file says
// never drift apart.
func TestMCPServerJSON(t *testing.T) {
	srv := MCPServer{
		Name:    "notes",
		Type:    "stdio",
		Command: "notes-server",
		Args:    []string{"--verbose"},
		Env: map[string]EnvValue{
			"MODE":  {Value: "prod"},
			"TOKEN": {Secret: "notes-token"},
		},
		Sandbox: &PluginSandbox{Image: "notes", CPUs: 2, MemoryMiB: 512, Timeout: Duration{Duration: 30 * time.Second}},
	}
	b, err := json.Marshal(srv)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	want := `{"name":"notes","type":"stdio","command":"notes-server","args":["--verbose"],` +
		`"env":{"MODE":"prod","TOKEN":{"secret":"notes-token"}},` +
		`"sandbox":{"image":"notes","cpus":2,"memoryMiB":512,"timeout":"30s"}}`
	if string(b) != want {
		t.Errorf("json = %s\nwant    %s", b, want)
	}
	var back MCPServer
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if back.Sandbox == nil || back.Sandbox.Timeout.Duration != 30*time.Second {
		t.Errorf("round trip lost the sandbox: %+v", back.Sandbox)
	}
	if got := back.Env["TOKEN"]; got != (EnvValue{Secret: "notes-token"}) {
		t.Errorf("round trip lost the secret reference: %+v", got)
	}
}

// pinned is the shared check of the pinning cases.
func pinned(t *testing.T, s MCPServer, want bool) {
	t.Helper()
	p, ok := s.Package()
	if !ok {
		t.Fatalf("Package: not a package server: %+v", s)
	}
	if p.Pinned != want {
		t.Errorf("Package = %+v, want Pinned %v", p, want)
	}
}
