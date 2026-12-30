package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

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

// A relative --dir used to stay relative all the way down, and the credential
// store refuses a secretFile that is not a clean absolute path, so every new
// secret was rejected. resolveDir makes it absolute at startup.
func TestResolveDirMakesARelativeDirAbsolute(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	got, err := resolveDir("rel-cc")
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(got) {
		t.Fatalf("resolveDir(%q) = %q, want an absolute path", "rel-cc", got)
	}
	if want := filepath.Join(cwd, "rel-cc"); got != want {
		t.Errorf("resolveDir(%q) = %q, want %q", "rel-cc", got, want)
	}
}

// hcc control open reads the running Control Center's link and opens it;
// when nothing runs there it says so plainly.
func TestControlOpenNotRunning(t *testing.T) {
	var out, errOut strings.Builder
	code := cmdControl([]string{"open", "--dir", t.TempDir()}, strings.NewReader(""), &out, &errOut)
	if code != exitInvalid {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out.String()+errOut.String(), "not running") {
		t.Errorf("message: %q / %q", out.String(), errOut.String())
	}
}

func TestControlOpenStaleLink(t *testing.T) {
	dir := t.TempDir()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close() // nothing behind it any more
	if err := control.WriteLoginLink(dir, "http://"+addr+"/login?token=x"); err != nil {
		t.Fatal(err)
	}
	var out, errOut strings.Builder
	code := cmdControl([]string{"open", "--dir", dir}, strings.NewReader(""), &out, &errOut)
	if code != exitInvalid || !strings.Contains(out.String()+errOut.String(), "not running") {
		t.Fatalf("exit %d out %q err %q", code, out.String(), errOut.String())
	}
}

func TestControlOpenRuns(t *testing.T) {
	dir := t.TempDir()
	link := "http://127.0.0.1:1/login?token=x" // probe stubbed below
	if err := control.WriteLoginLink(dir, link); err != nil {
		t.Fatal(err)
	}
	oldOpen, oldProbe := openBrowser, linkAlive
	opened := ""
	alive := true
	openBrowser = func(u string) error { opened = u; return nil }
	linkAlive = func(string) bool { return alive }
	t.Cleanup(func() { openBrowser, linkAlive = oldOpen, oldProbe })

	var out, errOut strings.Builder
	if code := cmdControl([]string{"open", "--dir", dir}, strings.NewReader(""), &out, &errOut); code != exitOK || opened != link {
		t.Fatalf("exit %d opened %q err %q", code, opened, errOut.String())
	}
	opened = ""
	out.Reset()
	if code := cmdControl([]string{"open", "--print", "--dir", dir}, strings.NewReader(""), &out, &errOut); code != exitOK {
		t.Fatalf("--print exit %d", code)
	}
	if opened != "" {
		t.Error("--print opened a browser anyway")
	}
	if !strings.Contains(out.String(), link) {
		t.Errorf("--print output: %q", out.String())
	}
	alive = false
	out.Reset()
	if code := cmdControl([]string{"open", "--dir", dir}, strings.NewReader(""), &out, &errOut); code != exitInvalid || opened != "" {
		t.Errorf("dead link: exit %d opened %q", code, opened)
	}
}

// A Control Center that is slow to answer is running: "open" must not call
// it stopped. One that is gone is told at once.
func TestLinkAliveWaitsForABusyControlCenter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(2500 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	if !defaultLinkAlive(srv.URL) {
		t.Error("a slow Control Center was taken for a stopped one")
	}
	srv.Close()
	if defaultLinkAlive(srv.URL) {
		t.Error("a stopped Control Center was taken for a running one")
	}
}
