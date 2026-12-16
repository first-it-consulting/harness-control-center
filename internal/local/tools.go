package local

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v4"
)

// The Alpine release this Mac's images are built from. hack/vz/inputs.sh
// pins the same one (its minirootfs is where the keys below come from),
// and TestAlpinePinMatchesTheImageBuild keeps the two together.
const alpineVersion = "3.24.3"

// mirrorRepos are the repositories a harness may install from, tried in
// this order (ADR-0027). One host serves all of them, so a second
// repository cannot move the fetch elsewhere.
var mirrorRepos = []string{"main", "community"}

// mirrorArch is the architecture segment of the mirror's package
// directory. The vz images are arm64 (ADR-0016), so their packages live
// under aarch64: fetching this Mac's host architecture instead would ask
// for x86_64 packages that cannot run in the VM.
const mirrorArch = "aarch64"

// mirrorURL is the https root the repositories hang under: the release
// directory, without the patch number (install-runner.sh builds the same
// one with ${ALPINE_VERSION%.*}).
func mirrorURL() string {
	release := alpineVersion
	if i := strings.LastIndex(release, "."); i > 0 {
		release = release[:i]
	}
	return "https://dl-cdn.alpinelinux.org/alpine/v" + release
}

//go:embed keys/*.pub
var alpineKeys embed.FS

// alpineKeySHA256 pins the bytes of every key this build carries. The
// keys are Alpine's own release public keys, taken from /etc/apk/keys of
// the aarch64 minirootfs whose checksum hack/vz/inputs.sh pins; they are
// public, and pinning them here is what makes them a trust anchor rather
// than a file anyone could drop in (ADR-0026). TestPinnedAlpineKeys
// checks the embedded bytes against these.
var alpineKeySHA256 = map[string]string{
	"alpine-devel@lists.alpinelinux.org-58199dcc.rsa.pub": "73867d92083f2f8ab899a26ccda7ef63dfaa0032a938620eda605558958a8041",
	"alpine-devel@lists.alpinelinux.org-616ae350.rsa.pub": "d11f6b21c61b4274e182eb888883a8ba8acdbf820dcc7a6d82a7d9fc2fd2836d",
}

// writeAlpineKeys writes the pinned keys into dir, which the runner reads
// to check the mirror's index signatures. It writes them on every setup,
// overwriting whatever is there: the keys are pinned by this binary, so a
// directory someone else changed is put back to the pinned value rather
// than trusted.
func writeAlpineKeys(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	entries, err := fs.ReadDir(alpineKeys, "keys")
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		want, ok := alpineKeySHA256[name]
		if !ok {
			return fmt.Errorf("local: keys/%s is not a pinned key", name)
		}
		// An fs.FS path is always slash-separated: filepath.Join would put a
		// backslash in it on Windows and the embedded file would not be found.
		data, err := alpineKeys.ReadFile(path.Join("keys", name))
		if err != nil {
			return err
		}
		if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != want {
			return fmt.Errorf("local: keys/%s does not match its pin", name)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// fillToolsSource adds the mirror this build fetches from to a runner.yaml
// an older "hcc local up" wrote, which names only the catalog drive and
// its package list (ADR-0026). Without it such a runner would keep
// offering its catalog and fetch nothing, and the only way to the new
// behaviour would be to delete the file and lose the settings in it.
//
// It adds only the keys that are missing and leaves every other line
// alone: the rest of the config holds what the Control Center's runner
// page writes (prices, retention, limits), which this package's own struct
// does not model, so rewriting the file from it would drop them.
func (l Layout) fillToolsSource() (bool, error) {
	data, err := os.ReadFile(l.Config())
	if err != nil {
		return false, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return false, fmt.Errorf("local: %s: %w", l.Config(), err)
	}
	tools := yamlChild(yamlChild(yamlChild(&doc, "images"), "claude-code"), "tools")
	if tools == nil || tools.Kind != yaml.MappingNode {
		return false, nil
	}
	changed := false
	add := func(key string, val *yaml.Node) {
		if yamlChild(tools, key) != nil {
			return // whatever the user set stays
		}
		tools.Content = append(tools.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, val)
		changed = true
	}
	add("mirror", yamlScalar(mirrorURL()))
	add("arch", yamlScalar(mirrorArch))
	add("keys", yamlScalar(l.keys()))
	if yamlChild(tools, "repos") == nil {
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for _, r := range mirrorRepos {
			seq.Content = append(seq.Content, yamlScalar(r))
		}
		tools.Content = append(tools.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "repos"}, seq)
		changed = true
	}
	if !changed {
		return false, nil
	}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return false, err
	}
	tmp := l.Config() + ".new"
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, l.Config()); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	return true, nil
}

// fillToolsDenyFile adds the deny list path to a runner.yaml an older
// "hcc local up" wrote, which has no toolsDenyFile key (hcc-7mj1). Without
// it the runner falls back to the Linux default (/etc/hcc/tools-deny),
// which does not exist on a Mac, and saving the runner's settings fails
// with a write error even though the settings themselves are saved.
//
// Like fillToolsSource it adds only the missing key and leaves every
// other line alone: a path the admin set stays.
func (l Layout) fillToolsDenyFile() (bool, error) {
	data, err := os.ReadFile(l.Config())
	if err != nil {
		return false, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return false, fmt.Errorf("local: %s: %w", l.Config(), err)
	}
	root := &doc
	if root.Kind == yaml.DocumentNode {
		if len(root.Content) == 0 {
			return false, nil
		}
		root = root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return false, nil
	}
	if yamlChild(root, "toolsDenyFile") != nil {
		return false, nil // whatever the user set stays
	}
	root.Content = append(root.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "toolsDenyFile"},
		yamlScalar(l.toolsDeny()))
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return false, err
	}
	tmp := l.Config() + ".new"
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, l.Config()); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	return true, nil
}

// Upgrade repairs the local runner's own files when a newer hcc starts
// over an older one (hcc-l8zw, hcc-7mj1): the pinned Alpine keys, and -
// in a runner.yaml an older "hcc local up" wrote - the package mirror the
// tools are fetched from and the deny list path. All are idempotent and
// none widens what the admin set: the fill* functions add only the keys
// that are missing, and the keys are pinned by this binary. Nothing is
// downloaded: the images stay what they are. It reports whether the
// config changed.
//
// A layout that was never set up (no runner.yaml) is left alone: there
// is nothing to repair, and "hcc local up" writes the file.
func (l Layout) Upgrade() (bool, error) {
	if _, err := os.Stat(l.Config()); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if err := writeAlpineKeys(l.keys()); err != nil {
		return false, err
	}
	changed, err := l.fillToolsSource()
	if err != nil {
		return false, err
	}
	denyChanged, err := l.fillToolsDenyFile()
	if err != nil {
		return false, err
	}
	return changed || denyChanged, nil
}

func yamlScalar(s string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
}

// yamlChild is the value of key in a mapping node, or nil. A document node
// is its content's parent, so callers can start at the root.
func yamlChild(n *yaml.Node, key string) *yaml.Node {
	if n == nil {
		return nil
	}
	if n.Kind == yaml.DocumentNode {
		if len(n.Content) == 0 {
			return nil
		}
		n = n.Content[0]
	}
	if n.Kind != yaml.MappingNode {
		return nil
	}
	for i := range len(n.Content) - 1 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}
