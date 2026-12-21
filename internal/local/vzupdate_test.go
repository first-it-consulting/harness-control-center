package local

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sumFor(c string) string { return "sha512-" + strings.Repeat(c, 86) + "==" }

// fakeBuild is a build script that stands in for hack/vz/build-images.sh:
// it writes the image the environment asks for into its OUT directory and
// records what it was given, so the test can see the validated values.
const fakeBuild = `#!/bin/sh
out="$1"
mkdir -p "$out/claude-code"
printf '[{"name":"claude-code","version":"%s"}]\n' "$CC_VERSION" > "$out/claude-code/harnesses.json"
: > "$out/claude-code/rootfs.ext4"
printf '%s %s\n' "$CC_VERSION" "$CC_INTEGRITY" > "$out/what-was-built"
`

func writeImage(t *testing.T, root, version string) {
	t.Helper()
	dir := filepath.Join(root, "claude-code")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "harnesses.json"), []byte(`[{"name":"claude-code","version":"`+version+`"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rootfs.ext4"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The update builds into a staging directory, swaps it into place and
// keeps the old directory for one rollback; the script only ever sees the
// validated version and integrity.
func TestUpdateHarnessImageSwapsAndRollsBack(t *testing.T) {
	root := t.TempDir()
	script := filepath.Join(t.TempDir(), "build.sh")
	if err := os.WriteFile(script, []byte(fakeBuild), 0o600); err != nil {
		t.Fatal(err)
	}
	//nolint:gosec // the fake build script must be executable
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	writeImage(t, root, "2.1.310")

	entries, err := UpdateHarnessImage(root, script, "claude-code", "2.1.353", sumFor("A"), false)
	if err != nil {
		t.Fatalf("the update failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Version != "2.1.353" {
		t.Fatalf("the update reports %v", entries)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "claude-code", "rootfs.ext4")); string(b) != "" {
		t.Fatal("the image was not swapped")
	}
	if b, _ := os.ReadFile(filepath.Join(root, "claude-code.prev", "rootfs.ext4")); string(b) != "old" {
		t.Fatal("the old image was not kept for the rollback")
	}
	if b, err := os.ReadFile(filepath.Join(root, "claude-code.prev", "harnesses.json")); err != nil || len(b) == 0 {
		t.Fatal("the previous manifest is gone")
	}

	entries, err = UpdateHarnessImage(root, script, "claude-code", "2.1.310", sumFor("E"), true)
	if err != nil {
		t.Fatalf("the rollback failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Version != "2.1.310" {
		t.Fatalf("the rollback reports %v", entries)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "claude-code", "rootfs.ext4")); string(b) != "old" {
		t.Fatal("the rollback did not bring the old image back")
	}

	// A rollback with nothing behind it says so.
	if _, err := UpdateHarnessImage(root, script, "claude-code", "2.1.310", sumFor("E"), true); err == nil {
		t.Fatal("a rollback with no previous image is not refused")
	}
}

// The version and the integrity are validated before anything runs: the
// script never sees free text.
func TestUpdateHarnessImageValidates(t *testing.T) {
	root := t.TempDir()
	script := filepath.Join(t.TempDir(), "build.sh")
	if err := os.WriteFile(script, []byte(fakeBuild), 0o600); err != nil {
		t.Fatal(err)
	}
	//nolint:gosec // the fake build script must be executable
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	writeImage(t, root, "2.1.310")
	if _, err := UpdateHarnessImage(root, script, "claude-code", "2.1.353; rm -rf /", sumFor("A"), false); err == nil {
		t.Fatal("a version with a shell metacharacter reached the script")
	}
	if _, err := UpdateHarnessImage(root, script, "claude-code", "2.1.353", "sha256-abc", false); err == nil {
		t.Fatal("a sha256 integrity reached the script")
	}
}
