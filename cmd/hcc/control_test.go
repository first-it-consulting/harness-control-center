package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/control"
)

// An installed Control Center must say so in words a newcomer trusts, and
// where hcc cannot install one it must print the real instructions instead
// of pretending.
func TestControlInstallUnsupportedOS(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("this is the no-service path; macOS installs for real")
	}
	var out, errOut strings.Builder
	code := cmdControl([]string{"install", "--dir", t.TempDir()}, strings.NewReader(""), &out, &errOut)
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "hcc control serve") {
		t.Errorf("no instructions: %q", out.String())
	}
}

func TestControlInstallThenUninstallOnMac(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("launchd is macOS only")
	}
	root := t.TempDir()
	// A fresh, not-yet-created config dir, named relatively: the agent
	// must get an absolute path (launchd starts it from /) and the dir
	// must exist for its log.
	dir := filepath.Join(root, "cc")
	t.Chdir(root)
	loaded := false
	fake := func(_ context.Context, args ...string) error {
		switch args[0] {
		case "bootstrap":
			loaded = true
		case "bootout":
			loaded = false
		case "print":
			if !loaded {
				return os.ErrNotExist
			}
		}
		return nil
	}
	plist := filepath.Join(root, "cc.plist")
	old := controlService
	controlService = func() (control.Service, error) {
		return control.Service{Plist: plist, Launchctl: fake}, nil
	}
	t.Cleanup(func() { controlService = old })

	var out, errOut strings.Builder
	if code := cmdControl([]string{"install", "--dir", "cc"}, strings.NewReader(""), &out, &errOut); code != exitOK {
		t.Fatalf("install exit %d: %s", code, errOut.String())
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		t.Fatalf("config dir for the log: %v", err)
	}
	if !loaded {
		t.Error("agent not loaded")
	}
	b, err := os.ReadFile(plist)
	if err != nil || !strings.Contains(string(b), control.ServiceLabel) {
		t.Fatalf("plist: %v", err)
	}
	// The plist must name the directory absolutely: at login the agent
	// runs from /, and a relative --dir would serve another config.
	if !strings.Contains(string(b), "<string>"+dir+"</string>") {
		t.Errorf("plist does not name the dir absolutely: %s", b)
	}
	if !strings.Contains(out.String(), "starts with this Mac") || !strings.Contains(out.String(), "control.log") {
		t.Errorf("install output: %q", out.String())
	}
	out.Reset()
	if code := cmdControl([]string{"uninstall", "--dir", dir}, strings.NewReader(""), &out, &errOut); code != exitOK {
		t.Fatalf("uninstall exit %d: %s", code, errOut.String())
	}
	if loaded {
		t.Error("agent still loaded")
	}
	if _, err := os.Stat(plist); err == nil {
		t.Error("plist left behind")
	}
	if !strings.Contains(out.String(), "no longer start") {
		t.Errorf("uninstall output: %q", out.String())
	}
}

// The launchd agent and a terminal "hcc control serve" will meet: whoever
// holds the port serves, the other one stands down cleanly so launchd does
// not restart it in a loop.
func TestControlServeStandsDownWhenThePortIsTaken(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	var out, errOut strings.Builder
	code := cmdControl([]string{"serve", "--listen", ln.Addr().String(), "--dir", t.TempDir()},
		strings.NewReader(""), &out, &errOut)
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "already running") {
		t.Errorf("out: %q", out.String())
	}
}
