package local

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The kept directory a version names is resolved from an image name and a
// version that both reach the disk, so the resolution is fuzzed: whatever
// comes in, the answer is either a refusal or a directory inside the image
// root that is not the live image. A path that escapes the root, or that is
// the image jobs boot from, is the whole bug this guards.
func FuzzKeptHarnessDir(f *testing.F) {
	root := f.TempDir()
	for _, img := range [][2]string{{"claude-code", "2.1.355"}, {"claude-code.prev", "2.1.353"}} {
		dir := filepath.Join(root, img[0])
		if err := os.MkdirAll(dir, 0o700); err != nil {
			f.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "rootfs.ext4"), []byte("x"), 0o600); err != nil {
			f.Fatal(err)
		}
		man, err := json.Marshal([]map[string]any{{"name": "claude-code", "version": img[1]}})
		if err != nil {
			f.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "harnesses.json"), man, 0o600); err != nil {
			f.Fatal(err)
		}
	}
	for _, seed := range [][2]string{
		{"claude-code", "2.1.353"},
		{"claude-code", "2.1.355"},
		{"../evil", "2.1.353"},
		{"claude-code/..", "2.1.353"},
		{"claude-code", "../2.1.353"},
		{"", ""},
		{"claude-code", "1.2.3"},
		{"claude-code", "2.1.353\x00"},
	} {
		f.Add(seed[0], seed[1])
	}
	f.Fuzz(func(t *testing.T, image, version string) {
		dir, err := keptHarnessDir(root, image, version)
		if err != nil {
			return
		}
		rel, relErr := filepath.Rel(root, dir)
		if relErr != nil {
			t.Fatalf("keptHarnessDir(%q, %q) = %q, outside the root", image, version, dir)
		}
		if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
			t.Fatalf("keptHarnessDir(%q, %q) = %q, outside the root", image, version, dir)
		}
		if filepath.Clean(dir) == filepath.Clean(filepath.Join(root, image)) {
			t.Fatalf("keptHarnessDir(%q, %q) resolved to the live image", image, version)
		}
	})
}
