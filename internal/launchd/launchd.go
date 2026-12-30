// Package launchd runs a program as a launchd agent of the signed-in user
// on macOS: started at login and again if it crashes, as the user and never
// as root. The local runner and the Control Center use it to stay up so a
// phone finds them after a reboot.
package launchd

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

// Agent is one per-user launchd agent.
type Agent struct {
	// Label is the launchd service label, and the plist file's name.
	Label string
	// Plist is the full path of ~/Library/LaunchAgents/<Label>.plist.
	Plist string
	// Program is the command launchd runs, argv-style.
	Program []string
	// Log is where launchd sends the agent's output.
	Log string
	// Launchctl runs /bin/launchctl (replaceable in tests).
	Launchctl func(ctx context.Context, args ...string) error
	// Pause waits between launchctl calls; tests make it instant. When nil
	// it waits for real.
	Pause func(d time.Duration)
}

// PlistPath is the LaunchAgents path for a label in a home directory.
func PlistPath(home, label string) string {
	return filepath.Join(home, "Library", "LaunchAgents", label+".plist")
}

func domain() string { return "gui/" + strconv.Itoa(os.Getuid()) }

func (a Agent) target() string { return domain() + "/" + a.Label }

// LaunchctlPath runs a fixed program with our own arguments; there is no
// shell, so nothing here can be injected.
func LaunchctlPath(ctx context.Context, args ...string) error {
	out, err := exec.CommandContext(ctx, "/bin/launchctl", args...).CombinedOutput() //nolint:gosec // a fixed program; its arguments are ours, no shell
	if err != nil {
		return fmt.Errorf("launchctl %s: %w: %s", args[0], err, bytes.TrimSpace(out))
	}
	return nil
}

func (a Agent) wait(ctx context.Context, d time.Duration) {
	if a.Pause != nil {
		a.Pause(d)
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// plistBytes is the agent's definition: run Program, start at load, restart
// unless it exits cleanly, its output in Log.
func (a Agent) plistBytes() []byte {
	var b bytes.Buffer
	str := func(indent, s string) {
		b.WriteString(indent + "<string>")
		_ = xml.EscapeText(&b, []byte(s))
		b.WriteString("</string>\n")
	}
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- ` + a.Label + `. Written by hcc; stopped and removed by hcc. -->
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + a.Label + `</string>
	<key>ProgramArguments</key>
	<array>
`)
	for _, arg := range a.Program {
		str("\t\t", arg)
	}
	b.WriteString(`	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ThrottleInterval</key>
	<integer>10</integer>
	<key>StandardOutPath</key>
`)
	str("\t", a.Log)
	b.WriteString("\t<key>StandardErrorPath</key>\n")
	str("\t", a.Log)
	b.WriteString("</dict>\n</plist>\n")
	return b.Bytes()
}

// write puts the definition on disk, owner-only-writable: launchd refuses
// definitions others can write.
func (a Agent) write() error {
	if err := os.MkdirAll(filepath.Dir(a.Plist), 0o755); err != nil { //nolint:gosec // launchd's own directory layout
		return err
	}
	return WriteFileAtomic(a.Plist, a.plistBytes(), 0o644)
}

// Install writes the definition and (re)starts the agent if the definition
// changed, restart is set, or it is not running. It reports whether it
// started the agent.
func (a Agent) Install(ctx context.Context, restart bool) (bool, error) {
	want := a.plistBytes()
	have, err := os.ReadFile(a.Plist)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if bytes.Equal(have, want) && !restart && a.Running(ctx) {
		return false, nil
	}
	if err := a.write(); err != nil {
		return false, err
	}
	_ = a.Launchctl(ctx, "bootout", a.target()) // not loaded is fine
	// bootout returns before launchd has let go of the agent, and a
	// bootstrap that comes too soon fails ("Bootstrap failed: 5:
	// Input/output error"), leaving it stopped. Wait until it is gone, and
	// try the bootstrap again if launchd still refuses it.
	for i := 0; i < 40 && a.Running(ctx); i++ {
		a.wait(ctx, 250*time.Millisecond)
	}
	for try := 0; try < 3; try++ {
		if err = a.Launchctl(ctx, "bootstrap", domain(), a.Plist); err == nil {
			return true, nil
		}
		if ctx.Err() != nil {
			break
		}
		a.wait(ctx, time.Second)
	}
	return false, err
}

// InstalledProgram is the program the agent's definition on disk starts, or
// "" when there is none (or none that can be read): what an Install would
// replace.
func (a Agent) InstalledProgram() string {
	data, err := os.ReadFile(a.Plist)
	if err != nil {
		return ""
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	key := ""
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		se, ok := tok.(xml.StartElement)
		if !ok || (se.Name.Local != "key" && se.Name.Local != "string") {
			continue
		}
		var v string
		if err := dec.DecodeElement(&v, &se); err != nil {
			return ""
		}
		if se.Name.Local == "key" {
			key = v
		} else if key == "ProgramArguments" {
			return v // the first argument is the program
		}
	}
}

// Running reports whether launchd has the agent loaded.
func (a Agent) Running(ctx context.Context) bool {
	return a.Launchctl(ctx, "print", a.target()) == nil
}

// Restart restarts the running agent (after its settings changed).
func (a Agent) Restart(ctx context.Context) error {
	return a.Launchctl(ctx, "kickstart", "-k", a.target())
}

// Stop removes the agent's definition first and then unloads it, so it
// does not come back at the next login. The order matters for the agent
// that stops itself: bootout kills the process running this call (the
// Control Center uninstalling its own switch), so a definition removed
// after the bootout might never be removed and the "uninstalled" agent
// would resurrect at login.
func (a Agent) Stop(ctx context.Context) error {
	rerr := os.Remove(a.Plist)
	if rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return rerr
	}
	err := a.Launchctl(ctx, "bootout", a.target())
	if err != nil && a.Running(ctx) {
		return err
	}
	return nil
}

// WriteFileAtomic writes data to path by way of a same-directory temp
// file, so a reader never sees a half-written file.
func WriteFileAtomic(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, werr := tmp.Write(data)
	if err := errors.Join(werr, tmp.Chmod(mode), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
