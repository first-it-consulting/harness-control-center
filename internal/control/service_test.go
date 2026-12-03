package control

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// plistValues walks a plist and returns every <key> and <string> value, in
// document order, whatever dict it is nested in.
func plistValues(t *testing.T, b []byte) []string {
	t.Helper()
	dec := xml.NewDecoder(strings.NewReader(string(b)))
	dec.Strict = true
	var out []string
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("plist is not XML: %v\n%s", err, b)
		}
		if se, ok := tok.(xml.StartElement); ok && (se.Name.Local == "key" || se.Name.Local == "string") {
			var s string
			if err := dec.DecodeElement(&s, &se); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
	}
	return out
}

type svcLaunchd struct{ loaded bool }

func (f *svcLaunchd) run(_ context.Context, args ...string) error {
	switch args[0] {
	case "bootout":
		f.loaded = false
	case "print":
		if !f.loaded {
			return errors.New("not loaded")
		}
	case "bootstrap":
		f.loaded = true
	}
	return nil
}

// The Control Center's agent must run the Control Center, not the runner,
// and keep its log beside its own files.
func TestControlServiceInstallNamesTheControlCenter(t *testing.T) {
	dir := t.TempDir()
	fl := &svcLaunchd{}
	c := ControlService{Plist: filepath.Join(dir, "cc.plist"), Launchctl: fl.run}
	started, err := c.Install(context.Background(), "/opt/hcc/hcc", "/Users/a&b/.config/hcc")
	if err != nil || !started || !fl.loaded {
		t.Fatalf("started %v loaded %v err %v", started, fl.loaded, err)
	}
	b, err := os.ReadFile(c.Plist)
	if err != nil {
		t.Fatal(err)
	}
	vals := plistValues(t, b)
	want := []string{"Label", ControlServiceLabel, "ProgramArguments",
		"/opt/hcc/hcc", "control", "serve", "--dir", "/Users/a&b/.config/hcc"}
	if len(vals) < len(want) || !slices.Equal(vals[:len(want)], want) {
		t.Errorf("plist %q", vals)
	}
	if !slices.Contains(vals, ControlLogPath("/Users/a&b/.config/hcc")) {
		t.Errorf("no log path: %q", vals)
	}
	if !c.Running(context.Background()) {
		t.Error("not running after install")
	}
}

func TestControlServiceUninstall(t *testing.T) {
	dir := t.TempDir()
	fl := &svcLaunchd{}
	c := ControlService{Plist: filepath.Join(dir, "cc.plist"), Launchctl: fl.run}
	if _, err := c.Install(context.Background(), "/bin/hcc", dir); err != nil {
		t.Fatal(err)
	}
	if err := c.Uninstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fl.loaded {
		t.Error("still loaded")
	}
	if _, err := os.Stat(c.Plist); err == nil {
		t.Error("plist left behind")
	}
	// Uninstalling what was never installed is fine.
	if err := c.Uninstall(context.Background()); err != nil {
		t.Error(err)
	}
}

// Where hcc cannot install a service, it says how - and never pretends.
func TestServiceInstructionsPerOS(t *testing.T) {
	msg := ServiceInstructions("/home/a/.config/hcc")
	switch runtime.GOOS {
	case "darwin":
		if !strings.Contains(msg, "hcc control install") {
			t.Errorf("darwin: %q", msg)
		}
	case "windows":
		if !strings.Contains(msg, "Task Scheduler") {
			t.Errorf("windows: %q", msg)
		}
	default:
		if !strings.Contains(msg, "systemd") || !strings.Contains(msg, "/home/a/.config/hcc") {
			t.Errorf("linux: %q", msg)
		}
	}
	if SupportsService() != (runtime.GOOS == "darwin") {
		t.Errorf("SupportsService %v on %s", SupportsService(), runtime.GOOS)
	}
}

// A second Control Center on the same port must be recognised as "already
// running", not as a broken address: it is the clean handoff between a
// terminal serve and the launchd agent.
func TestIsAddrInUse(t *testing.T) {
	l, err := ListenLoopback("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	_, err = ListenLoopback(l.Addr().String())
	if err == nil {
		t.Fatal("second bind succeeded")
	}
	if !IsAddrInUse(err) {
		t.Errorf("IsAddrInUse(%v) false", err)
	}
	if IsAddrInUse(nil) || IsAddrInUse(errors.New("something else")) {
		t.Error("IsAddrInUse on unrelated errors")
	}
	// A wrong address is not "in use".
	if _, err := ListenLoopback("not-an-address"); err == nil || IsAddrInUse(err) {
		t.Errorf("bad address reported as in use: %v", err)
	}
}
