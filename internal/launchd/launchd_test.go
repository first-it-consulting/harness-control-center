package launchd

import (
	"bytes"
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
	"time"
)

// plistStrings pulls every <key> and <string> value out of a plist, in
// document order, whatever dict it is nested in.
func plistStrings(t *testing.T, b []byte) []string {
	t.Helper()
	dec := xml.NewDecoder(bytes.NewReader(b))
	var out []string
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("plist is not XML: %v", err)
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

func TestAgentPlistNamesTheProgramAndKeepAlive(t *testing.T) {
	// The paths carry shell- and XML-hostile characters: they must survive
	// escaping and come back from a strict XML parse exactly as given,
	// never be interpolated into the document.
	a := Agent{Label: "io.example.app", Plist: filepath.Join(t.TempDir(), "x.plist"),
		Program: []string{"/opt/hcc <1>", "control", "serve", "--dir", "/Users/a&b/cfg"}, Log: "/tmp/a&b.log"}
	if err := a.write(); err != nil {
		t.Fatal(err)
	}
	if got := a.InstalledProgram(); got != "/opt/hcc <1>" {
		t.Errorf("the installed program reads back as %q", got)
	}
	if got := (Agent{Plist: a.Plist + ".none"}).InstalledProgram(); got != "" {
		t.Errorf("no definition, but the program %q", got)
	}
	b, err := os.ReadFile(a.Plist)
	if err != nil {
		t.Fatal(err)
	}
	strs := plistStrings(t, b)
	want := []string{"Label", "io.example.app", "ProgramArguments", "/opt/hcc <1>", "control", "serve", "--dir", "/Users/a&b/cfg"}
	if len(strs) < len(want) || !slices.Equal(strs[:len(want)], want) {
		t.Errorf("plist strings %q", strs)
	}
	for _, key := range []string{"RunAtLoad", "KeepAlive", "SuccessfulExit", "ThrottleInterval", "StandardOutPath", "StandardErrorPath"} {
		if !slices.Contains(strs, key) {
			t.Errorf("plist has no %s: %q", key, strs)
		}
	}
	// The hostile log path round-trips escaped-but-intact.
	if !slices.Contains(strs, "/tmp/a&b.log") {
		t.Errorf("log path mangled: %q", strs)
	}
}

// fakeLaunchd is a launchd that behaves at once.
type fakeLaunchd struct {
	loaded bool
	calls  []string
}

func (f *fakeLaunchd) run(_ context.Context, args ...string) error {
	f.calls = append(f.calls, args[0])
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

func TestAgentInstallThenStop(t *testing.T) {
	dir := t.TempDir()
	fl := &fakeLaunchd{}
	a := Agent{Label: "io.example.app", Plist: filepath.Join(dir, "x.plist"),
		Program: []string{"/bin/hcc", "control", "serve"}, Log: filepath.Join(dir, "hcc.log"), Launchctl: fl.run}
	started, err := a.Install(context.Background(), true)
	if err != nil || !started || !fl.loaded {
		t.Fatalf("started %v loaded %v err %v", started, fl.loaded, err)
	}
	if fi, err := os.Stat(a.Plist); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o644) {
		t.Fatalf("plist mode: %v %v", fi, err)
	}
	if err := a.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fl.loaded || fileExists(a.Plist) {
		t.Error("still installed")
	}
	// Stopping what is not installed is fine.
	if err := a.Stop(context.Background()); err != nil {
		t.Error(err)
	}
}

// slowLaunchd lets go of an agent only a while after bootout: until then
// print still finds it and bootstrap is refused.
type slowLaunchd struct {
	loaded    bool
	lingering int
	refusals  int
	calls     []string
}

func (f *slowLaunchd) run(_ context.Context, args ...string) error {
	f.calls = append(f.calls, args[0])
	switch args[0] {
	case "bootout":
		f.loaded = false
	case "print":
		if f.lingering > 0 {
			f.lingering--
			return nil
		}
		if !f.loaded {
			return errors.New("not loaded")
		}
	case "bootstrap":
		if f.lingering > 0 || f.refusals > 0 {
			f.refusals--
			return errors.New("Bootstrap failed: 5: Input/output error")
		}
		f.loaded = true
	}
	return nil
}

func TestInstallWaitsForLaunchdToLetGo(t *testing.T) {
	fl := &slowLaunchd{loaded: true, lingering: 3, refusals: 1}
	var paused []time.Duration
	a := Agent{Label: "io.example.app", Plist: filepath.Join(t.TempDir(), "x.plist"),
		Program: []string{"/bin/hcc"}, Log: "/tmp/x.log", Launchctl: fl.run,
		Pause: func(d time.Duration) { paused = append(paused, d) }}
	started, err := a.Install(context.Background(), true)
	if err != nil || !started || !fl.loaded {
		t.Fatalf("started %v loaded %v err %v calls %v", started, fl.loaded, err, fl.calls)
	}
	if len(paused) != 4 {
		t.Errorf("paused %v calls %v", paused, fl.calls)
	}
}

func TestInstallGivesUpWhenLaunchdKeepsRefusing(t *testing.T) {
	fl := &slowLaunchd{refusals: 100}
	a := Agent{Label: "io.example.app", Plist: filepath.Join(t.TempDir(), "x.plist"),
		Program: []string{"/bin/hcc"}, Log: "/tmp/x.log", Launchctl: fl.run, Pause: func(time.Duration) {}}
	if _, err := a.Install(context.Background(), true); err == nil || !strings.Contains(err.Error(), "Input/output error") {
		t.Fatalf("err %v", err)
	}
	n := 0
	for _, c := range fl.calls {
		if c == "bootstrap" {
			n++
		}
	}
	if n != 3 {
		t.Errorf("%d bootstraps", n)
	}
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// A Control Center that is itself the agent must be able to uninstall
// itself: bootout kills the process running the call, so the definition
// has to be gone before launchd is asked to let go - otherwise the
// "uninstalled" agent resurrects at the next login.
func TestStopRemovesTheDefinitionBeforeBootout(t *testing.T) {
	dir := t.TempDir()
	plist := filepath.Join(dir, "x.plist")
	goneAtBootout := false
	var loaded bool
	fl := func(_ context.Context, args ...string) error {
		switch args[0] {
		case "bootout":
			_, err := os.Stat(plist)
			goneAtBootout = errors.Is(err, os.ErrNotExist)
			loaded = false
		case "print":
			if !loaded {
				return errors.New("not loaded")
			}
		case "bootstrap":
			loaded = true
		}
		return nil
	}
	a := Agent{Label: "io.example.app", Plist: plist,
		Program: []string{"/bin/hcc"}, Log: filepath.Join(dir, "h.log"), Launchctl: fl}
	if _, err := a.Install(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if err := a.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !goneAtBootout {
		t.Error("bootout ran with the plist still on disk")
	}
}
