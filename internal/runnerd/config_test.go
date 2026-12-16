package runnerd

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const goodConfig = `
target: server:hcc-dev
maxConcurrent: 2
runnerUser: hcc-runner
socket: /run/hcc/runner.sock
socketGroup: hcc
stateDir: /var/lib/hcc/state
firecracker:
  helper: /usr/local/lib/hcc/hcc-helper
  jailer: /usr/local/lib/hcc/jailer
  firecracker: /usr/local/lib/hcc/firecracker
  chrootBase: /var/lib/hcc-jails
  stagingDir: /var/lib/hcc/staging
  imageRoot: /var/lib/hcc/images
  uid: 64000
  gid: 64000
images:
  base:
    kernel: /var/lib/hcc/images/base/vmlinux
    rootfs: /var/lib/hcc/images/base/rootfs.ext4
`

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "runner.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths")
	}
	c, err := LoadConfig(writeConfig(t, goodConfig))
	if err != nil {
		t.Fatal(err)
	}
	if c.Target != "server:hcc-dev" || c.MaxConcurrent != 2 || c.Images["base"].Kernel != "/var/lib/hcc/images/base/vmlinux" {
		t.Errorf("config = %+v", c)
	}

	minimal := strings.Replace(goodConfig, "target: server:hcc-dev\nmaxConcurrent: 2\n", "", 1)
	minimal = strings.Replace(minimal, "socket: /run/hcc/runner.sock\nsocketGroup: hcc\n", "", 1)
	c, err = LoadConfig(writeConfig(t, minimal))
	if err != nil {
		t.Fatal(err)
	}
	if c.ContactWait() != 72*time.Hour {
		t.Errorf("default contactTimeout = %s", c.ContactWait())
	}
	if off, err := LoadConfig(writeConfig(t, goodConfig+"contactTimeout: \"off\"\n")); err != nil || off.ContactWait() != 0 {
		t.Errorf("contactTimeout off: %v, %v", err, off)
	}
	if c.Target != "local" || c.MaxConcurrent != 1 || c.Socket != DefaultSocket || c.MaxDiskMiB != 8192 ||
		c.Retention.MaxJobs != 1000 || c.Retention.Age() != 30*24*time.Hour {
		t.Errorf("defaults = %+v", c)
	}
}

func TestLoadConfigRejects(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths")
	}
	tests := map[string]struct{ old, new, want string }{
		"unknown field":       {"maxConcurrent: 2", "maxConcurent: 2", "not found"},
		"bad target":          {"server:hcc-dev", "cloud", "target"},
		"relative path":       {"/var/lib/hcc-jails", "jails", "chrootBase"},
		"jails in runner dir": {"/var/lib/hcc-jails", "/var/lib/hcc/staging/jails", "must not be inside a runner-owned"},
		"no helper":           {"  helper: /usr/local/lib/hcc/hcc-helper\n", "", "firecracker.helper"},
		"unclean path":        {"/var/lib/hcc/state", "/var/lib/hcc/../state", "stateDir"},
		"image outside root":  {"/var/lib/hcc/images/base/rootfs.ext4", "/etc/shadow", "inside firecracker.imageRoot"},
		"root uid":            {"uid: 64000", "uid: 0", "non-root"},
		"too many concurrent": {"maxConcurrent: 2", "maxConcurrent: 1000", "maxConcurrent"},
		"root runner":         {"runnerUser: hcc-runner", "runnerUser: root", "runnerUser"},
		"no runner user":      {"runnerUser: hcc-runner\n", "", "runnerUser"},
		"root socket group":   {"socketGroup: hcc", "socketGroup: root", "socketGroup"},
		"relative helper":     {"/usr/local/lib/hcc/hcc-helper", "hcc-helper", "firecracker.helper"},
		"disk limit too big":  {"maxConcurrent: 2", "maxConcurrent: 2\nmaxDiskMiB: 999999999", "maxDiskMiB"},
		"negative disk limit": {"maxConcurrent: 2", "maxConcurrent: 2\nmaxDiskMiB: -1", "maxDiskMiB"},
		"retention too short": {"maxConcurrent: 2", "maxConcurrent: 2\nretention: {maxAge: 5m}", "retention.maxAge"},
		"retention garbage":   {"maxConcurrent: 2", "maxConcurrent: 2\nretention: {maxAge: forever}", "retention.maxAge"},
		"retention no jobs":   {"maxConcurrent: 2", "maxConcurrent: 2\nretention: {maxJobs: -3}", "retention.maxJobs"},
		"tools outside root":  {"rootfs.ext4\n", "rootfs.ext4\n    tools: {drive: /tmp/tools.ext4, packages: /var/lib/hcc/images/base/tools.txt}\n", "tools.drive"},
		"contact too short":   {"maxConcurrent: 2", "maxConcurrent: 2\ncontactTimeout: 30m", "contactTimeout"},
		"contact garbage":     {"maxConcurrent: 2", "maxConcurrent: 2\ncontactTimeout: never", "contactTimeout"},
		"tools half set":      {"rootfs.ext4\n", "rootfs.ext4\n    tools: {drive: /var/lib/hcc/images/base/tools.ext4}\n", "tools.packages"},
		// The mirror's repositories (ADR-0027): a mirror with none would
		// fetch nothing, and a name that is not a plain directory name
		// could carry a path into the fetch URL.
		"mirror without repos": {"rootfs.ext4\n", "rootfs.ext4\n    tools: {drive: /var/lib/hcc/images/base/tools.ext4, packages: /var/lib/hcc/images/base/tools.txt, mirror: https://dl-cdn.alpinelinux.org/alpine/v3.24}\n", "at least one repository"},
		"repos without mirror": {"rootfs.ext4\n", "rootfs.ext4\n    tools: {drive: /var/lib/hcc/images/base/tools.ext4, packages: /var/lib/hcc/images/base/tools.txt, repos: [main]}\n", "need a mirror"},
		"repo is a path":       {"rootfs.ext4\n", "rootfs.ext4\n    tools: {drive: /var/lib/hcc/images/base/tools.ext4, packages: /var/lib/hcc/images/base/tools.txt, mirror: https://m.example/a, repos: [../etc]}\n", "not a repository name"},
		"repo is not lower":    {"rootfs.ext4\n", "rootfs.ext4\n    tools: {drive: /var/lib/hcc/images/base/tools.ext4, packages: /var/lib/hcc/images/base/tools.txt, mirror: https://m.example/a, repos: [Main]}\n", "not a repository name"},
		"repo listed twice":    {"rootfs.ext4\n", "rootfs.ext4\n    tools: {drive: /var/lib/hcc/images/base/tools.ext4, packages: /var/lib/hcc/images/base/tools.txt, mirror: https://m.example/a, repos: [main, main]}\n", "listed twice"},
		"arch is a path":       {"rootfs.ext4\n", "rootfs.ext4\n    tools: {drive: /var/lib/hcc/images/base/tools.ext4, packages: /var/lib/hcc/images/base/tools.txt, mirror: https://m.example/a, repos: [main], arch: ../../etc}\n", "not an architecture"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := LoadConfig(writeConfig(t, strings.Replace(goodConfig, tt.old, tt.new, 1)))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
		})
	}
	if _, err := LoadConfig(writeConfig(t, "target: local\nrunnerUser: hcc-runner\n")); err == nil || !strings.Contains(err.Error(), "at least one image") {
		t.Errorf("empty config: %v", err)
	}
}

func TestCheckFilesRequiresRootOwnedBinaries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX ownership")
	}
	// A binary in the user's temp dir is not root-owned (unless the test
	// runs as root), so the daemon must refuse it.
	if os.Getuid() == 0 {
		t.Skip("running as root")
	}
	bin := filepath.Join(t.TempDir(), "jailer")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &Config{Firecracker: FirecrackerConfig{Helper: bin, Jailer: bin, Firecracker: bin}}
	if err := c.CheckFiles(); err == nil || !strings.Contains(err.Error(), "owned by root") {
		t.Errorf("CheckFiles = %v, want owned-by-root error", err)
	}
	// /bin/sh's path is root-owned and not group/other-writable everywhere
	// we run.
	c = &Config{Firecracker: FirecrackerConfig{Helper: "/bin/sh", Jailer: "/bin/sh", Firecracker: "/bin/sh"}}
	if err := c.CheckFiles(); err != nil {
		t.Errorf("CheckFiles(/bin/sh) = %v", err)
	}
}

func TestCatalogs(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.txt")
	bad := filepath.Join(dir, "bad.txt")
	if err := os.WriteFile(good, []byte("make 4.4.1-r2 make-4.4.1-r2.apk\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte("make 4.4.1-r2 ../make.apk\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &Config{Images: map[string]ImageConfig{
		"base":        {},
		"claude-code": {Tools: &ToolsConfig{Drive: "/x/tools.ext4", Packages: good}},
	}}
	cats, err := c.Catalogs()
	if err != nil {
		t.Fatal(err)
	}
	if len(cats) != 1 || cats["base"] != nil || len(cats["claude-code"].Packages()) != 1 {
		t.Errorf("catalogs = %v", cats)
	}
	c.Images["claude-code"] = ImageConfig{Tools: &ToolsConfig{Drive: "/x/tools.ext4", Packages: bad}}
	if _, err := c.Catalogs(); err == nil {
		t.Error("a malformed package list was loaded")
	}
	c.Images["claude-code"] = ImageConfig{Tools: &ToolsConfig{Drive: "/x/tools.ext4", Packages: filepath.Join(dir, "missing")}}
	if _, err := c.Catalogs(); err == nil {
		t.Error("a missing package list was ignored")
	}
}

const vzConfig = `
target: local
runnerUser: alice
socket: /Users/alice/hcc/runner.sock
stateDir: /Users/alice/hcc/state
provider: vz
vz:
  stagingDir: /Users/alice/hcc/staging
  imageRoot: /Users/alice/hcc/images
images:
  base:
    kernel: /Users/alice/hcc/images/kernel/Image
    rootfs: /Users/alice/hcc/images/base/rootfs.ext4
network:
  proxyPort: 3128
`

func TestLoadConfigVZ(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths")
	}
	c, err := LoadConfig(writeConfig(t, vzConfig))
	if err != nil {
		t.Fatal(err)
	}
	if !c.IsVZ() || c.ImageRoot() != "/Users/alice/hcc/images" || c.ProxyPort() != 3128 {
		t.Errorf("config = %+v", c)
	}
	if nc, err := c.NetworkConfig(); nc != nil || err != nil {
		t.Errorf("vz has no sandbox links: %v %v", nc, err)
	}
	if c, err := LoadConfig(writeConfig(t, goodConfig)); err != nil || c.Provider != ProviderFirecracker {
		t.Errorf("default provider: %v %v", c, err)
	}

	for name, tc := range map[string]struct{ old, new, want string }{
		"socket group":        {"provider: vz\n", "provider: vz\nsocketGroup: staff\n", "socketGroup"},
		"firecracker section": {"provider: vz\n", "provider: vz\nfirecracker:\n  uid: 64000\n", "firecracker section"},
		"subnet":              {"  proxyPort: 3128\n", "  proxyPort: 3128\n  subnet: 172.31.0.0/16\n", "network.subnet"},
		"image outside root":  {"/Users/alice/hcc/images/base/rootfs.ext4", "/tmp/rootfs.ext4", "inside vz.imageRoot"},
		"relative staging":    {"stagingDir: /Users/alice/hcc/staging", "stagingDir: staging", "vz.stagingDir"},
		"unknown provider":    {"provider: vz\n", "provider: qemu\n", "provider must be"},
		"bad proxy port":      {"proxyPort: 3128", "proxyPort: 70000", "proxyPort"},
	} {
		doc := strings.Replace(vzConfig, tc.old, tc.new, 1)
		if _, err := LoadConfig(writeConfig(t, doc)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	// A vz section on a Firecracker runner is a mistake too.
	fc := goodConfig + "vz:\n  stagingDir: /x\n"
	if _, err := LoadConfig(writeConfig(t, fc)); err == nil || !strings.Contains(err.Error(), "vz section") {
		t.Errorf("vz section on firecracker: %v", err)
	}
}

func TestCheckFilesVZ(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	dir := t.TempDir() // owner-only
	creds := filepath.Join(dir, "credentials.yaml")
	if err := os.WriteFile(creds, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &Config{Provider: ProviderVZ, Credentials: creds}
	if err := c.CheckFiles(); err != nil {
		t.Errorf("own, private file: %v", err)
	}
	for mode, want := range map[os.FileMode]string{0o620: "writable", 0o604: "readable by others"} {
		if err := os.Chmod(creds, mode); err != nil {
			t.Fatal(err)
		}
		if err := c.CheckFiles(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("mode %o: %v, want %q", mode, err, want)
		}
	}
}

// TestCheckFilesDenyList pins that the runner refuses to start over a deny
// list somebody else could write: it is a brake, so its file is checked on
// every provider, vz included.
func TestCheckFilesDenyList(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	dir := t.TempDir() // owner-only
	file := filepath.Join(dir, "tools-deny")
	c := &Config{Provider: ProviderVZ, ToolsDenyFile: file}
	// Not there yet: a fresh host, an empty brake.
	if err := c.CheckFiles(); err != nil {
		t.Errorf("no deny file: %v", err)
	}
	if err := os.WriteFile(file, []byte("jq\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.CheckFiles(); err != nil {
		t.Errorf("a private file: %v", err)
	}
	if err := os.Chmod(file, 0o664); err != nil { //nolint:gosec // the mode under test
		t.Fatal(err)
	}
	if err := c.CheckFiles(); err == nil || !strings.Contains(err.Error(), "writable") {
		t.Errorf("group writable: %v, want a refusal", err)
	}
	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	c.ToolsDenyFile = link
	if err := c.CheckFiles(); err == nil {
		t.Error("a symlinked deny list was accepted")
	}
}

// The keys an on-demand tool's index is checked against are the trust
// anchor of that path (ADR-0026): a runner that could be talked into
// reading them from somewhere it does not own would install anything.
// toolsWithKeys is a config whose one image has a tool catalog and a keys
// directory holding one key, both under dir.
func toolsWithKeys(t *testing.T, dir string) (*Config, string) {
	t.Helper()
	drive := filepath.Join(dir, "tools.ext4")
	list := filepath.Join(dir, "tools.txt")
	keys := filepath.Join(dir, "tools-keys")
	for p, data := range map[string]string{drive: "ext4", list: "git 2.45.2-r1 git.apk\n"} {
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(keys, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(keys, "alpine.rsa.pub"), []byte("-----BEGIN PUBLIC KEY-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &Config{Provider: ProviderVZ, Images: map[string]ImageConfig{
		"base": {Tools: &ToolsConfig{Drive: drive, Packages: list, Keys: keys}},
	}}
	return c, keys
}

func TestCheckFilesKeys(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX ownership")
	}
	c, _ := toolsWithKeys(t, t.TempDir())
	if err := c.CheckFiles(); err != nil {
		t.Fatalf("our own pinned keys: %v", err)
	}

	for _, tc := range []struct {
		name   string
		mutate func(t *testing.T, keys string)
		want   string
	}{
		{"a group-writable key", func(t *testing.T, k string) { chmod(t, filepath.Join(k, "alpine.rsa.pub"), 0o664) }, "writable"},
		{"a world-writable key", func(t *testing.T, k string) { chmod(t, filepath.Join(k, "alpine.rsa.pub"), 0o602) }, "writable"},
		{"a group-writable directory", func(t *testing.T, k string) { chmod(t, k, 0o775) }, "writable"},
		{"a symlinked key", symlinkKey, "not a regular file"},
		{"a symlinked directory", symlinkDir, "not a directory"},
		{"an empty directory", func(t *testing.T, k string) { remove(t, filepath.Join(k, "alpine.rsa.pub")) }, "holds no keys"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, keys := toolsWithKeys(t, t.TempDir())
			tc.mutate(t, keys)
			if err := c.CheckFiles(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("CheckFiles = %v, want %q", err, tc.want)
			}
		})
	}

	// A keys directory that is not there at all stops the runner rather
	// than leaving on-demand tools unchecked.
	c, _ = toolsWithKeys(t, t.TempDir())
	c.Images["base"].Tools.Keys = filepath.Join(t.TempDir(), "gone")
	if err := c.CheckFiles(); err == nil {
		t.Error("a missing keys directory was accepted")
	}
}

func chmod(t *testing.T, p string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

func remove(t *testing.T, p string) {
	t.Helper()
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
}

// symlinkKey points the one key at a file outside the directory.
func symlinkKey(t *testing.T, keys string) {
	t.Helper()
	target := filepath.Join(filepath.Dir(keys), "elsewhere.pub")
	if err := os.WriteFile(target, []byte("-----BEGIN PUBLIC KEY-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	remove(t, filepath.Join(keys, "alpine.rsa.pub"))
	if err := os.Symlink(target, filepath.Join(keys, "alpine.rsa.pub")); err != nil {
		t.Fatal(err)
	}
}

// symlinkDir makes the keys directory itself a link.
func symlinkDir(t *testing.T, keys string) {
	t.Helper()
	realDir := filepath.Join(filepath.Dir(keys), "real")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realDir, "alpine.rsa.pub"), []byte("-----BEGIN PUBLIC KEY-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	remove(t, filepath.Join(keys, "alpine.rsa.pub"))
	remove(t, keys)
	if err := os.Symlink(realDir, keys); err != nil {
		t.Fatal(err)
	}
}

// The example configuration for a Mac stays valid.
func TestMacOSExampleConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths")
	}
	data, err := os.ReadFile("../../deploy/runner-macos.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	c, err := LoadConfig(writeConfig(t, strings.ReplaceAll(string(data), "ME", "alice")))
	if err != nil {
		t.Fatal(err)
	}
	if !c.IsVZ() || c.Target != "local" || len(c.Images) != 2 {
		t.Errorf("config = %+v", c)
	}
}

// TestToolSourceCarriesTheRepositories: what install-runner.sh writes is
// what the runner fetches from - the release root, the repositories in the
// order they are tried and the architecture (ADR-0026, ADR-0027).
func TestToolSourceCarriesTheRepositories(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths")
	}
	const cfg = `
target: local
runnerUser: hcc-runner
stateDir: /var/lib/hcc/state
firecracker:
  helper: /usr/local/lib/hcc/hcc-helper
  jailer: /usr/local/lib/hcc/jailer
  firecracker: /usr/local/lib/hcc/firecracker
  chrootBase: /var/lib/hcc-jails
  stagingDir: /var/lib/hcc/staging
  imageRoot: /var/lib/hcc/images
  uid: 64000
  gid: 64000
images:
  claude-code:
    kernel: /var/lib/hcc/images/claude-code/vmlinux
    rootfs: /var/lib/hcc/images/claude-code/rootfs.ext4
    tools:
      drive: /var/lib/hcc/images/claude-code/tools.ext4
      packages: /var/lib/hcc/images/claude-code/tools.txt
      mirror: https://dl-cdn.alpinelinux.org/alpine/v3.24
      repos: [main, community]
      arch: x86_64
      keys: /etc/hcc/tools-keys
`
	c, err := LoadConfig(writeConfig(t, cfg))
	if err != nil {
		t.Fatal(err)
	}
	src := c.ToolSources()["claude-code"]
	if src.Mirror != "https://dl-cdn.alpinelinux.org/alpine/v3.24" {
		t.Errorf("mirror = %q", src.Mirror)
	}
	if !slices.Equal(src.Repos, []string{"main", "community"}) {
		t.Errorf("repos = %v, want main then community", src.Repos)
	}
	if src.Arch != "x86_64" || src.Keys != "/etc/hcc/tools-keys" {
		t.Errorf("arch = %q, keys = %q", src.Arch, src.Keys)
	}
	// The root plus a repository is the directory the index is fetched
	// from; one host is pinned for all of them.
	m, err := src.RepoMirror("community")
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Base; got != "https://dl-cdn.alpinelinux.org/alpine/v3.24/community/x86_64" {
		t.Errorf("RepoMirror = %q", got)
	}
}
