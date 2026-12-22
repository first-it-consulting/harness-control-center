package runnerd

import (
	"os"
	"path/filepath"
	"testing"
)

// FuzzReadHarnessManifest feeds arbitrary bytes as the manifest: the reader
// must never panic, and whatever it accepts must stay inside the bounds -
// at most manifestMaxEntries entries, every name and version matching its
// pattern, no duplicate names.
func FuzzReadHarnessManifest(f *testing.F) {
	f.Add([]byte(`[{"name":"claude-code","version":"2.1.353"}]`))
	f.Add([]byte(`[]`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`[{"name":"<b>","version":"1"}]`))
	f.Add([]byte(`[{"name":"a","version":"1"},{"name":"a","version":"2"}]`))
	f.Fuzz(func(t *testing.T, data []byte) {
		dir := t.TempDir()
		rootfs := filepath.Join(dir, "rootfs.ext4")
		if err := os.WriteFile(rootfs, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "harnesses.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		entries, err := ReadHarnessManifest(rootfs)
		if err != nil {
			return
		}
		if len(entries) > manifestMaxEntries {
			t.Fatalf("accepted %d entries, the bound is %d", len(entries), manifestMaxEntries)
		}
		seen := map[string]bool{}
		for _, e := range entries {
			if !manifestNameRe.MatchString(e.Name) || !manifestVersionRe.MatchString(e.Version) {
				t.Fatalf("accepted entry %+v outside the name/version bounds", e)
			}
			if seen[e.Name] {
				t.Fatalf("accepted the duplicate name %q", e.Name)
			}
			seen[e.Name] = true
		}
	})
}
