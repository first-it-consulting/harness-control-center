package local

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// writeKeptImage lays out one image directory the way a build leaves it: a
// rootfs of the given size and a harnesses.json naming the version the image
// carries. It returns the directory.
func writeKeptImage(t *testing.T, root, image, version string, size int) string {
	t.Helper()
	dir := filepath.Join(root, image)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rootfs.ext4"), make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	man, err := json.Marshal([]map[string]any{{"name": "claude-code", "version": version}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "harnesses.json"), man, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// The kept list is the disk and nothing else: the live image and the
// previous one beside it, each with the version its manifest names, the
// moment the directory was written and the bytes it holds.
func TestKeptHarnessImagesListsTheLiveAndThePrevious(t *testing.T) {
	root := t.TempDir()
	writeKeptImage(t, root, "claude-code", "2.1.355", 10)
	writeKeptImage(t, root, "claude-code.prev", "2.1.353", 20)

	kept, err := KeptHarnessImages(root, "claude-code")
	if err != nil {
		t.Fatal(err)
	}
	if len(kept) != 2 {
		t.Fatalf("the runner keeps %d images, want 2: %+v", len(kept), kept)
	}
	if !kept[0].Current || kept[0].Version != "2.1.355" || kept[0].Size <= 10 {
		t.Errorf("the live image is wrong: %+v", kept[0])
	}
	if kept[1].Current || kept[1].Version != "2.1.353" || kept[1].Size <= kept[0].Size {
		t.Errorf("the previous image is wrong: %+v", kept[1])
	}
	if kept[0].BuiltAt.IsZero() || kept[1].BuiltAt.IsZero() {
		t.Errorf("a kept image wears no built-at: %+v", kept)
	}
}

// A stray directory under the image root is not an image: the list names the
// live one and the previous one and nothing else, so a half-written build or
// somebody's scratch directory never reaches the page.
func TestKeptHarnessImagesListsNothingElse(t *testing.T) {
	root := t.TempDir()
	writeKeptImage(t, root, "claude-code", "2.1.355", 10)
	writeKeptImage(t, root, "claude-code.new", "9.9.9", 10)
	writeKeptImage(t, root, "other", "1.0.0", 10)
	if err := os.WriteFile(filepath.Join(root, "loose"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	kept, err := KeptHarnessImages(root, "claude-code")
	if err != nil {
		t.Fatal(err)
	}
	if len(kept) != 1 || !kept[0].Current {
		t.Fatalf("the list wears more than the live image: %+v", kept)
	}
}

// The image in use is never deleted: that is the image jobs boot from.
func TestDeleteKeptHarnessImageRefusesTheLiveImage(t *testing.T) {
	root := t.TempDir()
	live := writeKeptImage(t, root, "claude-code", "2.1.355", 10)
	writeKeptImage(t, root, "claude-code.prev", "2.1.353", 20)

	if _, err := DeleteKeptHarnessImage(root, "claude-code", "2.1.355"); err == nil {
		t.Fatal("deleting the live image was allowed")
	}
	if _, err := os.Stat(live); err != nil {
		t.Fatalf("the live image is gone: %v", err)
	}
}

// A version nothing kept carries deletes nothing: the name must match the
// kept image's own manifest.
func TestDeleteKeptHarnessImageRefusesAVersionNothingCarries(t *testing.T) {
	root := t.TempDir()
	writeKeptImage(t, root, "claude-code", "2.1.355", 10)
	prev := writeKeptImage(t, root, "claude-code.prev", "2.1.353", 20)

	if _, err := DeleteKeptHarnessImage(root, "claude-code", "2.1.354"); err == nil {
		t.Fatal("deleting a version nothing carries was allowed")
	}
	if _, err := os.Stat(prev); err != nil {
		t.Fatalf("the previous image is gone: %v", err)
	}
}

// A delete frees the bytes the directory held and leaves the live image.
func TestDeleteKeptHarnessImageFreesTheSpace(t *testing.T) {
	root := t.TempDir()
	live := writeKeptImage(t, root, "claude-code", "2.1.355", 10)
	prev := writeKeptImage(t, root, "claude-code.prev", "2.1.353", 20)

	kept, err := KeptHarnessImages(root, "claude-code")
	if err != nil {
		t.Fatal(err)
	}
	var want int64
	for _, k := range kept {
		if !k.Current {
			want = k.Size
		}
	}
	freed, err := DeleteKeptHarnessImage(root, "claude-code", "2.1.353")
	if err != nil {
		t.Fatal(err)
	}
	if freed != want {
		t.Fatalf("the delete freed %d bytes, want the %d the list reports", freed, want)
	}
	if _, err := os.Stat(prev); !os.IsNotExist(err) {
		t.Fatalf("the previous image survived the delete: %v", err)
	}
	if _, err := os.Stat(live); err != nil {
		t.Fatalf("the live image is gone: %v", err)
	}
}

// The name that reaches the path is a name and a version and nothing else:
// a traversal in either is refused before it touches the disk.
func TestDeleteKeptHarnessImageRefusesPathsOutsideTheRoot(t *testing.T) {
	root := t.TempDir()
	writeKeptImage(t, root, "claude-code", "2.1.355", 10)
	writeKeptImage(t, root, "claude-code.prev", "2.1.353", 20)

	for _, bad := range [][2]string{
		{"../evil", "2.1.353"},
		{"claude-code/../../evil", "2.1.353"},
		{"claude-code", "2.1.353/../../../etc"},
		{"claude-code", "1.2.3; rm -rf /"},
	} {
		if _, err := DeleteKeptHarnessImage(root, bad[0], bad[1]); err == nil {
			t.Errorf("DeleteKeptHarnessImage(%q, %q) was allowed", bad[0], bad[1])
		}
	}
}
