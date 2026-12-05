package tools

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestCacheRoundTripAndCorruption(t *testing.T) {
	dir := t.TempDir()
	cache, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	data, cValue := apkFixture(t, "alpha", "1.0-r0")
	p := IndexPkg{Name: "alpha", Version: "1.0-r0", Checksum: cValue}
	if err := cache.Add(p, data); err != nil {
		t.Fatal(err)
	}
	got, name, ok := cache.Get(cValue)
	if !ok || name != "alpha-1.0-r0.apk" || string(got) != string(data) {
		t.Fatalf("round trip: %v %s", ok, name)
	}
	if packages, files, bytes := cache.Stats(); packages != 1 || files != 1 || bytes != int64(len(data)) {
		t.Errorf("stats: %d %d %d", packages, files, bytes)
	}
	if got := cache.Sorted(); len(got) != 1 || got[0] != "alpha@1.0-r0" {
		t.Errorf("sorted: %v", got)
	}
	// A truncated entry is detected on read, so the caller refetches: the
	// hex key is the hex of the decoded checksum, not the C: value.
	hexKey, err := checksumHex(cValue)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "by-checksum", hexKey, "alpha-1.0-r0.apk")
	if err := os.Truncate(file, int64(len(data)/2)); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := cache.Get(cValue); ok {
		t.Error("a truncated entry read back as whole")
	}
	// A manifest line that cannot be read is ignored, never guessed: the
	// file goes back whole first, and the garbage line must not hide it.
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.txt"), []byte("garbage\n"+hexKey+" alpha 1.0-r0 "+strconv.Itoa(len(data))+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := cache.Get(cValue); !ok {
		t.Error("a good entry was lost to a garbage manifest line")
	}
	// Seeding computes the C: value from the file itself.
	cache2, _ := Open(t.TempDir())
	if err := cache2.Seed(p, data); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := cache2.Get(cValue); !ok {
		t.Error("a seeded package does not read back under its own checksum")
	}
}
