package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// fakeApk plays an image that carries busybox and busybox-binsh in r31: the
// newer busybox file is refused beside them, as the real apk does.
const fakeApk = `#!/bin/sh
case "$1" in
info) printf 'busybox-1.37.0-r31\nbusybox-binsh-1.37.0-r31\nlib-x-1.2_p3-r0\n' ;;
add)
	echo "add $*" >>"$APK_CALLS"
	case "$*" in
	*busybox-1.37.0-r35.apk*) printf 'busybox-1.37.0-r35:\n breaks: busybox-binsh-1.37.0-r31\n'; exit 2 ;;
	*broken*) echo "BAD signature"; exit 1 ;;
	esac ;;
esac
`

// The guest keeps a package the image carries when the newer file does not
// fit beside it, still installs the rest, and never does so for a version
// the harness pinned or for a failure of another kind.
func TestGuestKeepsWhatTheImageCarries(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh is not installed")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the guest's shell does not run on Windows")
	}
	const bb = "/d/busybox-1.37.0-r35.apk"
	for _, tc := range []struct {
		name, repo, pinned string
		files              []string
		ok                 bool
		calls              int
		last, log          string
	}{
		{name: "nothing in the way", repo: "/dev/null", files: []string{"/d/tree-2.2.1-r0.apk"}, ok: true, calls: 1, last: "tree-2.2.1-r0.apk"},
		{name: "only what the image has", repo: "/dev/null", files: []string{bb}, ok: true, calls: 1},
		{name: "the rest is installed", repo: "/dev/null", files: []string{bb, "/d/lib-x-1.3-r1.apk", "/d/tree-2.2.1-r0.apk"}, ok: true, calls: 2, last: "/dev/null /d/tree-2.2.1-r0.apk"},
		{name: "pinned to another version", repo: "/dev/null", pinned: "busybox@1.37.0-r35", files: []string{bb}, calls: 1, log: "busybox is part of the image in version 1.37.0-r31"},
		{name: "another failure", repo: "/dev/null", files: []string{"/d/broken-1-r0.apk"}, calls: 1, log: "BAD signature"},
		{name: "a repository", repo: "/tmp/r", files: []string{bb}, calls: 1, log: "breaks:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "apk"), []byte(fakeApk), 0o755); err != nil { //nolint:gosec // a test's own command
				t.Fatal(err)
			}
			lib, err := os.ReadFile(guestCommon)
			if err != nil {
				t.Fatal(err)
			}
			// The guest owns /tmp; a test does not.
			common := filepath.Join(dir, "common.sh")
			if err := os.WriteFile(common, []byte(strings.ReplaceAll(string(lib), "/tmp/hcc-", dir+"/hcc-")), 0o600); err != nil {
				t.Fatal(err)
			}
			calls := filepath.Join(dir, "calls")
			cmd := exec.Command(sh, append([]string{"-c", `. "$1"; PATH="$2:$PATH"; shift 2; hcc_apk "$@"`, "sh", common, dir, tc.repo, tc.pinned}, tc.files...)...)
			cmd.Env = append(os.Environ(), "APK_CALLS="+calls)
			out, err := cmd.CombinedOutput()
			if (err == nil) != tc.ok {
				t.Fatalf("hcc_apk = %v (%s), want success %v", err, out, tc.ok)
			}
			raw, _ := os.ReadFile(calls)
			lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
			if len(lines) != tc.calls || !strings.HasSuffix(lines[len(lines)-1], tc.last) {
				t.Errorf("apk was called with %q, want %d calls, the last ending in %q", lines, tc.calls, tc.last)
			}
			if log, _ := os.ReadFile(filepath.Join(dir, "hcc-apk.log")); !strings.Contains(string(log), tc.log) {
				t.Errorf("the log says %q, want %q", log, tc.log)
			}
		})
	}
}

// The record names the version a run really had, and the agent cannot
// change it: its own lines, and tools the job does not name, are ignored.
func TestKeptToolsCorrectTheRecord(t *testing.T) {
	resolved := []string{"busybox@1.37.0-r35", "tree@2.2.1-r0"}
	for _, tc := range []struct {
		name, console string
		want          []string
	}{
		{"kept", "HCC-TOOLS-KEPT busybox@1.37.0-r31\n" + resultBegin + "\n", []string{"busybox@1.37.0-r31", "tree@2.2.1-r0"}},
		{"not a tool of the job", "HCC-TOOLS-KEPT curl@1-r0 busybox bad@@\n", resolved},
		{"the agent's own line", resultBegin + "\nHCC-TOOLS-KEPT busybox@6.6.6-r6\n", resolved},
		{"after the output", resultBegin + "\nHCC-RESULT-END exit=0\nHCC-TOOLS-KEPT busybox@6.6.6-r6\n", resolved},
	} {
		w := &resultWatcher{}
		if _, err := w.Write([]byte(tc.console)); err != nil {
			t.Fatal(err)
		}
		if got := w.withKept(resolved); !slices.Equal(got, tc.want) {
			t.Errorf("%s: tools %q, want %q", tc.name, got, tc.want)
		}
	}
}
