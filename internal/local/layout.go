package local

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
)

// Target is the local runner's name in spec.target.
const Target = "local"

// Layout is where the local runner keeps everything: one owner-only
// directory of the user's (~/Library/Application Support/hcc/local).
type Layout struct{ Dir string }

// DefaultLayout is the user's own layout.
func DefaultLayout() (Layout, error) {
	d, err := os.UserConfigDir()
	if err != nil {
		return Layout{}, err
	}
	return Layout{Dir: filepath.Join(d, "hcc", "local")}, nil
}

func (l Layout) path(p ...string) string { return filepath.Join(append([]string{l.Dir}, p...)...) }

// Config is the runner's runner.yaml.
func (l Layout) Config() string { return l.path("runner.yaml") }

// Socket is the runner's socket.
func (l Layout) Socket() string { return l.path("runner.sock") }

// Log is the runner's log, written by launchd.
func (l Layout) Log() string { return l.path("runner.log") }

func (l Layout) images() string       { return l.path("images") }
func (l Layout) kernel() string       { return l.path("images", "kernel", "Image") }
func (l Layout) baseRootFS() string   { return l.path("images", "base", "rootfs.ext4") }
func (l Layout) claudeRootFS() string { return l.path("images", "claude-code", "rootfs.ext4") }
func (l Layout) tools() string        { return l.path("images", "claude-code", "tools.ext4") }
func (l Layout) toolsList() string    { return l.path("images", "claude-code", "tools.txt") }
func (l Layout) keys() string         { return l.path("tools-keys") }
func (l Layout) downloads() string    { return l.path("downloads") }
func (l Layout) installed() string    { return l.path("images", "installed.yaml") }
func (l Layout) credentials() string  { return l.path("credentials.yaml") }

// toolsDeny is the admin's tool deny list (ADR-0026). Nothing runs as root
// here, so it lives in this user's own directory rather than /etc/hcc.
func (l Layout) toolsDeny() string { return l.path("tools-deny") }

// localConfig is the part of runner.yaml (runnerd.Config) the local
// runner sets.
type localConfig struct {
	Target        string                `yaml:"target"`
	MaxConcurrent int                   `yaml:"maxConcurrent"`
	RunnerUser    string                `yaml:"runnerUser"`
	Socket        string                `yaml:"socket"`
	StateDir      string                `yaml:"stateDir"`
	Provider      string                `yaml:"provider"`
	VZ            runnerd.VZConfig      `yaml:"vz"`
	Images        map[string]localImage `yaml:"images"`
	Network       localNetwork          `yaml:"network"`
	Credentials   string                `yaml:"credentials"`
	ToolsDenyFile string                `yaml:"toolsDenyFile"`
}

type localNetwork struct {
	ProxyPort int `yaml:"proxyPort"`
}

type localImage struct {
	Kernel string               `yaml:"kernel"`
	RootFS string               `yaml:"rootfs"`
	Tools  *runnerd.ToolsConfig `yaml:"tools,omitempty"`
}

// runnerConfig is the local runner's runner.yaml: provider vz, this
// user, everything inside the layout, and an empty credential store the
// Control Center fills (ADR-0017).
func (l Layout) runnerConfig() (*localConfig, error) {
	u, err := user.Current()
	if err != nil {
		return nil, err
	}
	images := map[string]localImage{
		"base":        {Kernel: l.kernel(), RootFS: l.baseRootFS()},
		"claude-code": {Kernel: l.kernel(), RootFS: l.claudeRootFS()},
	}
	if _, err := os.Stat(l.toolsList()); err == nil {
		// The catalog the image was built with, and the mirror the rest
		// comes from (ADR-0026, ADR-0027). The keys are this build's own,
		// written next to them by writeConfig.
		cc := images["claude-code"]
		cc.Tools = &runnerd.ToolsConfig{
			Drive:    l.tools(),
			Packages: l.toolsList(),
			Mirror:   mirrorURL(),
			Repos:    mirrorRepos,
			Arch:     mirrorArch,
			Keys:     l.keys(),
		}
		images["claude-code"] = cc
	}
	return &localConfig{
		Target:        Target,
		MaxConcurrent: 2,
		RunnerUser:    u.Username,
		Socket:        l.Socket(),
		StateDir:      l.path("state"),
		Provider:      "vz",
		VZ:            runnerd.VZConfig{StagingDir: l.path("staging"), ImageRoot: l.images(), BuildScript: buildScriptFromBinary()},
		Images:        images,
		Network:       localNetwork{ProxyPort: 3128},
		Credentials:   l.credentials(),
		ToolsDenyFile: l.toolsDeny(),
	}, nil
}

const configHeader = `# The local runner on this Mac (ADR-0016): VMs of Apple's Virtualization
# framework, run by this user; nothing runs as root. Written by
# "hcc local up"; change it in the Control Center.
`

// writeConfig writes runner.yaml unless one exists (the user's settings
// win), then checks it as the runner will.
func (l Layout) writeConfig() (created bool, err error) {
	// The pinned Alpine keys, whatever the config says: they are pinned by
	// this binary, and the runner reads them from here to check the mirror's
	// index signatures (ADR-0026).
	if err := writeAlpineKeys(l.keys()); err != nil {
		return false, err
	}
	if _, err := os.Stat(l.Config()); errors.Is(err, os.ErrNotExist) {
		c, err := l.runnerConfig()
		if err != nil {
			return false, err
		}
		data, err := yaml.Marshal(c)
		if err != nil {
			return false, err
		}
		if err := writeExclusive(l.Config(), append([]byte(configHeader), data...)); err != nil {
			return false, err
		}
		if err := writeExclusive(l.credentials(), []byte("{}\n")); err != nil && !errors.Is(err, os.ErrExist) {
			return false, err
		}
		created = true
	} else if err != nil {
		return false, err
	} else if _, err := l.fillToolsSource(); err != nil {
		return false, err
	}
	c, err := runnerd.LoadConfig(l.Config())
	if err != nil {
		return created, fmt.Errorf("%s: %w", l.Config(), err)
	}
	if err := c.CheckFiles(); err != nil {
		return created, fmt.Errorf("%s: %w", l.Config(), err)
	}
	return created, nil
}

func writeExclusive(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // our own directory
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	if err := errors.Join(werr, f.Close()); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

// buildScriptFromBinary is the repository's image build script when the
// runner binary comes from a checkout: the absolute path of
// hack/vz/build-images.sh beside it, or "" when there is none (an
// installed runner updates over ssh, not over its API).
func buildScriptFromBinary() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	cand := filepath.Join(filepath.Dir(exe), "..", "hack", "vz", "build-images.sh")
	if st, err := os.Stat(cand); err != nil || st.IsDir() {
		return ""
	}
	abs, err := filepath.Abs(cand)
	if err != nil {
		return ""
	}
	return abs
}

// ensureBuildScript writes the build script into an existing runner.yaml
// when the config predates it (the update path): the line is added to the
// vz block, and nothing else in the file is touched.
func (l Layout) ensureBuildScript() error {
	script := buildScriptFromBinary()
	if script == "" {
		return nil
	}
	data, err := os.ReadFile(l.Config())
	if err != nil {
		return err
	}
	if strings.Contains(string(data), "buildScript:") {
		return nil
	}
	lines := strings.Split(string(data), "\n")
	var out []string
	added := false
	for _, line := range lines {
		out = append(out, line)
		if !added && strings.HasPrefix(line, "  imageRoot:") {
			out = append(out, "  buildScript: "+script)
			added = true
		}
	}
	if !added {
		return nil
	}
	//nolint:gosec // the config is this layout's own file, resolved above
	return os.WriteFile(l.Config(), []byte(strings.Join(out, "\n")), 0o600)
}
