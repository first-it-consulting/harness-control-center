package spec

import (
	"fmt"
	"slices"
)

// InlinePluginVersion is the version of a synthetic plugin: fixed, because
// the version of the server's package belongs to the package, not to the
// plugin that launches it.
const InlinePluginVersion = "0.0.0"

// inlinePluginNamePrefix names the synthetic plugin of a server: the
// server's own name, prefixed so the two can never collide in a log.
const inlinePluginNamePrefix = "inline-"

// InlinePlugin builds the synthetic plugin that runs an inline stdio
// server - command and args written in the harness rather than installed
// as a plugin - in a sandbox of its own, exactly as an installed mcp-server
// plugin runs: the same guest contract, the same broker, the same egress
// proxy. The server's grants become the plugin's:
//
//   - its egress, plus the registry its launcher fetches the package from;
//   - its env secret references as permissions.secrets (ADR-0020): the
//     plugin VM's own, delivered to the server's process, never into the
//     agent's task;
//   - its plain env values as the plugin's env;
//   - its launcher's packages (npx: nodejs and npm; uvx: uv) or the command
//     itself, from the image's tool catalog - the catalog is what says
//     whether the program is offered at all.
//
// The result passes ParsePlugin's validation: a server the harness accepts
// but the plugin path cannot run is refused here, at submit, with the
// reason - never silently downgraded.
func InlinePlugin(s MCPServer) (*Plugin, error) {
	if t := s.Transport(); t != "stdio" {
		return nil, fmt.Errorf("spec: an inline plugin is for a stdio server (command), got %q", t)
	}
	if s.Cwd != "" {
		return nil, fmt.Errorf("spec: an inline server starts in its own empty directory; cwd %q is not available", s.Cwd)
	}
	name := inlinePluginNamePrefix + s.Name
	if len(name) > 63 {
		return nil, fmt.Errorf("spec: the plugin name %q is longer than 63 characters; shorten the server name", name)
	}
	p := &Plugin{
		APIVersion: APIVersion,
		Kind:       PluginKind,
		Metadata:   PluginMetadata{Name: name, Version: InlinePluginVersion},
		Spec: PluginSpec{
			Type:    PluginMCPServer,
			Command: append([]string{s.Command}, s.Args...),
			Env:     inlineEnv(s.Env),
			Sandbox: inlineSandbox(s.Sandbox),
			Permissions: Permissions{
				Network: Network{Egress: inlineEgress(s)},
				Secrets: inlineSecrets(s.Env),
				Tools:   Tools{Install: inlineTools(s)},
			},
		},
	}
	p.applyDefaults()
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return p, nil
}

// inlineEnv are the server's plain env values; its secret references go to
// Permissions.Secrets, never here.
func inlineEnv(env map[string]EnvValue) map[string]string {
	var out map[string]string
	for _, k := range sortedMCPEnvKeys(env) {
		if v := env[k]; v.Secret == "" {
			if out == nil {
				out = map[string]string{}
			}
			out[k] = v.Value
		}
	}
	return out
}

// inlineSecrets are the server's env secret references, as the plugin's
// own secrets: each one a variable of the plugin VM, delivered by that
// VM's broker as a harness's permissions.secrets are.
func inlineSecrets(env map[string]EnvValue) []Secret {
	var out []Secret
	for _, k := range sortedMCPEnvKeys(env) {
		if v := env[k]; v.Secret != "" {
			out = append(out, Secret{Name: v.Secret, Env: k})
		}
	}
	return out
}

// sortedMCPEnvKeys are an MCP server's env keys in order, so the synthetic
// plugin is the same every run.
func sortedMCPEnvKeys(env map[string]EnvValue) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// inlineEgress is what the server's own sandbox may reach: its allowlist
// plus the registry its launcher fetches the package from, normalized,
// sorted and without duplicates. The ports come from the defaults.
func inlineEgress(s MCPServer) []EgressRule {
	hosts := append(slices.Clone(s.Egress), s.RegistryHosts()...)
	for i := range hosts {
		hosts[i] = NormalizeHost(hosts[i])
	}
	slices.Sort(hosts)
	hosts = slices.Compact(hosts)
	if len(hosts) == 0 {
		return nil
	}
	rules := make([]EgressRule, 0, len(hosts))
	for _, h := range hosts {
		rules = append(rules, EgressRule{Host: h})
	}
	return rules
}

// inlineTools are the packages the server's sandbox needs from the image's
// catalog: the launcher's own, or the command itself - a program of the
// image, like python3, that the catalog must offer.
func inlineTools(s MCPServer) []string {
	switch s.Command {
	case "npx":
		return []string{"nodejs", "npm"}
	case "uvx":
		return []string{"uv"}
	default:
		return []string{s.Command}
	}
}

// inlineSandbox copies the server's bounds, or leaves them to the defaults.
func inlineSandbox(sb *PluginSandbox) PluginSandbox {
	if sb == nil {
		return PluginSandbox{}
	}
	return *sb
}
