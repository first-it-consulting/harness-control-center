package control

import (
	"os"
	"runtime"
	"testing"
)

// The login link must live somewhere the user can read and nobody else
// can: not in a terminal that launchd redirects into a log, not in the
// log at all. One file in the config dir, replaced at every start.
func TestLoginLinkFile(t *testing.T) {
	dir := t.TempDir()
	first := "http://127.0.0.1:7878/login?token=" + "a"
	if err := WriteLoginLink(dir, first); err != nil {
		t.Fatal(err)
	}
	if LoginLinkPath(dir) == "" {
		t.Fatal("no path")
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(LoginLinkPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("mode %v: the link signs anyone in who can read it", fi.Mode())
		}
	}
	b, err := os.ReadFile(LoginLinkPath(dir))
	if err != nil || string(b) != first {
		t.Fatalf("content %q %v", b, err)
	}
	// A restart replaces it: the old token must not linger.
	if err := WriteLoginLink(dir, "http://127.0.0.1:7878/login?token=b"); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(LoginLinkPath(dir))
	if string(b) != "http://127.0.0.1:7878/login?token=b" {
		t.Errorf("stale link: %q", b)
	}
}
