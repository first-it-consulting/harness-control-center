package local

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

// skipWindowsLocal skips a test that exercises the darwin-only local layout
// on Windows: the layout writes a vz-provider runner.yaml with Unix socket
// and ownership assumptions that do not exist there. The layout itself is
// Mac-only, so these have no Windows behaviour to check.
func skipWindowsLocal(t *testing.T, what string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skipf("the local layout is darwin-only (vz provider, Unix sockets): %s does not apply on Windows", what)
	}
}

// The keys the binary carries are the keys it pins. A key that drifted
// from its pin would silently change what the mirror's index is checked
// against, which is the whole trust anchor of on-demand tools (ADR-0026).
func TestPinnedAlpineKeys(t *testing.T) {
	entries, err := fs.ReadDir(alpineKeys, "keys")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("this build carries no Alpine keys")
	}
	seen := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		seen[name] = true
		want, ok := alpineKeySHA256[name]
		if !ok {
			t.Errorf("keys/%s is embedded but not pinned", name)
			continue
		}
		data, err := alpineKeys.ReadFile(path.Join("keys", name))
		if err != nil {
			t.Errorf("keys/%s: %v", name, err)
			continue
		}
		if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != want {
			t.Errorf("keys/%s does not match its pin", name)
		}
		if !strings.HasPrefix(string(data), "-----BEGIN PUBLIC KEY-----") {
			t.Errorf("keys/%s is not a public key", name)
		}
	}
	for name := range alpineKeySHA256 {
		if !seen[name] {
			t.Errorf("keys/%s is pinned but not embedded", name)
		}
	}
}

// writeAlpineKeys puts the pinned keys where the runner reads them, and
// puts them back when something else changed the directory.
func TestWriteAlpineKeys(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tools-keys")
	if err := writeAlpineKeys(dir); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(alpineKeySHA256) {
		t.Fatalf("wrote %d keys, want %d", len(got), len(alpineKeySHA256))
	}
	for name, want := range alpineKeySHA256 {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != want {
			t.Errorf("%s was not written as pinned", name)
		}
	}
	// A key someone swapped is replaced by the pinned one, not trusted.
	victim := filepath.Join(dir, alpineKeySHA256Name(t))
	if err := os.WriteFile(victim, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeAlpineKeys(dir); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(victim)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) == "not a key" {
		t.Error("a changed key was kept")
	}
}

func alpineKeySHA256Name(t *testing.T) string {
	t.Helper()
	for name := range alpineKeySHA256 {
		return name
	}
	t.Fatal("no pinned keys")
	return ""
}

// The local runner fetches aarch64 packages from the pinned release: the
// vz images are arm64, so its host architecture would be the wrong
// directory of the mirror, and without the repositories nothing is
// fetched at all (ADR-0027).
func TestLocalConfigCarriesTheMirror(t *testing.T) {
	dir := t.TempDir()
	l := Layout{Dir: dir}
	for _, p := range []string{l.tools(), l.toolsList()} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c, err := l.runnerConfig()
	if err != nil {
		t.Fatal(err)
	}
	got := c.Images["claude-code"].Tools
	if got == nil {
		t.Fatal("the claude-code image has no tools")
	}
	if got.Arch != "aarch64" {
		t.Errorf("arch = %q, want aarch64 (the vz images are arm64)", got.Arch)
	}
	if !slices.Equal(got.Repos, []string{"main", "community"}) {
		t.Errorf("repos = %v, want main then community", got.Repos)
	}
	if got.Mirror != "https://dl-cdn.alpinelinux.org/alpine/v3.24" {
		t.Errorf("mirror = %q", got.Mirror)
	}
	if got.Keys != l.keys() {
		t.Errorf("keys = %q, want %q", got.Keys, l.keys())
	}
	if !tools.ValidArch(got.Arch) {
		t.Errorf("arch %q is not one the tools package accepts", got.Arch)
	}
	for _, r := range got.Repos {
		if !tools.ValidRepo(r) {
			t.Errorf("repository %q is not one the tools package accepts", r)
		}
	}
}

// The config the local runner writes is one the runner accepts, and the
// keys it names are the ones on disk.
func TestWriteConfigLeavesAWorkingToolSource(t *testing.T) {
	skipWindowsLocal(t, "writeConfig writes a vz runner.yaml and loads it")
	dir := t.TempDir()
	l := Layout{Dir: dir}
	if err := os.MkdirAll(filepath.Dir(l.toolsList()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.tools(), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.toolsList(), []byte("git jq\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	created, err := l.writeConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("no config was written")
	}
	keys, err := os.ReadDir(l.keys())
	if err != nil {
		t.Fatalf("the keys are not where the config points: %v", err)
	}
	if len(keys) != len(alpineKeySHA256) {
		t.Errorf("%d keys written, want %d", len(keys), len(alpineKeySHA256))
	}
}

// Without a catalog the image offers no tools at all, and the config must
// not name a mirror for it: an image without a catalog cannot serve a
// job's tools.
func TestLocalConfigWithoutACatalog(t *testing.T) {
	l := Layout{Dir: t.TempDir()}
	c, err := l.runnerConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.Images["claude-code"].Tools != nil {
		t.Error("an image with no catalog got a tool source")
	}
}

// The Alpine release this package fetches from is the one the vz images
// are built from. Two pins of one release must not drift apart: packages
// from a newer release may not install into an older image.
func TestAlpinePinMatchesTheImageBuild(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "hack", "vz", "inputs.sh"))
	if err != nil {
		t.Skipf("no image build script to compare with: %v", err)
	}
	// \r? so a Windows checkout (CRLF) matches as well as a Unix one (LF).
	m := regexp.MustCompile(`(?m)^ALPINE_VERSION=(\S+)\r?$`).FindSubmatch(data)
	if m == nil {
		t.Fatal("hack/vz/inputs.sh pins no ALPINE_VERSION")
	}
	if string(m[1]) != alpineVersion {
		t.Errorf("hack/vz/inputs.sh builds Alpine %s, this package fetches %s", m[1], alpineVersion)
	}
}

// A runner.yaml an older "hcc local up" wrote names only the catalog. The
// mirror this build fetches from is added to it, and nothing else in the
// file - including what the Control Center's runner page writes - changes.
func TestFillToolsSource(t *testing.T) {
	skipWindowsLocal(t, "the config has no socket and falls back to the Unix default")
	dir := t.TempDir()
	l := Layout{Dir: dir}
	original := "# Written by \"hcc local up\"; change it in the Control Center.\n" +
		"# A comment of the user's own, above nothing in particular.\n" +
		"target: local\n" +
		"runnerUser: agent\n" +
		"maxConcurrent: 3\n" +
		"maxDiskMiB: 2048\n" +
		"maxPluginVMs: 2\n" +
		"approvalTimeout: 30m\n" +
		"contactTimeout: 24h\n" +
		"minScheduleInterval: 5m\n" +
		"stateDir: " + l.path("state") + "\n" +
		"provider: vz\n" +
		"vz:\n" +
		"  stagingDir: " + l.path("staging") + "\n" +
		"  imageRoot: " + l.images() + "\n" +
		"pricing:\n" +
		"  claude-sonnet-5-5: {input: 3, output: 15}\n" +
		"  claude-opus-5-5: {input: 15, output: 75}\n" +
		"retention:\n" +
		"  maxJobs: 42\n" +
		"  maxAge: 720h\n" +
		"credentials: " + l.credentials() + "\n" +
		"network:\n" +
		"  proxyPort: 3128\n" +
		"images:\n" +
		"  base:\n" +
		"    kernel: " + l.kernel() + "\n" +
		"    rootfs: " + l.baseRootFS() + "\n" +
		"  claude-code:\n" +
		"    kernel: " + l.kernel() + "\n" +
		"    rootfs: " + l.claudeRootFS() + "\n" +
		"    tools:\n" +
		"      drive: " + l.tools() + "\n" +
		"      packages: " + l.toolsList() + "\n"
	if err := os.WriteFile(l.Config(), []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	changed, err := l.fillToolsSource()
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("an old config was left without a mirror")
	}
	got, err := os.ReadFile(l.Config())
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	for _, want := range []string{
		"# Written by \"hcc local up\"; change it in the Control Center.\n",
		"# A comment of the user's own, above nothing in particular.\n",
		"maxConcurrent: 3", "maxDiskMiB: 2048", "maxPluginVMs: 2",
		"approvalTimeout: 30m", "contactTimeout: 24h", "minScheduleInterval: 5m",
		"pricing:", "claude-sonnet-5-5: {input: 3, output: 15}", "claude-opus-5-5: {input: 15, output: 75}",
		"maxJobs: 42", "maxAge: 720h", "credentials: " + l.credentials(), "proxyPort: 3128",
		"base:", "rootfs: " + l.baseRootFS(),
		"mirror: " + mirrorURL(), "arch: aarch64", "keys: " + l.keys(),
		"drive: " + l.tools(), "packages: " + l.toolsList(),
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the rewritten config lacks %q:\n%s", want, s)
		}
	}
	// Nothing else changed: with the four keys the migration adds taken
	// away, the file parses to exactly what it parsed to before.
	if !reflect.DeepEqual(yamlMap(t, []byte(original)), stripAddedToolsKeys(t, got)) {
		t.Errorf("the migration changed something other than the tool source:\nbefore:\n%s\nafter:\n%s", original, s)
	}
	for _, r := range mirrorRepos {
		if !strings.Contains(s, "- "+r+"\n") {
			t.Errorf("no %s repository:\n%s", r, s)
		}
	}
	// The file is still one the runner accepts, and the keys it names are
	// the ones on disk.
	if _, err := runnerd.LoadConfig(l.Config()); err != nil {
		t.Fatalf("the rewritten config does not load: %v\n%s", err, s)
	}

	// Running it again changes nothing.
	again, err := l.fillToolsSource()
	if err != nil {
		t.Fatal(err)
	}
	if again {
		t.Error("a config that already names the mirror was rewritten again")
	}

	// What the user set is kept: a mirror of their own is not replaced.
	if err := os.WriteFile(l.Config(), []byte(strings.Replace(s,
		"mirror: "+mirrorURL(), "mirror: https://mirror.example/alpine/v3.24", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := l.fillToolsSource(); err != nil {
		t.Fatal(err)
	}
	kept, err := os.ReadFile(l.Config())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(kept), "mirror: https://mirror.example/alpine/v3.24") {
		t.Error("the user's own mirror was replaced")
	}
}

func yamlMap(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := yaml.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// stripAddedToolsKeys takes away the keys fillToolsSource adds, so what is
// left can be compared with the file as it was.
func stripAddedToolsKeys(t *testing.T, data []byte) map[string]any {
	t.Helper()
	m := yamlMap(t, data)
	img, ok := m["images"].(map[string]any)["claude-code"].(map[string]any)
	if !ok {
		t.Fatal("no claude-code image")
	}
	tools, ok := img["tools"].(map[string]any)
	if !ok {
		t.Fatal("no tools block")
	}
	for _, k := range []string{"mirror", "arch", "keys", "repos"} {
		delete(tools, k)
	}
	return m
}

// An image without a tools block has nothing to fill in, and a config that
// is not YAML is reported rather than rewritten.
func TestFillToolsSourceNothingToDo(t *testing.T) {
	l := Layout{Dir: t.TempDir()}
	if err := os.WriteFile(l.Config(), []byte("target: local\nimages:\n  base:\n    kernel: /k\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, err := l.fillToolsSource(); err != nil || changed {
		t.Errorf("fillToolsSource = %v, %v, want nothing to do", changed, err)
	}
	if err := os.WriteFile(l.Config(), []byte("target: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := l.fillToolsSource(); err == nil {
		t.Error("a broken config was accepted")
	}
	if _, err := os.Stat(l.Config() + ".new"); !os.IsNotExist(err) {
		t.Errorf("a half-written config was left: %v", err)
	}
}

// oldLocalConfig is a runner.yaml an older "hcc local up" wrote: the
// catalog drive and its package list, and none of the keys the newer
// setup adds (the mirror, the Alpine keys, the deny list path).
func oldLocalConfig(l Layout) string {
	return "# Written by \"hcc local up\"; change it in the Control Center.\n" +
		"target: local\n" +
		"runnerUser: agent\n" +
		"maxConcurrent: 3\n" +
		"stateDir: " + l.path("state") + "\n" +
		"provider: vz\n" +
		"vz:\n" +
		"  stagingDir: " + l.path("staging") + "\n" +
		"  imageRoot: " + l.images() + "\n" +
		"credentials: " + l.credentials() + "\n" +
		"network:\n" +
		"  proxyPort: 3128\n" +
		"images:\n" +
		"  base:\n" +
		"    kernel: " + l.kernel() + "\n" +
		"    rootfs: " + l.baseRootFS() + "\n" +
		"  claude-code:\n" +
		"    kernel: " + l.kernel() + "\n" +
		"    rootfs: " + l.claudeRootFS() + "\n" +
		"    tools:\n" +
		"      drive: " + l.tools() + "\n" +
		"      packages: " + l.toolsList() + "\n"
}

// TestUpgrade repairs an install set up before the mirror was configured
// (hcc-l8zw): its runner.yaml names only the catalog drive, and the keys
// directory does not exist. A newer hcc starting over it must add the
// pinned keys and the mirror without the user re-running setup, without
// touching what the file already says, and without downloading anything.
func TestUpgrade(t *testing.T) {
	skipWindowsLocal(t, "Upgrade repairs a vz runner.yaml with Unix socket paths")
	l := Layout{Dir: t.TempDir()}
	old := oldLocalConfig(l)
	if err := os.WriteFile(l.Config(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(l.keys()); !os.IsNotExist(err) {
		t.Fatalf("the keys directory should not exist yet: %v", err)
	}

	changed, err := l.Upgrade()
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("an old config was left without a mirror")
	}
	got, err := os.ReadFile(l.Config())
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	for _, want := range []string{
		"mirror: " + mirrorURL(), "arch: aarch64", "keys: " + l.keys(),
		// The deny list path the runner would otherwise take from the
		// Linux default (hcc-7mj1) is the local layout's own.
		"toolsDenyFile: " + l.toolsDeny(),
		// What the file already said stays.
		"runnerUser: agent", "maxConcurrent: 3", "proxyPort: 3128",
		"drive: " + l.tools(), "packages: " + l.toolsList(),
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the repaired config lacks %q:\n%s", want, s)
		}
	}
	for _, r := range mirrorRepos {
		if !strings.Contains(s, "- "+r+"\n") {
			t.Errorf("no %s repository:\n%s", r, s)
		}
	}
	// The pinned keys are on disk, where the runner reads them.
	entries, err := os.ReadDir(l.keys())
	if err != nil || len(entries) == 0 {
		t.Fatalf("the keys directory was not written: %v", err)
	}
	// The repaired file is one the runner accepts, and it now names a
	// mirror for its tools.
	c, err := runnerd.LoadConfig(l.Config())
	if err != nil {
		t.Fatalf("the repaired config does not load: %v\n%s", err, s)
	}
	if src := c.ToolSources()["claude-code"]; src.Mirror == "" {
		t.Error("the repaired config still has no mirror")
	}

	// Running it again changes nothing.
	if again, err := l.Upgrade(); err != nil || again {
		t.Errorf("a repaired config was changed again: %v, %v", again, err)
	}

	// A layout that was never set up is left alone: no config, no keys.
	fresh := Layout{Dir: t.TempDir()}
	if changed, err := fresh.Upgrade(); err != nil || changed {
		t.Errorf("Upgrade on a fresh layout = %v, %v, want nothing to do", changed, err)
	}
	if _, err := os.Stat(fresh.Config()); !os.IsNotExist(err) {
		t.Error("Upgrade wrote a config where none existed")
	}
	if _, err := os.Stat(fresh.keys()); !os.IsNotExist(err) {
		t.Error("Upgrade wrote keys where none were asked for")
	}
}

// TestUpgradeThenSavingTheDenyList is hcc-7mj1 end to end on the local
// layout: a runner.yaml from before the deny list path existed gains it
// on Upgrade, and saving the settings then writes the deny list next to
// the config - the path the runner reads for every job - instead of
// failing on the Linux default path, which does not exist on a Mac.
func TestUpgradeThenSavingTheDenyList(t *testing.T) {
	skipWindowsLocal(t, "Upgrade repairs a vz runner.yaml with Unix socket paths")
	l := Layout{Dir: t.TempDir()}
	if err := os.WriteFile(l.Config(), []byte(oldLocalConfig(l)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Upgrade(); err != nil {
		t.Fatal(err)
	}
	c, err := runnerd.LoadConfig(l.Config())
	if err != nil {
		t.Fatal(err)
	}
	if c.ToolsDenyFile != l.toolsDeny() {
		t.Fatalf("toolsDenyFile = %q, want the local layout's %q", c.ToolsDenyFile, l.toolsDeny())
	}
	s := c.Settings()
	s.ToolsDeny = []string{"tree"}
	bounds := runnerd.SettingsBounds{MaxConcurrent: 8, MaxPluginVMs: 8, MaxDiskMiB: 16384}
	if err := runnerd.ApplySettings(l.Config(), s, bounds); err != nil {
		t.Fatal(err)
	}
	// What was saved comes back the way the runner reads it: from the
	// file the config names, next to the config.
	c2, err := runnerd.LoadConfig(l.Config())
	if err != nil {
		t.Fatal(err)
	}
	if got := c2.Settings().ToolsDeny; !slices.Equal(got, []string{"tree"}) {
		t.Errorf("ToolsDeny = %v, want [tree]", got)
	}
	data, err := os.ReadFile(l.toolsDeny())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "tree") {
		t.Errorf("the deny file holds %q", data)
	}

	// A path the admin set stays: Upgrade does not move it, and saving
	// writes the list where the admin pointed.
	custom := Layout{Dir: t.TempDir()}
	customPath := filepath.Join(custom.Dir, "my-deny")
	cfg := oldLocalConfig(custom) + "toolsDenyFile: " + customPath + "\n"
	if err := os.WriteFile(custom.Config(), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := custom.Upgrade(); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(custom.Config())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "toolsDenyFile: "+customPath) {
		t.Errorf("the admin's deny path was changed:\n%s", data)
	}
	c3, err := runnerd.LoadConfig(custom.Config())
	if err != nil {
		t.Fatal(err)
	}
	if c3.ToolsDenyFile != customPath {
		t.Errorf("toolsDenyFile = %q, want the admin's %q", c3.ToolsDenyFile, customPath)
	}
}
