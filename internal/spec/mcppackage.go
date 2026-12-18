package spec

import (
	"regexp"
	"strings"
)

// MCPPackage is the package a stdio server launches from a registry: the
// launcher (npx or uvx), the package, its version as written, and whether
// that version is a pin. An unpinned package is accepted from YAML with a
// warning and rated medium: it fetches whatever the newest version is at
// every run.
type MCPPackage struct {
	Launcher string
	Name     string
	Version  string
	Pinned   bool
}

// pinnedVersion is an exact semver: 1.2.3, not 1, ^1.2.0 or latest.
var pinnedVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// Package reports the package the server launches and whether it does.
// Only the launchers of phase 1 launch packages: npx and uvx. The first
// non-flag argument is the package: a second package-looking argument is
// an argument to the first, not a second package, and a flag may not
// choose a registry (validateMCPStdio refuses those).
func (s MCPServer) Package() (MCPPackage, bool) {
	switch s.Command {
	case "npx", "uvx":
	default:
		return MCPPackage{}, false
	}
	pkg := ""
	for _, a := range s.Args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		pkg = a
		break
	}
	if pkg == "" {
		return MCPPackage{}, false
	}
	p := MCPPackage{Launcher: s.Command}
	if s.Command == "npx" {
		// The version separator is the last "@": a scoped name
		// (@scope/server@1.2.3) carries the first one.
		if i := strings.LastIndex(pkg, "@"); i > 0 {
			p.Name, p.Version = pkg[:i], pkg[i+1:]
		} else {
			p.Name = pkg
		}
		p.Pinned = pinnedVersion.MatchString(p.Version)
		return p, true
	}
	name, version, ok := strings.Cut(pkg, "==")
	if !ok {
		return MCPPackage{Launcher: "uvx", Name: pkg}, true
	}
	p.Name, p.Version = name, version
	p.Pinned = pinnedVersion.MatchString(version)
	return p, true
}

// RegistryHosts are the hosts the server's launcher reaches to fetch its
// package. They are added to the server's own egress only - never to the
// agent's - and the explanation says them.
func (s MCPServer) RegistryHosts() []string {
	switch s.Command {
	case "npx":
		return []string{"registry.npmjs.org"}
	case "uvx":
		return []string{"pypi.org", "files.pythonhosted.org"}
	}
	return nil
}
