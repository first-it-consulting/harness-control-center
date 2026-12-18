package spec

import (
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// inlineGithub is the design's example: an inline stdio server, fetched
// with npx, one secret in its env, one plain value and one named host of
// its own.
func inlineGithub() MCPServer {
	return MCPServer{
		Name:    "github",
		Command: "npx",
		Args:    []string{"-y", "@modelcontextprotocol/server-github@2025.4.8"},
		Env: map[string]EnvValue{
			"GITHUB_PERSONAL_ACCESS_TOKEN": {Secret: "github-pat"},
			"LOG_LEVEL":                    {Value: "debug"},
		},
		Egress: []string{"api.github.com"},
	}
}

func TestInlinePlugin(t *testing.T) {
	p, err := InlinePlugin(inlineGithub())
	if err != nil {
		t.Fatal(err)
	}
	if p.APIVersion != APIVersion || p.Kind != PluginKind {
		t.Errorf("apiVersion/kind = %q/%q", p.APIVersion, p.Kind)
	}
	if p.Metadata.Name != "inline-github" || p.Metadata.Version != "0.0.0" {
		t.Errorf("metadata = %+v", p.Metadata)
	}
	if p.Spec.Type != PluginMCPServer {
		t.Errorf("spec.type = %q", p.Spec.Type)
	}
	want := []string{"npx", "-y", "@modelcontextprotocol/server-github@2025.4.8"}
	if !slices.Equal(p.Spec.Command, want) {
		t.Errorf("spec.command = %v, want %v", p.Spec.Command, want)
	}
	// Its own host, plus the registry its launcher fetches from, each on
	// the default port.
	var hosts []string
	for _, r := range p.Spec.Permissions.Network.Egress {
		hosts = append(hosts, r.Host)
		if len(r.Ports) != 1 || r.Ports[0] != DefaultEgressPort {
			t.Errorf("egress %s: ports = %v", r.Host, r.Ports)
		}
	}
	if !slices.Equal(hosts, []string{"api.github.com", "registry.npmjs.org"}) {
		t.Errorf("egress hosts = %v", hosts)
	}
	// The secret reference is the plugin's own secret, as a variable; the
	// plain value is the plugin's env. Never the other way round.
	if len(p.Spec.Permissions.Secrets) != 1 {
		t.Fatalf("secrets = %+v", p.Spec.Permissions.Secrets)
	}
	if s := p.Spec.Permissions.Secrets[0]; s.Name != "github-pat" || s.Env != "GITHUB_PERSONAL_ACCESS_TOKEN" || s.File != "" {
		t.Errorf("secret = %+v", s)
	}
	if len(p.Spec.Env) != 1 || p.Spec.Env["LOG_LEVEL"] != "debug" {
		t.Errorf("env = %v", p.Spec.Env)
	}
	// npx needs node and npm from the image's catalog.
	if !slices.Contains(p.Spec.Permissions.Tools.Install, "nodejs") ||
		!slices.Contains(p.Spec.Permissions.Tools.Install, "npm") {
		t.Errorf("tools.install = %v", p.Spec.Permissions.Tools.Install)
	}
	// The sandbox defaults, as a plugin's.
	sb := p.Spec.Sandbox
	if sb.Image != "claude-code" || sb.MemoryMiB != DefaultPluginMemoryMiB ||
		sb.CPUs != DefaultCPUs || sb.Timeout.Duration != DefaultPluginTimeout {
		t.Errorf("sandbox = %+v", sb)
	}
	// It is a manifest ParsePlugin would accept.
	b, err := yaml.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParsePlugin(b); err != nil {
		t.Errorf("ParsePlugin of the synthetic plugin: %v", err)
	}
}

func TestInlinePluginVariants(t *testing.T) {
	t.Run("uvx", func(t *testing.T) {
		p, err := InlinePlugin(MCPServer{Name: "time", Command: "uvx", Args: []string{"mcp-server-time==0.6.2"}})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(p.Spec.Permissions.Tools.Install, []string{"uv"}) {
			t.Errorf("tools.install = %v", p.Spec.Permissions.Tools.Install)
		}
		var hosts []string
		for _, r := range p.Spec.Permissions.Network.Egress {
			hosts = append(hosts, r.Host)
		}
		if !slices.Equal(hosts, []string{"files.pythonhosted.org", "pypi.org"}) {
			t.Errorf("egress hosts = %v", hosts)
		}
	})

	t.Run("an image program", func(t *testing.T) {
		p, err := InlinePlugin(MCPServer{Name: "notes", Command: "python3", Args: []string{"server.py"}})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(p.Spec.Permissions.Tools.Install, []string{"python3"}) {
			t.Errorf("tools.install = %v", p.Spec.Permissions.Tools.Install)
		}
		if len(p.Spec.Permissions.Network.Egress) != 0 {
			t.Errorf("egress = %+v", p.Spec.Permissions.Network.Egress)
		}
	})

	t.Run("the server's sandbox bounds", func(t *testing.T) {
		s := inlineGithub()
		s.Sandbox = &PluginSandbox{MemoryMiB: 256}
		p, err := InlinePlugin(s)
		if err != nil {
			t.Fatal(err)
		}
		if p.Spec.Sandbox.MemoryMiB != 256 || p.Spec.Sandbox.Image != "claude-code" ||
			p.Spec.Sandbox.CPUs != DefaultCPUs {
			t.Errorf("sandbox = %+v", p.Spec.Sandbox)
		}
	})

	t.Run("a registry host already allowed", func(t *testing.T) {
		s := inlineGithub()
		s.Egress = []string{"registry.npmjs.org"}
		p, err := InlinePlugin(s)
		if err != nil {
			t.Fatal(err)
		}
		var hosts []string
		for _, r := range p.Spec.Permissions.Network.Egress {
			hosts = append(hosts, r.Host)
		}
		if !slices.Equal(hosts, []string{"registry.npmjs.org"}) {
			t.Errorf("egress hosts = %v, want the registry once", hosts)
		}
	})

	t.Run("a name too long for the plugin", func(t *testing.T) {
		s := inlineGithub()
		s.Name = strings.Repeat("a", 57) // "inline-" + 57 is 64
		if _, err := InlinePlugin(s); err == nil || !strings.Contains(err.Error(), "shorten the server name") {
			t.Errorf("InlinePlugin = %v", err)
		}
	})

	t.Run("a cwd", func(t *testing.T) {
		s := inlineGithub()
		s.Cwd = "sub/dir"
		if _, err := InlinePlugin(s); err == nil || !strings.Contains(err.Error(), "cwd") {
			t.Errorf("InlinePlugin = %v", err)
		}
	})

	t.Run("not a stdio server", func(t *testing.T) {
		if _, err := InlinePlugin(MCPServer{Name: "jira", URL: "https://jira.example.com/mcp"}); err == nil {
			t.Error("InlinePlugin of a remote server = nil error")
		}
	})

	t.Run("a secret name the store could not hold", func(t *testing.T) {
		s := inlineGithub()
		s.Env["X"] = EnvValue{Secret: "BAD NAME"}
		if _, err := InlinePlugin(s); err == nil {
			t.Error("InlinePlugin with a bad secret name = nil error")
		}
	})

	t.Run("a reserved env name", func(t *testing.T) {
		s := inlineGithub()
		s.Env["PATH"] = EnvValue{Value: "/bin"}
		if _, err := InlinePlugin(s); err == nil || !strings.Contains(err.Error(), "spec.env") {
			t.Errorf("InlinePlugin with PATH = %v", err)
		}
	})
}
