package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// registryRelease is what the npm registry says about a harness's newest
// release: the version, when it landed and the checksum the registry
// recorded for it. The Control Center never downloads a release here -
// fetching one is what a runner does - so the checksum is only what the
// registry holds, and the page says so.
type registryRelease struct {
	Version  string `json:"version"`
	Released string `json:"released"`
	Checksum string `json:"checksum"`
}

// npmPackages names the package a harness runtime's releases come from.
// A runtime that is not here has no registry entry: the page says so
// rather than guessing a package name.
var npmPackages = map[string]string{
	"claude-code": "@anthropic-ai/claude-code",
}

// registryURL is the registry the packuments come from. A variable so a
// test can answer from its own server; nothing else writes it.
var registryURL = "https://registry.npmjs.org/"

// registryTTL is how long one release stays answered from the cache: the
// page asks on every visit, the registry is a public service, and a
// release does not change minute to minute.
const registryTTL = 15 * time.Minute

type registryCacheEntry struct {
	at  time.Time
	rel registryRelease
}

var (
	registryMu    sync.Mutex
	registryCache = map[string]registryCacheEntry{}
)

// parseRegistryPackument pulls the newest release out of an npm packument:
// the version dist-tags.latest names, the moment its entry says it landed
// and the integrity the registry recorded for exactly that version. A
// packument without a latest tag, without a time for it or without a
// checksum for it answers an error: a release the page cannot fully name
// is not a release the page should show.
func parseRegistryPackument(b []byte) (registryRelease, error) {
	var p struct {
		DistTags map[string]string `json:"dist-tags"`
		Time     map[string]string `json:"time"`
		Versions map[string]struct {
			Dist struct {
				Integrity string `json:"integrity"`
			} `json:"dist"`
		} `json:"versions"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return registryRelease{}, fmt.Errorf("the registry's answer is not a packument: %w", err)
	}
	version := p.DistTags["latest"]
	if version == "" {
		return registryRelease{}, errors.New("the registry names no latest release")
	}
	rel := registryRelease{Version: version, Released: p.Time[version]}
	v, ok := p.Versions[version]
	if !ok || v.Dist.Integrity == "" {
		return registryRelease{}, fmt.Errorf("the registry records no checksum for %s", version)
	}
	rel.Checksum = v.Dist.Integrity
	return rel, nil
}

// fetchPackument asks the registry for one package's packument. The body
// is capped: a packument is a few megabytes of history, and a control
// center has no reason to read more.
func fetchPackument(pkg string) ([]byte, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(registryURL + pkg)
	if err != nil {
		return nil, fmt.Errorf("the npm registry cannot be reached: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the npm registry answered %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("the npm registry's answer could not be read: %w", err)
	}
	return b, nil
}

// fetchRegistry asks the registry for one package's packument and parses
// the newest release out of it.
func fetchRegistry(pkg string) (registryRelease, error) {
	b, err := fetchPackument(pkg)
	if err != nil {
		return registryRelease{}, err
	}
	return parseRegistryPackument(b)
}

// platformPackage names the npm package the images build from for one
// architecture: the runtime package with the platform suffix the musl
// images use, and without it on a base with glibc (ADR-0035). The main
// package's checksum is not the tarball's - the build fetches the platform one
// - so the update sends this package's integrity.
func platformPackage(pkg, arch, base string) (string, bool) {
	libc := "-musl"
	if base == spec.BaseWolfi {
		libc = ""
	}
	switch arch {
	case "arm64":
		return pkg + "-linux-arm64" + libc, true
	case "amd64":
		return pkg + "-linux-x64" + libc, true
	}
	return "", false
}

// registryIntegrityFor returns the integrity the registry recorded for one
// exact version. A rollback names the version the image already carries,
// which is not the newest one, so the newest release's checksum would be
// the wrong answer: the packument is read again for that one version. It
// is not cached, because a rollback is rare and a version's integrity
// never changes.
func registryIntegrityFor(pkg, version string) (string, error) {
	b, err := fetchPackument(pkg)
	if err != nil {
		return "", err
	}
	return registryIntegrityForBytes(b, version)
}

// registryIntegrityForBytes is the parse of registryIntegrityFor, apart so
// the fuzz target can feed it a document of its own.
func registryIntegrityForBytes(b []byte, version string) (string, error) {
	var p struct {
		Versions map[string]struct {
			Dist struct {
				Integrity string `json:"integrity"`
			} `json:"dist"`
		} `json:"versions"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return "", fmt.Errorf("the registry's answer is not a packument: %w", err)
	}
	v, ok := p.Versions[version]
	if !ok || v.Dist.Integrity == "" {
		return "", fmt.Errorf("the registry records no checksum for %s", version)
	}
	return v.Dist.Integrity, nil
}

// registryReleaseFor answers one package's newest release, from the cache
// while it is warm and from the registry once it is not. A failure is
// never cached: the next visit asks again.
func registryReleaseFor(pkg string) (registryRelease, error) {
	registryMu.Lock()
	if e, ok := registryCache[pkg]; ok && time.Since(e.at) < registryTTL {
		registryMu.Unlock()
		return e.rel, nil
	}
	registryMu.Unlock()
	rel, err := fetchRegistry(pkg)
	if err != nil {
		return registryRelease{}, err
	}
	registryMu.Lock()
	registryCache[pkg] = registryCacheEntry{at: time.Now(), rel: rel}
	registryMu.Unlock()
	return rel, nil
}

// harnessRegistry answers the newest release of one harness's runtime. An
// unknown runtime is a 404 - the page names no package it does not hold -
// and an unreachable registry is a 502 carrying the reason, which the page
// wears as its own words.
func (s *Server) harnessRegistry(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	pkg, ok := npmPackages[name]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no registry entry for " + name})
		return
	}
	rel, err := registryReleaseFor(pkg)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, rel)
}
