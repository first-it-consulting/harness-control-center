// The harness manifest (catalogue phase 1): the harnesses.json next to an
// image's rootfs says which harness and version the image carries. The
// reader is strict - unknown fields, hostile names and versions, too many
// entries and oversize files are errors - and it never guesses: a missing
// file is not an error, it simply reports nothing, and the runner keeps
// going (an image built before the manifest existed has none).

package runnerd

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// manifestRootfs writes content as harnesses.json next to a rootfs file in
// a fresh temp dir and returns the rootfs path (the reader's argument).
// Empty content means no manifest at all.
func manifestRootfs(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	rootfs := filepath.Join(dir, "rootfs.ext4")
	if err := os.WriteFile(rootfs, []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}
	if content != "" {
		if err := os.WriteFile(filepath.Join(dir, "harnesses.json"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return rootfs
}

func TestReadHarnessManifestValid(t *testing.T) {
	rootfs := manifestRootfs(t, `[{"name":"claude-code","version":"2.1.353"}]`)
	got, err := ReadHarnessManifest(rootfs)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "claude-code" || got[0].Version != "2.1.353" {
		t.Errorf("manifest = %+v, want one claude-code 2.1.353 entry", got)
	}
}

func TestReadHarnessManifestMissing(t *testing.T) {
	rootfs := manifestRootfs(t, "")
	got, err := ReadHarnessManifest(rootfs)
	if err != nil || got != nil {
		t.Errorf("missing manifest = %+v, %v; want nil, nil", got, err)
	}
}

// A manifest is by definition a manifest: a file that claims otherwise is
// read as what it is, so the flag the runner reports stays true.
func TestReadHarnessManifestIgnoresItsOwnFlag(t *testing.T) {
	rootfs := manifestRootfs(t, `[{"name":"claude-code","version":"2.1.353","manifest":false}]`)
	got, err := ReadHarnessManifest(rootfs)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].Manifest {
		t.Errorf("manifest = %+v, want the entry flagged as one", got)
	}
}

// An image built before manifests existed still gets a row: it is reported
// with no version and no manifest, named after the image, so the versions
// page can offer it an update. An image that is not installed reports
// nothing, and a manifest that was read keeps its version.
func TestConfigHarnessesReportsUnmanifestedImages(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "old", "rootfs.ext4")
	if err := os.MkdirAll(filepath.Dir(old), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}
	known := manifestRootfs(t, `[{"name":"claude-code","version":"2.1.353"}]`)
	c := &Config{Images: map[string]ImageConfig{
		"old":         {RootFS: old},
		"claude-code": {RootFS: known},
		"absent":      {RootFS: filepath.Join(dir, "absent", "rootfs.ext4")},
	}}
	got := c.Harnesses(slog.New(slog.NewTextHandler(io.Discard, nil)))

	old1 := got["old"]
	if len(old1) != 1 || old1[0].Name != "old" || old1[0].Version != "" || old1[0].Manifest {
		t.Errorf("the unmanifested image reports %+v, want one named old with no version", old1)
	}
	cc := got["claude-code"]
	if len(cc) != 1 || cc[0].Version != "2.1.353" || !cc[0].Manifest {
		t.Errorf("the manifested image reports %+v, want claude-code 2.1.353", cc)
	}
	if vs, ok := got["absent"]; ok {
		t.Errorf("an image that is not installed reports %+v, want nothing", vs)
	}
}

func TestReadHarnessManifestRejects(t *testing.T) {
	base := `[{"name":"claude-code","version":"1"}]`
	// Nine entries with distinct names, past the eight-entry bound.
	entries := make([]string, 0, 9)
	for i := range 9 {
		entries = append(entries, `{"name":"h`+string(rune('a'+i))+`","version":"1"}`)
	}
	cases := map[string]string{
		"not an array":       `{}`,
		"unknown field":      `[{"name":"claude-code","version":"1","x":1}]`,
		"name not lowercase": `[{"name":"Claude Code","version":"1"}]`,
		"hostile name":       `[{"name":"<b>","version":"1"}]`,
		"version newline":    `[{"name":"claude-code","version":"2.1.353\n"}]`,
		"version too long":   `[{"name":"claude-code","version":"` + strings.Repeat("a", 41) + `"}]`,
		"duplicate name":     `[{"name":"claude-code","version":"1"},{"name":"claude-code","version":"2"}]`,
		"nine entries":       "[" + strings.Join(entries, ",") + "]",
		"oversize file":      base + strings.Repeat(" ", 4097-len(base)),
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			rootfs := manifestRootfs(t, content)
			if got, err := ReadHarnessManifest(rootfs); err == nil {
				t.Errorf("accepted %+v, want an error", got)
			}
		})
	}
}
