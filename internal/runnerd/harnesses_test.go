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
	"time"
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

// An update over ssh renames the image's directory away and another one into
// its place. Reading again sees the new manifest and another stamp; the gap
// between the two renames reads as "not there", never as a version.
func TestReadHarnessesAfterASwap(t *testing.T) {
	root := t.TempDir()
	write := func(dir, version string, at time.Time) {
		t.Helper()
		d := filepath.Join(root, dir)
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
		m := filepath.Join(d, "harnesses.json")
		if err := os.WriteFile(m, []byte(`[{"name":"claude-code","version":"`+version+`"}]`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "rootfs.ext4"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(m, at, at); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().Truncate(time.Second)
	write("claude-code", "2.1.353", now.Add(-time.Hour))
	write("staging", "2.1.355", now)
	c := &Config{Images: map[string]ImageConfig{"claude-code": {RootFS: filepath.Join(root, "claude-code", "rootfs.ext4")}}}
	before, stamp, ok := c.ReadHarnesses("claude-code")
	if !ok || before[0].Version != "2.1.353" {
		t.Fatalf("before the swap: %v %v", before, ok)
	}
	if err := os.Rename(filepath.Join(root, "claude-code"), filepath.Join(root, "claude-code.prev")); err != nil {
		t.Fatal(err)
	}
	if got, _, ok := c.ReadHarnesses("claude-code"); ok {
		t.Fatalf("mid-swap it reports %v", got)
	}
	if err := os.Rename(filepath.Join(root, "staging"), filepath.Join(root, "claude-code")); err != nil {
		t.Fatal(err)
	}
	after, stamp2, ok := c.ReadHarnesses("claude-code")
	if !ok || after[0].Version != "2.1.355" || !after[0].Manifest || stamp2 == stamp {
		t.Fatalf("after the swap: %v, stamps %q %q", after, stamp, stamp2)
	}
	if _, _, ok := c.ReadHarnesses("nope"); ok {
		t.Error("an image that is not configured is read")
	}
}
