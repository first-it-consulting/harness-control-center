// The harness manifest (catalogue phase 1): every image build writes a
// harnesses.json next to the image's rootfs that names the harness the
// image carries and its version. The runner reads the manifests at start
// and reports them in its status; the UI shows them and never guesses a
// version. A manifest is a file on disk and therefore hostile input: it is
// bounded, strictly decoded and validated, and a bad one is a warning the
// runner survives - the image simply reports no harness version.

package runnerd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
)

// The manifest's bounds (the plan's Global Constraints).
const (
	manifestMaxBytes   = 4096
	manifestMaxEntries = 8
)

var (
	manifestNameRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	manifestVersionRe = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+-]{0,39}$`)
)

// ReadHarnessManifest reads the harnesses.json next to the given rootfs.
// A missing file is not an error: it reports nil, nil, because every image
// built before the manifest existed has none and the runner keeps going.
func ReadHarnessManifest(rootfs string) ([]runner.HarnessVersion, error) {
	path := filepath.Join(filepath.Dir(rootfs), "harnesses.json")
	//nolint:gosec // the runner's own image configuration names the file
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, manifestMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > manifestMaxBytes {
		return nil, fmt.Errorf("harnesses.json: more than %d bytes", manifestMaxBytes)
	}
	var entries []runner.HarnessVersion
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&entries); err != nil {
		return nil, fmt.Errorf("harnesses.json: %w", err)
	}
	if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return nil, errors.New("harnesses.json: trailing data after the manifest")
	}
	if len(entries) > manifestMaxEntries {
		return nil, fmt.Errorf("harnesses.json: %d entries, at most %d", len(entries), manifestMaxEntries)
	}
	seen := make(map[string]bool, len(entries))
	for i := range entries {
		// A manifest is by definition a manifest: the flag says whether the
		// entry came from one, and a file never gets to set it.
		entries[i].Manifest = true
	}
	for _, e := range entries {
		if !manifestNameRe.MatchString(e.Name) {
			return nil, fmt.Errorf("harnesses.json: invalid harness name %q", e.Name)
		}
		if !manifestVersionRe.MatchString(e.Version) {
			return nil, fmt.Errorf("harnesses.json: invalid version %q for harness %q", e.Version, e.Name)
		}
		if seen[e.Name] {
			return nil, fmt.Errorf("harnesses.json: duplicate harness name %q", e.Name)
		}
		seen[e.Name] = true
	}
	return entries, nil
}

// Harnesses reads the manifest of every configured image and returns the
// entries by image name. A manifest that cannot be read is logged and
// skipped: a bad file never stops the runner.
//
// An image whose rootfs is on disk but that carries no usable manifest is
// reported with no version and Manifest false, under the harness named after
// the image: it was built before manifests existed, and without a row the
// versions page could never offer it an update. An image that is not
// installed reports nothing at all.
func (c *Config) Harnesses(log *slog.Logger) map[string][]runner.HarnessVersion {
	var out map[string][]runner.HarnessVersion
	for name, img := range c.Images {
		entries, err := ReadHarnessManifest(img.RootFS)
		if err != nil {
			log.Warn("an image's harness manifest could not be read; the image reports no harness version",
				"image", name, "err", err)
			entries = nil
		}
		if len(entries) == 0 {
			if !imageInstalled(img.RootFS) {
				continue
			}
			if out == nil {
				out = map[string][]runner.HarnessVersion{}
			}
			out[name] = []runner.HarnessVersion{{Name: name}}
			continue
		}
		if out == nil {
			out = map[string][]runner.HarnessVersion{}
		}
		out[name] = entries
	}
	return out
}

// imageInstalled says whether the image's rootfs is on disk.
func imageInstalled(rootfs string) bool {
	if rootfs == "" {
		return false
	}
	_, err := os.Stat(rootfs)
	return err == nil
}
