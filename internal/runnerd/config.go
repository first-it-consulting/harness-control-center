// Package runnerd is the runner daemon: it exposes a runner.Runner over
// HTTP on a Unix socket that only the runner's user can open (ADR-0003),
// and provides the matching client.
package runnerd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/first-it-consulting/harness-control-center/internal/budget"
	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox/firecracker"
	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

// DefaultSocket is where the daemon listens unless configured otherwise.
const DefaultSocket = "/run/hcc/runner.sock"

// Config is the daemon configuration file (runner.yaml).
type Config struct {
	// Target is this runner's name as used in spec.target.
	Target        string `yaml:"target"`
	MaxConcurrent int    `yaml:"maxConcurrent"`
	// RunnerUser is the system user the daemon runs as; it is the only
	// user hcc-helper accepts calls from.
	RunnerUser string `yaml:"runnerUser"`
	Socket     string `yaml:"socket"`
	// SocketGroup, if set, may also use the socket (mode 0660): operators
	// in this group can drive the runner without being the runner user.
	SocketGroup string `yaml:"socketGroup"`
	// StateDir holds per-job console logs.
	StateDir string `yaml:"stateDir"`
	// Provider is the sandbox provider: "firecracker" (Linux, the
	// default) or "vz" (macOS, ADR-0016).
	Provider    string                 `yaml:"provider"`
	Firecracker FirecrackerConfig      `yaml:"firecracker"`
	VZ          VZConfig               `yaml:"vz"`
	Images      map[string]ImageConfig `yaml:"images"`
	// Network enables network access for harnesses that are granted it;
	// without it, such harnesses are rejected.
	Network *NetworkSection `yaml:"network"`
	// Credentials is the credential broker's store (see
	// internal/credentials). Root-owned, readable by the runner's group
	// only; re-read for every job.
	Credentials string `yaml:"credentials"`
	// Pricing gives models a price in USD per million tokens, so that
	// budget.maxCostUSD can be enforced for them.
	Pricing map[string]budget.Price `yaml:"pricing"`
	// MaxDiskMiB bounds a harness's spec.sandbox.diskMiB: each job's disk
	// is reserved on the jail filesystem, and its results are stored in
	// stateDir.
	MaxDiskMiB int `yaml:"maxDiskMiB"`
	// Retention bounds the finished jobs kept in stateDir (record,
	// console log and results each).
	Retention Retention `yaml:"retention"`
	// MinScheduleInterval bounds how often a cron schedule may run (a Go
	// duration, default "15m", at least "1m").
	MinScheduleInterval string `yaml:"minScheduleInterval"`
	// ApprovalTimeout bounds how long a gated request waits for a human
	// (a Go duration, default "30m", between "1m" and "24h").
	ApprovalTimeout string `yaml:"approvalTimeout"`
	// ContactTimeout pauses every schedule when nobody contacted the
	// runner for that long (a Go duration between "1h" and "8760h",
	// default "72h"; "off" never pauses).
	ContactTimeout string `yaml:"contactTimeout"`
	// MaxPluginVMs bounds the plugin sandboxes running at once
	// (ADR-0013; default 2, 0..64). They have VM identities of their own,
	// so plugins never take a job's slot.
	MaxPluginVMs *int `yaml:"maxPluginVMs"`
	// ToolsDenyFile is the admin's tool deny list (ADR-0026): the package
	// names in it are refused for every agent on this runner, whatever a
	// harness asks for. Empty means DefaultToolsDenyFile. The runner reads
	// it again for every job; only whoever may write this file changes it
	// (the settings path, as root on a server or as the user on a Mac).
	ToolsDenyFile string `yaml:"toolsDenyFile,omitempty"`
}

// DefaultToolsDenyFile is the deny list's home on a server.
const DefaultToolsDenyFile = runner.DefaultToolsDenyFile

// PluginVMs is MaxPluginVMs with its default.
func (c *Config) PluginVMs() int {
	if c.MaxPluginVMs == nil {
		return 2
	}
	return *c.MaxPluginVMs
}

// VMSlots is the number of VM identities (and sandbox links): one per
// job that may run at once and one per plugin sandbox.
func (c *Config) VMSlots() int { return c.MaxConcurrent + c.PluginVMs() }

// ContactWait is ContactTimeout parsed (valid after LoadConfig; 0 for
// "off").
func (c *Config) ContactWait() time.Duration {
	d, _ := time.ParseDuration(c.ContactTimeout)
	return d
}

// ApprovalWait is ApprovalTimeout parsed (valid after LoadConfig).
func (c *Config) ApprovalWait() time.Duration {
	d, _ := time.ParseDuration(c.ApprovalTimeout)
	return d
}

// ScheduleInterval is MinScheduleInterval parsed (valid after
// LoadConfig).
func (c *Config) ScheduleInterval() time.Duration {
	d, _ := time.ParseDuration(c.MinScheduleInterval)
	return d
}

// Retention defaults.
const (
	DefaultRetentionJobs = 1000
	DefaultRetentionAge  = 30 * 24 * time.Hour
)

// Retention says how many finished jobs to keep, and for how long.
type Retention struct {
	MaxJobs int `yaml:"maxJobs"`
	// MaxAge is a Go duration such as "720h".
	MaxAge string `yaml:"maxAge"`
}

// Age is MaxAge parsed (valid after LoadConfig).
func (r Retention) Age() time.Duration {
	d, _ := time.ParseDuration(r.MaxAge)
	return d
}

// NetworkSection configures sandbox links and the egress proxy.
type NetworkSection struct {
	// Subnet is an IPv4 range reserved for sandbox links (one /30 each).
	Subnet    string `yaml:"subnet"`
	ProxyPort int    `yaml:"proxyPort"`
}

// NetworkConfig returns the Firecracker sandbox network configuration, or
// nil when networking is not configured (or not Firecracker's: vz
// sandboxes have no network device, see ProxyPort).
func (c *Config) NetworkConfig() (*firecracker.NetworkConfig, error) {
	if c.Network == nil || c.IsVZ() {
		return nil, nil
	}
	subnet, err := netip.ParsePrefix(c.Network.Subnet)
	if err != nil {
		return nil, fmt.Errorf("runnerd: network.subnet: %w", err)
	}
	nc := &firecracker.NetworkConfig{Subnet: subnet, ProxyPort: c.Network.ProxyPort}
	if nc.ProxyPort == 0 {
		nc.ProxyPort = 3128
	}
	if err := nc.Validate(c.VMSlots()); err != nil {
		return nil, fmt.Errorf("runnerd: %w", err)
	}
	return nc, nil
}

// FirecrackerConfig configures the Firecracker sandbox provider.
type FirecrackerConfig struct {
	// ToolsMaxBytes caps the per-job tools.ext4 the runner stages (ADR-0026);
	// the helper's own root-owned configuration, never the caller's.
	ToolsMaxBytes int64 `yaml:"toolsMaxBytes,omitempty"`
	// Helper is the root-owned hcc-helper the runner calls through sudo.
	Helper      string `yaml:"helper"`
	Jailer      string `yaml:"jailer"`
	Firecracker string `yaml:"firecracker"`
	// ChrootBase holds the jails. It must be owned by root and writable
	// only by root, up to "/": hcc-helper creates every jail itself.
	ChrootBase string `yaml:"chrootBase"`
	// StagingDir is the runner's own directory where it prepares VM files
	// for hcc-helper to copy into a jail.
	StagingDir string `yaml:"stagingDir"`
	ImageRoot  string `yaml:"imageRoot"`
	// UID and GID are the first of maxConcurrent IDs; each running VM
	// gets its own.
	UID int `yaml:"uid"`
	GID int `yaml:"gid"`
}

// VZConfig configures the vz sandbox provider (macOS, ADR-0016). It needs
// no privileges: the runner's user owns everything.
type VZConfig struct {
	// StagingDir is the runner's own directory for each run's files.
	StagingDir string `yaml:"stagingDir"`
	// ImageRoot holds the images (kernel, root file systems, catalogs).
	ImageRoot string `yaml:"imageRoot"`
	// BuildScript is the repository's image build (hack/vz/build-images.sh,
	// ADR-0016) this runner updates with. Without it the runner cannot
	// update over its API and the update door answers 501.
	BuildScript string `yaml:"buildScript"`
}

// Providers.
const (
	ProviderFirecracker = "firecracker"
	ProviderVZ          = "vz"
)

// IsVZ reports whether the runner uses the vz provider.
func (c *Config) IsVZ() bool { return c.Provider == ProviderVZ }

// ImageRoot is the configured provider's image directory.
func (c *Config) ImageRoot() string {
	if c.IsVZ() {
		return c.VZ.ImageRoot
	}
	return c.Firecracker.ImageRoot
}

// ProxyPort is the guest's proxy port with network access (default 3128).
func (c *Config) ProxyPort() int {
	if c.Network == nil || c.Network.ProxyPort == 0 {
		return 3128
	}
	return c.Network.ProxyPort
}

// ToolSources maps each image to its on-demand source, for the images
// that name one.
func (c *Config) ToolSources() map[string]tools.Source {
	out := map[string]tools.Source{}
	for name, img := range c.Images {
		if img.Tools == nil || img.Tools.Mirror == "" {
			continue
		}
		out[name] = tools.Source{Mirror: img.Tools.Mirror, Repos: img.Tools.Repos, Arch: img.Tools.Arch, Keys: img.Tools.Keys}
	}
	return out
}

// Catalogs loads the images' tool catalogs, by image name.

// Catalogs parses each image's package list into a catalog (ADR-0010).
func (c *Config) Catalogs() (map[string]*tools.Catalog, error) {
	out := map[string]*tools.Catalog{}
	for name, img := range c.Images {
		if img.Tools == nil {
			continue
		}
		f, err := os.Open(img.Tools.Packages)
		if err != nil {
			return nil, fmt.Errorf("runnerd: image %s: %w", name, err)
		}
		cat, err := tools.Parse(f)
		_ = f.Close() // read-only
		if err != nil {
			return nil, fmt.Errorf("runnerd: image %s: %w", name, err)
		}
		out[name] = cat
	}
	return out, nil
}

// ImageConfig is one bootable image.
type ImageConfig struct {
	Kernel string `yaml:"kernel"`
	RootFS string `yaml:"rootfs"`
	// Tools, if set, is the image's tool catalog (ADR-0010).
	Tools *ToolsConfig `yaml:"tools"`
}

// ToolsConfig is an image's tool catalog, built by install-runner.sh.
type ToolsConfig struct {
	// Drive is the read-only ext4 image holding the package files.
	Drive string `yaml:"drive"`
	// Packages is the package list (see internal/tools).
	Packages string `yaml:"packages"`
	// Mirror is the https root on-demand packages are fetched from, up to
	// and including the release directory the repositories hang under, and
	// Keys the directory holding the public keys their index signatures
	// are checked against. Both optional: without them a harness may only
	// install what the catalog offers.
	Mirror string `yaml:"mirror,omitempty"`
	// Repos are the repositories to try, in order (ADR-0027). One host is
	// pinned in Mirror for all of them, so a second repository cannot move
	// the fetch to another host.
	Repos []string `yaml:"repos,omitempty"`
	// Arch is the architecture segment of a package directory; empty
	// means the runner's default.
	Arch string `yaml:"arch,omitempty"`
	Keys string `yaml:"keys,omitempty"`
}

// validateTools checks an image's tool source: a mirror without
// repositories would fetch nothing, and a repository or architecture that
// is not a plain directory name could carry a path into a fetch URL.
func (t *ToolsConfig) validateTools(image string) error {
	if t.Mirror == "" {
		if len(t.Repos) > 0 || t.Arch != "" {
			return fmt.Errorf("runnerd: image %s: repos and arch need a mirror", image)
		}
		return nil
	}
	if len(t.Repos) == 0 {
		return fmt.Errorf("runnerd: image %s: mirror needs at least one repository", image)
	}
	seen := map[string]bool{}
	for _, r := range t.Repos {
		if !tools.ValidRepo(r) {
			return fmt.Errorf("runnerd: image %s: %q is not a repository name", image, r)
		}
		if seen[r] {
			return fmt.Errorf("runnerd: image %s: repository %q is listed twice", image, r)
		}
		seen[r] = true
	}
	if t.Arch != "" && !tools.ValidArch(t.Arch) {
		return fmt.Errorf("runnerd: image %s: %q is not an architecture", image, t.Arch)
	}
	return nil
}

var (
	targetRe    = regexp.MustCompile(`^(local|server:[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)$`)
	unixNameRe  = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	imageNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,127}$`)
)

// LoadConfig reads, defaults and validates a config file. Like harness
// files, unknown fields are errors.
func LoadConfig(path string) (*Config, error) {
	f, err := os.Open(path) //nolint:gosec // the operator chooses the config file
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes))
	if err != nil {
		return nil, err
	}
	return parseConfig(data, path)
}

// maxConfigBytes bounds runner.yaml.
const maxConfigBytes = 1 << 20

// parseConfig decodes, defaults and validates runner.yaml's contents
// (read from path, which only names it in errors).
func parseConfig(data []byte, path string) (*Config, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var c Config
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("runnerd: %s: %w", path, err)
	}
	if c.Target == "" {
		c.Target = "local"
	}
	if c.MaxConcurrent == 0 {
		c.MaxConcurrent = 1
	}
	if c.Socket == "" {
		c.Socket = DefaultSocket
	}
	if c.Provider == "" {
		c.Provider = ProviderFirecracker
	}
	if c.MaxDiskMiB == 0 {
		c.MaxDiskMiB = runner.DefaultMaxDiskMiB
	}
	if c.Retention.MaxJobs == 0 {
		c.Retention.MaxJobs = DefaultRetentionJobs
	}
	if c.Retention.MaxAge == "" {
		c.Retention.MaxAge = DefaultRetentionAge.String()
	}
	if c.ApprovalTimeout == "" {
		c.ApprovalTimeout = runner.DefaultApprovalTimeout.String()
	}
	if c.MinScheduleInterval == "" {
		c.MinScheduleInterval = runner.DefaultMinScheduleInterval.String()
	}
	if c.ContactTimeout == "" {
		c.ContactTimeout = runner.DefaultContactTimeout.String()
	}
	if c.ToolsDenyFile == "" {
		c.ToolsDenyFile = DefaultToolsDenyFile
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// Validate checks the configuration, but not the files it names; see
// CheckFiles.
func (c *Config) Validate() error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if !targetRe.MatchString(c.Target) {
		add("target must be \"local\" or \"server:<name>\", got %q", c.Target)
	}
	if c.MaxConcurrent < 1 || c.MaxConcurrent > 64 {
		add("maxConcurrent must be between 1 and 64")
	}
	if !unixNameRe.MatchString(c.RunnerUser) || c.RunnerUser == "root" {
		add("runnerUser must name a non-root user, got %q", c.RunnerUser)
	}
	if c.SocketGroup != "" && (!unixNameRe.MatchString(c.SocketGroup) || c.SocketGroup == "root") {
		add("socketGroup must name a non-root group, got %q", c.SocketGroup)
	}
	paths := map[string]string{"socket": c.Socket, "stateDir": c.StateDir, "toolsDenyFile": c.ToolsDenyFile}
	switch c.Provider {
	case ProviderFirecracker:
		if within(c.Firecracker.StagingDir, c.Firecracker.ChrootBase) || within(c.StateDir, c.Firecracker.ChrootBase) {
			add("firecracker.chrootBase must not be inside a runner-owned directory")
		}
		for k, v := range map[string]string{
			"firecracker.jailer": c.Firecracker.Jailer, "firecracker.firecracker": c.Firecracker.Firecracker,
			"firecracker.chrootBase": c.Firecracker.ChrootBase, "firecracker.imageRoot": c.Firecracker.ImageRoot,
			"firecracker.helper": c.Firecracker.Helper, "firecracker.stagingDir": c.Firecracker.StagingDir,
		} {
			paths[k] = v
		}
		if c.Firecracker.UID <= 0 || c.Firecracker.GID <= 0 {
			add("firecracker.uid and firecracker.gid must be non-root")
		}
		if c.VZ != (VZConfig{}) {
			add("the vz section is only for provider vz")
		}
	case ProviderVZ:
		paths["vz.stagingDir"], paths["vz.imageRoot"] = c.VZ.StagingDir, c.VZ.ImageRoot
		if c.VZ.BuildScript != "" {
			// The runner executes this path: it must be absolute, the
			// runner's user's own, and not writable by anyone else.
			if !filepath.IsAbs(c.VZ.BuildScript) {
				add("vz.buildScript must be an absolute path")
			} else if err := checkOwnedBySelf(c.VZ.BuildScript); err != nil {
				add("vz.buildScript: %s", err)
			} else if st, err := os.Stat(c.VZ.BuildScript); err != nil {
				add("vz.buildScript: %s", err)
			} else if st.Mode().Perm()&0o022 != 0 {
				add("vz.buildScript is world-writable")
			}
		}
		if c.Firecracker != (FirecrackerConfig{}) {
			add("the firecracker section is only for provider firecracker")
		}
		// Only the runner's own user may use its socket: there is no
		// operator group on a personal computer.
		if c.SocketGroup != "" {
			add("socketGroup is not supported with provider vz")
		}
		if c.Network != nil && c.Network.Subnet != "" {
			add("network.subnet is not used with provider vz (its sandboxes have no network device)")
		}
	default:
		add("provider must be %q or %q, got %q", ProviderFirecracker, ProviderVZ, c.Provider)
	}
	for name, p := range paths {
		if !cleanAbs(p) {
			add("%s must be a clean absolute path, got %q", name, p)
		}
	}
	if len(c.Images) == 0 {
		add("at least one image is required")
	}
	for name, img := range c.Images {
		if !imageNameRe.MatchString(name) {
			add("invalid image name %q", name)
		}
		files := map[string]string{"kernel": img.Kernel, "rootfs": img.RootFS}
		if img.Tools != nil {
			files["tools.drive"], files["tools.packages"] = img.Tools.Drive, img.Tools.Packages
			if err := img.Tools.validateTools(name); err != nil {
				add("%s", err)
			}
		}
		for what, p := range files {
			if !cleanAbs(p) || !within(c.ImageRoot(), p) {
				add("images.%s.%s must be an absolute path inside %s.imageRoot, got %q", name, what, c.Provider, p)
			}
		}
	}
	if c.Retention.MaxJobs < 1 || c.Retention.MaxJobs > 1_000_000 {
		add("retention.maxJobs must be between 1 and 1000000")
	}
	if d, err := time.ParseDuration(c.Retention.MaxAge); err != nil || d < time.Hour || d > 10*365*24*time.Hour {
		add("retention.maxAge must be a duration between 1h and 87600h, got %q", c.Retention.MaxAge)
	}
	if d, err := time.ParseDuration(c.ApprovalTimeout); err != nil || d < time.Minute || d > 24*time.Hour {
		add("approvalTimeout must be a duration between 1m and 24h, got %q", c.ApprovalTimeout)
	}
	if n := c.PluginVMs(); n < 0 || n > 64 {
		add("maxPluginVMs must be between 0 and 64")
	}
	if d, err := time.ParseDuration(c.ContactTimeout); c.ContactTimeout != "off" && (err != nil || d < time.Hour || d > 8760*time.Hour) {
		add("contactTimeout must be \"off\" or a duration between 1h and 8760h, got %q", c.ContactTimeout)
	}
	if d, err := time.ParseDuration(c.MinScheduleInterval); err != nil || d < time.Minute || d > 24*time.Hour {
		add("minScheduleInterval must be a duration between 1m and 24h, got %q", c.MinScheduleInterval)
	}
	if c.MaxDiskMiB < 1 || c.MaxDiskMiB > sandbox.MaxDiskMiB {
		add("maxDiskMiB must be between 1 and %d", sandbox.MaxDiskMiB)
	}
	if p := c.ProxyPort(); p < 1 || p > 65535 {
		add("network.proxyPort must be between 1 and 65535")
	}
	if _, err := c.NetworkConfig(); err != nil {
		errs = append(errs, err)
	}
	for model, p := range c.Pricing {
		if !validPrice(p.InputPerMTok) || !validPrice(p.OutputPerMTok) {
			add("pricing for %q must be between 0 and 10000 USD per million tokens", model)
		}
	}
	if c.Credentials != "" {
		if !cleanAbs(c.Credentials) {
			add("credentials must be a clean absolute path, got %q", c.Credentials)
		}
		if c.Network == nil {
			add("credentials need a network section (they travel through the egress proxy)")
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("runnerd: invalid config: %w", err)
	}
	return nil
}

// CheckFiles verifies the binaries that run as root (through sudo).
// Whoever can modify one can become root, so each must be owned by root
// and writable by nobody else.
//
// With provider vz nothing runs as root: the files must belong to the
// runner's user (or root) and be writable by nobody else.
//
// The keys a fetched tool's index is checked against are checked the same
// way, on both providers: see checkKeyDir.
func (c *Config) CheckFiles() error {
	var errs []error
	check := checkRootOwned
	if c.IsVZ() {
		check = checkOwnedBySelf
	} else {
		for _, p := range []string{c.Firecracker.Helper, c.Firecracker.Jailer, c.Firecracker.Firecracker} {
			if err := checkRootOwned(p); err != nil {
				errs = append(errs, err)
			}
		}
	}
	// What an image offers as tools is root's decision (on Linux).
	for _, img := range c.Images {
		if img.Tools != nil {
			for _, p := range []string{img.Tools.Drive, img.Tools.Packages} {
				if err := check(p); err != nil {
					errs = append(errs, err)
				}
			}
			// The keys the on-demand index is checked against are the trust
			// anchor of that path (ADR-0026), so they get their own check:
			// whoever can write one signs an index of their own.
			if img.Tools.Keys != "" {
				if err := checkKeyDir(img.Tools.Keys); err != nil {
					errs = append(errs, err)
				}
			}
		}
	}
	// The runner must not be able to change where secrets go (on Linux),
	// and nobody else may read them.
	if c.Credentials != "" {
		if err := check(c.Credentials); err != nil {
			errs = append(errs, err)
		} else if err := checkNotWorldReadable(c.Credentials); err != nil {
			errs = append(errs, err)
		}
	}
	// The deny list is a brake, so whoever can write it can lift one. It is
	// checked on every provider, including vz where nothing runs as root:
	// owned by root or the runner's own user, and writable by nobody else.
	// A file that is not there means an empty list (a fresh host).
	if err := checkDenyFile(c.ToolsDenyFile, c.RunnerUser); err != nil {
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("runnerd: %w", err)
	}
	return nil
}

func cleanAbs(p string) bool { return filepath.IsAbs(p) && filepath.Clean(p) == p }

func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
