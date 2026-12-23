package runnerd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"go.yaml.in/yaml/v4"

	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
)

// configFileMu keeps two writers of the runner's configuration apart: each
// reads the file, changes its own part and replaces it, and the later one
// would otherwise put back what the earlier one changed.
var configFileMu sync.Mutex

// ApplyImage adds an image to the runner's configuration file (ADR-0035: a
// base added while the runner runs has to be there after a restart). Every
// other line stays, comments included, and an image that is there already is
// left as it is. The whole result is validated before it replaces the file.
func ApplyImage(path, name string, img ImageConfig) error {
	if err := sandbox.ValidateImage(name); err != nil {
		return err
	}
	entry := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	setScalar(entry, "kernel", img.Kernel, "!!str")
	setScalar(entry, "rootfs", img.RootFS, "!!str")
	if img.Tools != nil {
		t := mappingAt(entry, "tools")
		setScalar(t, "drive", img.Tools.Drive, "!!str")
		setScalar(t, "packages", img.Tools.Packages, "!!str")
	}
	return editImages(path, name, func(cur *Config, images *yaml.Node) bool {
		if _, ok := cur.Images[name]; ok {
			return false
		}
		setNode(images, name, entry)
		return true
	})
}

// DropImage takes an image out of the runner's configuration file, the other
// half of ApplyImage. One that is not there is no error.
func DropImage(path, name string) error {
	return editImages(path, name, func(cur *Config, images *yaml.Node) bool {
		if _, ok := cur.Images[name]; !ok {
			return false
		}
		deleteKey(images, name)
		return true
	})
}

// editImages changes the images of the configuration file and nothing else:
// every other line stays, comments included, and the whole result is validated
// before it replaces the file. edit says whether it changed anything.
func editImages(path, name string, edit func(*Config, *yaml.Node) bool) error {
	configFileMu.Lock()
	defer configFileMu.Unlock()
	f, err := os.Open(path) //nolint:gosec // the operator chooses the config file
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes))
	fi, statErr := f.Stat()
	_ = f.Close() // read-only
	if err := errors.Join(err, statErr); err != nil {
		return err
	}
	cur, err := parseConfig(data, path)
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return errors.New("runnerd: the configuration is not a YAML mapping")
	}
	if !edit(cur, mappingAt(doc.Content[0], "images")) {
		return nil
	}
	out, err := encodeDoc(&doc)
	if err != nil {
		return err
	}
	if _, err := parseConfig(out, path); err != nil {
		return fmt.Errorf("runnerd: image %s: %w", name, err)
	}
	return replaceFile(path, out, fi)
}
