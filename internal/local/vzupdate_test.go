package local

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
)

// testLog is the logger the build tests hand the builder: the tests that do
// not look at the log pass a discarding one, and the cleanup test reads its
// own.
var testLog = slog.New(slog.DiscardHandler)

// TestMain points HCC_BUILD_CACHE at a throwaway dir for the whole package:
// the stall detector watches the host cache dir, and no test may walk the
// user's real ~/Library/Caches/hcc-build.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "hcc-build-cache")
	if err != nil {
		os.Exit(1)
	}
	if err := os.Setenv("HCC_BUILD_CACHE", dir); err != nil {
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func sumFor(c string) string { return "sha512-" + strings.Repeat(c, 86) + "==" }

// setBuildBudget shortens the stall budget for a test and restores it after.
func setBuildBudget(t *testing.T, stall, capD time.Duration) {
	t.Helper()
	oldS, oldC, oldP := buildStallTimeout, buildCapTimeout, buildPollInterval
	buildStallTimeout, buildCapTimeout, buildPollInterval = stall, capD, 20*time.Millisecond
	t.Cleanup(func() { buildStallTimeout, buildCapTimeout, buildPollInterval = oldS, oldC, oldP })
}

// requireSh skips a test that drives the build: it runs the build script,
// and for the cleanup a fake docker, as executables, and Windows cannot exec
// a shell script ("%1 is not a valid Win32 application"). The vz images are
// built on macOS (ADR-0016), so those tests are macOS-only. The tests that
// only check validation, read a manifest or watch a cache still run on all
// three platforms.
func requireSh(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the build script is a shell script, which Windows cannot exec; the vz images are built on macOS (ADR-0016)")
	}
}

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

func writeImage(t *testing.T, root string) {
	t.Helper()
	dir := filepath.Join(root, "claude-code")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "harnesses.json"), []byte(`[{"name":"claude-code","version":"2.1.310"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rootfs.ext4"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func fakeScript(t *testing.T, body string) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "build.sh")
	if err := os.WriteFile(script, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	//nolint:gosec // the fake build script must be executable
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

// The build leaves the image in its staging directory and reports the
// manifest; the swap puts it in place and keeps the old directory for one
// rollback, and the build's other images never reach the live root.
func TestBuildThenSwapHarnessImage(t *testing.T) {
	requireSh(t)
	root := t.TempDir()
	script := fakeScript(t, fakeBuild)
	writeImage(t, root)

	staging, entries, err := BuildHarnessImage(root, script, "claude-code", "2.1.353", sumFor("A"), false, nil, testLog)
	if err != nil {
		t.Fatalf("the build failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Version != "2.1.353" {
		t.Fatalf("the build reports %v", entries)
	}
	if err := SwapHarnessImage(root, "claude-code", staging); err != nil {
		t.Fatalf("the swap failed: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "claude-code", "rootfs.ext4")); string(b) != "" {
		t.Fatal("the image was not swapped")
	}
	if b, _ := os.ReadFile(filepath.Join(root, "claude-code.prev", "rootfs.ext4")); string(b) != "old" {
		t.Fatal("the old image was not kept for the rollback")
	}
	if _, err := os.Stat(staging); !os.IsNotExist(err) {
		t.Fatal("the staging directory outlived the swap")
	}

	// A rollback swaps the previous directory back, the same path in reverse.
	_, entries, err = BuildHarnessImage(root, script, "claude-code", "2.1.310", sumFor("E"), true, nil, testLog)
	if err != nil {
		t.Fatalf("the rollback build failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Version != "2.1.310" {
		t.Fatalf("the rollback reports %v", entries)
	}
	if err := SwapHarnessImage(root, "claude-code", ""); err != nil {
		t.Fatalf("the rollback swap failed: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "claude-code", "rootfs.ext4")); string(b) != "old" {
		t.Fatal("the rollback did not bring the old image back")
	}
	if _, _, err := BuildHarnessImage(root, script, "claude-code", "2.1.310", sumFor("E"), true, nil, testLog); err == nil {
		t.Fatal("a rollback with no previous image is not refused")
	}
}

// An update build carries only the image's own rootfs; the swap must leave
// the shared kernel beside it byte-identical, and the live image must wear
// everything the runner's config names: rootfs, tools and the manifest.
func TestUpdateSwapKeepsTheImageComplete(t *testing.T) {
	requireSh(t)
	root := t.TempDir()
	writeImage(t, root)
	kdir := filepath.Join(root, "kernel")
	if err := os.MkdirAll(kdir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kdir, "Image"), []byte("kernel-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := fakeScript(t, `#!/bin/sh
out="$1"
mkdir -p "$out/claude-code"
printf '[{"name":"claude-code","version":"%s"}]\n' "$CC_VERSION" > "$out/claude-code/harnesses.json"
: > "$out/claude-code/rootfs.ext4"
: > "$out/claude-code/tools.ext4"
echo "# catalog" > "$out/claude-code/tools.txt"
`)
	staging, _, err := BuildHarnessImage(root, script, "claude-code", "2.1.353", sumFor("A"), false, nil, testLog)
	if err != nil {
		t.Fatal(err)
	}
	if err := SwapHarnessImage(root, "claude-code", staging); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"rootfs.ext4", "tools.ext4", "tools.txt", "harnesses.json"} {
		if _, err := os.Stat(filepath.Join(root, "claude-code", f)); err != nil {
			t.Fatalf("the live image lost %s: %v", f, err)
		}
	}
	got, err := os.ReadFile(filepath.Join(root, "kernel", "Image"))
	if err != nil || string(got) != "kernel-bytes" {
		t.Fatalf("the swap touched the shared kernel: %v", err)
	}
}

// A base the runner did not have has no directory to keep (ADR-0035), and its
// packages come from a cache of their own.
func TestSwapPutsANewImageInPlace(t *testing.T) {
	root := t.TempDir()
	staging := filepath.Join(root, "claude-code-wolfi.new")
	if err := os.MkdirAll(filepath.Join(staging, "claude-code-wolfi"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := SwapHarnessImage(root, "claude-code-wolfi", staging); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || entries[0].Name() != "claude-code-wolfi" {
		t.Errorf("the image root holds %v, %v", entries, err)
	}
	t.Setenv("HCC_BUILD_CACHE", root)
	if a, w := apkCacheDir("claude-code"), apkCacheDir("claude-code-wolfi"); a != filepath.Join(root, "apk") || w != filepath.Join(root, "apk-wolfi") {
		t.Errorf("caches: %s, %s", a, w)
	}
}

// Cut off between its two moves, a swap or a rollback leaves no live image.
// The one from before comes back, by itself and before the next attempt.
func TestInterruptedSwapIsHealed(t *testing.T) {
	mk := func(t *testing.T, dirs ...string) string {
		root := t.TempDir()
		for _, d := range dirs {
			if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, d, "was"), []byte(d), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return root
	}
	for name, test := range map[string]struct {
		dirs   []string
		healed bool
		want   string
	}{
		"nothing wrong":     {[]string{"cc", "cc.prev"}, false, "cc"},
		"cut in a swap":     {[]string{"cc.prev", "cc.new"}, true, "cc.prev"},
		"cut in a rollback": {[]string{"cc.prev", "cc.rolling-back"}, true, "cc.rolling-back"},
		"never there":       {nil, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			root := mk(t, test.dirs...)
			healed, err := HealHarnessImage(root, "cc")
			was, _ := os.ReadFile(filepath.Join(root, "cc", "was"))
			if err != nil || healed != test.healed || string(was) != test.want {
				t.Errorf("healed %v, live is %q, err %v", healed, was, err)
			}
		})
	}
	// The rest of a finished rollback is no image to go back to: it is gone
	// before a later swap can be cut, and with the image itself.
	root := mk(t, "cc", "cc.rolling-back")
	if healed, err := HealHarnessImage(root, "cc"); err != nil || healed {
		t.Fatalf("healed %v, %v", healed, err)
	}
	if _, err := os.Stat(filepath.Join(root, "cc.rolling-back")); !os.IsNotExist(err) {
		t.Errorf("the rest of a rollback stays: %v", err)
	}
	// A rollback after a cut rollback works again.
	root = mk(t, "cc.prev", "cc.rolling-back")
	if err := SwapHarnessImage(root, "cc", ""); err != nil {
		t.Fatal(err)
	}
	if was, _ := os.ReadFile(filepath.Join(root, "cc", "was")); string(was) != "cc.prev" {
		t.Errorf("rolled back to %q", was)
	}
}

// Removing a base deletes that image and the version beside it, and no name
// leads anywhere else.
func TestRemoveHarnessImage(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"claude-code", "claude-code-wolfi", "claude-code-wolfi.prev", "claude-code-wolfi.rolling-back", "kernel"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, d, "f"), []byte("12345"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"claude-code", "kernel", "", "-wolfi", "../x-wolfi", "a/b-wolfi", "claude-code-wolfi.prev"} {
		if _, err := RemoveHarnessImage(root, name); err == nil {
			t.Errorf("%q was removed", name)
		}
	}
	freed, err := RemoveHarnessImage(root, "claude-code-wolfi")
	if err != nil || freed < 10 {
		t.Errorf("freed %d, %v", freed, err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 2 {
		t.Errorf("left: %v, %v", entries, err)
	}
}

// The version and the integrity are validated before anything runs: the
// script never sees free text.
func TestBuildHarnessImageValidates(t *testing.T) {
	root := t.TempDir()
	script := fakeScript(t, fakeBuild)
	writeImage(t, root)
	if _, _, err := BuildHarnessImage(root, script, "claude-code", "2.1.353; rm -rf /", sumFor("A"), false, nil, testLog); err == nil {
		t.Fatal("a version with a shell metacharacter reached the script")
	}
	if _, _, err := BuildHarnessImage(root, script, "claude-code", "2.1.353", "sha256-abc", false, nil, testLog); err == nil {
		t.Fatal("a sha256 integrity reached the script")
	}
}

// A build that times out leaves no staging directory behind.
func TestBuildHarnessImageTimeout(t *testing.T) {
	requireSh(t)
	root := t.TempDir()
	script := fakeScript(t, "#!/bin/sh\nsleep 5\n")
	setBuildBudget(t, 100*time.Millisecond, 10*time.Second)
	writeImage(t, root)
	if _, _, err := BuildHarnessImage(root, script, "claude-code", "2.1.353", sumFor("A"), false, nil, testLog); err == nil {
		t.Fatal("a build that never finishes is not a timeout")
	}
	if _, err := os.Stat(filepath.Join(root, "claude-code.new")); !os.IsNotExist(err) {
		t.Fatal("the staging directory outlived the timeout")
	}
}

// Docker missing or not running reads as Docker, not as a script's raw
// output: the build script's own words, mapped to the person's way out. A
// docker the script cannot find is not the same as a daemon that is down:
// launchd starts the runner with a PATH that holds no Docker home, so the
// first is a PATH problem and the second is a stopped Desktop.
func TestBuildHarnessImageDockerMissing(t *testing.T) {
	requireSh(t)
	root := t.TempDir()
	script := fakeScript(t, "#!/bin/sh\necho 'needs Docker (a Linux container builds the images)' >&2\nexit 1\n")
	writeImage(t, root)
	_, _, err := BuildHarnessImage(root, script, "claude-code", "2.1.353", sumFor("A"), false, nil, testLog)
	if err == nil || !strings.Contains(err.Error(), "docker was not found on the runner's PATH") {
		t.Fatalf("the error is %v, not the PATH way out", err)
	}
}

// An empty PATH component means the working directory and a duplicate is
// noise: neither reaches the child.
func TestWithDockerDirsDropsEmptyAndDuplicate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	// Windows reads the home from USERPROFILE, not HOME; setting both keeps
	// the test honest on every platform.
	t.Setenv("USERPROFILE", home)
	old := dockerPathDirs
	dockerPathDirs = []string{"/usr/local/bin"}
	t.Cleanup(func() { dockerPathDirs = old })
	// The separator is the platform's: on Windows an empty component is
	// ";;", not "::".
	got := withDockerDirs(strings.Join([]string{"/usr/bin", "", "/usr/bin"}, string(os.PathListSeparator)))
	want := strings.Join([]string{"/usr/bin", "/usr/local/bin", filepath.Join(home, ".docker", "bin")}, string(os.PathListSeparator))
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// The build script's environment reaches docker even when the runner was
// started by launchd, whose PATH holds none of Docker's usual homes: the
// appended homes are what the child finds it by, and the runner's own
// entries survive.
func TestBuildEnvReachesDockerOffTheRunnerPath(t *testing.T) {
	requireSh(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	// The runner's own PATH holds only this dir, with just the sh the probe
	// runs: a host that keeps a real docker in /usr/bin must not answer the
	// probe, or the test proves nothing on that host.
	shPath, err := exec.LookPath("sh")
	if err != nil {
		t.Skipf("no sh to probe with: %v", err)
	}
	base := filepath.Join(home, "basebin")
	if err := os.MkdirAll(base, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shPath, filepath.Join(base, "sh")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", base)
	fake := filepath.Join(home, "fakebin")
	if err := os.MkdirAll(fake, 0o700); err != nil {
		t.Fatal(err)
	}
	docker := filepath.Join(fake, "docker")
	if err := os.WriteFile(docker, []byte("#!/bin/sh\necho fake\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// #nosec G302 -- the fake docker must be executable for the test to find it
	if err := os.Chmod(docker, 0o700); err != nil {
		t.Fatal(err)
	}
	old := dockerPathDirs
	dockerPathDirs = []string{fake}
	t.Cleanup(func() { dockerPathDirs = old })

	cmd := exec.Command("sh", "-c", "command -v docker; echo $PATH")
	cmd.Env = buildEnv("2.1.353", "sum", "claude-code")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("the child failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 2 || lines[0] != filepath.Join(fake, "docker") {
		t.Fatalf("the child found docker at %q, want the appended home:\n%s", lines[0], out)
	}
	if !strings.Contains(lines[1], base) {
		t.Fatalf("the runner's own PATH did not survive:\n%s", out)
	}
}

// The previous image reports the version it carries, so the menu can name
// it; a runner with no kept previous image reports none.
func TestPreviousHarnessVersion(t *testing.T) {
	root := t.TempDir()
	if v, ok := PreviousHarnessVersion(root, "claude-code"); ok || v != "" {
		t.Fatalf("a runner with no previous image reports %q, %v", v, ok)
	}
	prev := filepath.Join(root, "claude-code.prev")
	if err := os.MkdirAll(prev, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prev, "harnesses.json"),
		[]byte(`[{"name":"claude-code","version":"2.1.352"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	v, ok := PreviousHarnessVersion(root, "claude-code")
	if !ok || v != "2.1.352" {
		t.Fatalf("the previous image reports %q, %v", v, ok)
	}
}

// A failed build wears one plain sentence in the state and the event log;
// the script's own tail is kept for the runner's log and nowhere else.
func TestBuildHarnessImageFailureWords(t *testing.T) {
	requireSh(t)
	cases := []struct{ script, want string }{
		{`#!/bin/sh
echo "== fetching x"
echo "curl: (22) The requested URL returned error: 404"
exit 22`, "the package could not be downloaded: curl: (22) The requested URL returned error: 404"},
		{`#!/bin/sh
echo "CHECKSUM MISMATCH for x"
exit 1`, "the downloaded package does not match the registry's checksum; nothing was changed"},
		{`#!/bin/sh
echo "make: *** [image] Error 1"
exit 2`, "the image build failed (exit status 2); see the runner log"},
		{`#!/bin/sh
echo "Cannot connect to the Docker daemon at unix:///x. Is the docker daemon running?"
exit 1`, "docker is not running; start Docker Desktop and try again"},
		{`#!/bin/sh
echo "failed to connect to the docker API at unix:///Users/x/.docker/run/docker.sock; check if the path is correct and if the daemon is running: dial unix /Users/x/.docker/run/docker.sock: connect: no such file or directory"
exit 1`, "docker is not running; start Docker Desktop and try again"},
		{`#!/bin/sh
echo "docker: command not found"
exit 127`, "docker is not installed; install Docker Desktop"},
		{`#!/bin/sh
echo "== kernel 6.18.59"
exit 137`, "the build was stopped by the system, probably out of memory; nothing was changed"},
	}
	for _, c := range cases {
		root := t.TempDir()
		script := fakeScript(t, c.script)
		_, _, err := BuildHarnessImage(root, script, "claude-code", "2.1.352", sumFor("A"), false, nil, testLog)
		if err == nil || err.Error() != c.want {
			t.Fatalf("the failure wears %v, want %q", err, c.want)
		}
		var be *runner.UpdateBuildError
		if errors.As(err, &be) && be.Raw == "" {
			t.Fatalf("the failure keeps no raw tail: %+v", be)
		}
	}
}

// An update build names the image it updates: the script then builds that
// one rootfs and skips the kernel and the base, because the swap keeps only
// the image's own directory and throws the rest of the staging away.
func TestBuildHarnessImageNamesTheImageItUpdates(t *testing.T) {
	requireSh(t)
	root := t.TempDir()
	script := fakeScript(t, `#!/bin/sh
out="$1"
mkdir -p "$out/claude-code"
printf '[{"name":"claude-code","version":"%s"}]\n' "$CC_VERSION" > "$out/claude-code/harnesses.json"
: > "$out/claude-code/rootfs.ext4"
printf '%s\n' "$HCC_UPDATE_IMAGE" > "$out/what-was-built"
`)
	if _, _, err := BuildHarnessImage(root, script, "claude-code", "2.1.353", sumFor("A"), false, nil, testLog); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, "claude-code.new", "what-was-built"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != "claude-code" {
		t.Fatalf("the build was told to update %q, want claude-code", strings.TrimSpace(string(got)))
	}
}

// A build that stops moving ends as failed with the stall in plain words, and
// the staging dir is gone: nothing was changed and nothing is left behind.
func TestBuildHarnessImageTimeoutWearsPlainWords(t *testing.T) {
	requireSh(t)
	setBuildBudget(t, 100*time.Millisecond, 10*time.Second)
	root := t.TempDir()
	script := fakeScript(t, "#!/bin/sh\nsleep 5\n")
	_, _, err := BuildHarnessImage(root, script, "claude-code", "2.1.352", sumFor("A"), false, nil, testLog)
	var be *runner.UpdateBuildError
	if !errors.As(err, &be) || be.Mapped != "no progress for 100ms; nothing was changed" {
		t.Fatalf("the stall wears %v, want the plain sentence", err)
	}
	if _, err := os.Stat(filepath.Join(root, "claude-code.new")); !os.IsNotExist(err) {
		t.Fatalf("the staging dir survived the stall: %v", err)
	}
}

// A build that stops moving - no output and no staging growth for the stall
// budget - fails naming the phase it last named: the person sees where it
// stalled, not just that it did.
func TestBuildHarnessImageStallFails(t *testing.T) {
	requireSh(t)
	// The stall is measured from the build's last output, and the phase line
	// is that output: the budget must clear process start-up and the copy of
	// the line, so it is generous here (the no-output tests use 100ms).
	setBuildBudget(t, time.Second, 10*time.Second)
	root := t.TempDir()
	script := fakeScript(t, "#!/bin/sh\necho \"== fetching nodejs\"\nsleep 5\n")
	writeImage(t, root)
	_, _, err := BuildHarnessImage(root, script, "claude-code", "2.1.353", sumFor("A"), false, nil, testLog)
	want := "no progress for 1s while fetching nodejs; nothing was changed"
	if err == nil || err.Error() != want {
		t.Fatalf("the stall wears %v, want %q", err, want)
	}
	if _, err := os.Stat(filepath.Join(root, "claude-code.new")); !os.IsNotExist(err) {
		t.Fatal("the staging directory outlived the stall")
	}
}

// A build that keeps moving but runs past the overall cap fails with the cap,
// not the stall: slow progress is allowed, a runaway total is not.
func TestBuildHarnessImageCapFails(t *testing.T) {
	requireSh(t)
	setBuildBudget(t, 10*time.Second, 150*time.Millisecond)
	root := t.TempDir()
	// Prints a phase line every 20ms, so the stall never fires; the cap does.
	script := fakeScript(t, "#!/bin/sh\ni=0\nwhile [ $i -lt 200 ]; do echo \"== fetching nodejs\"; i=$((i+1)); sleep 0.02; done\n")
	writeImage(t, root)
	_, _, err := BuildHarnessImage(root, script, "claude-code", "2.1.353", sumFor("A"), false, nil, testLog)
	want := "the image build took longer than 150ms; nothing was changed"
	if err == nil || err.Error() != want {
		t.Fatalf("the cap wears %v, want %q", err, want)
	}
	if _, err := os.Stat(filepath.Join(root, "claude-code.new")); !os.IsNotExist(err) {
		t.Fatal("the staging directory outlived the cap")
	}
}

// A slow download lands its bytes in the host cache dir, not in staging, and
// prints no line for its whole length: the stall detector must read that
// growth as progress and let the build finish, or it would kill the very slow
// first fill it was meant to save. The clock and the probe are injected, so
// this is the decision on a frozen clock with growth on every tick - no
// real-time budget, no race against a script's writes.
func TestBuildWatchCacheGrowthIsProgress(t *testing.T) {
	clock := time.Now()
	grown := int64(0)
	w := &buildWatch{
		stagingDir: t.TempDir(), cacheDir: t.TempDir(),
		stallTimeout: time.Minute, lastOutput: clock,
		now:   func() time.Time { return clock },
		probe: func() int64 { grown += 4096; return grown },
	}
	cancel := func() {}
	for i := 0; i < 10000; i++ {
		clock = clock.Add(time.Millisecond) // time passes while the bytes land
		if w.checkTick(cancel) {
			t.Fatalf("cache growth on tick %d read as a stall", i)
		}
	}
}

// The same detector, with no growth and no output: past the stall budget it
// fails, naming the phase the build last named, so the person sees where it
// stopped. Injected clock and probe, so the budget is exact and deterministic.
func TestBuildWatchStallNamesThePhase(t *testing.T) {
	clock := time.Now()
	w := &buildWatch{
		stagingDir: t.TempDir(), cacheDir: t.TempDir(),
		stallTimeout: 5 * time.Minute, lastOutput: clock, lastPhase: "fetching nodejs",
		now:   func() time.Time { return clock },
		probe: func() int64 { return 0 }, // nothing grows
	}
	cancel := func() {}
	clock = clock.Add(4 * time.Minute) // four minutes of silence, under the budget
	if w.checkTick(cancel) {
		t.Fatal("stalled under the budget")
	}
	clock = clock.Add(2 * time.Minute) // six minutes: past it, no output and no growth
	if !w.checkTick(cancel) {
		t.Fatal("a build with no output and no growth did not stall")
	}
	w.mu.Lock()
	phase := w.stallPhase
	w.mu.Unlock()
	if phase != "fetching nodejs" {
		t.Fatalf("the stall names %q, want the last phase", phase)
	}
}

// The script's "==" lines are the phases the state wears while it runs.
func TestBuildHarnessImageReportsPhases(t *testing.T) {
	requireSh(t)
	root := t.TempDir()
	script := fakeScript(t, "#!/bin/sh\necho \"== fetching packages\"\n"+strings.TrimPrefix(fakeBuild, "#!/bin/sh\n"))
	var phases []string
	_, _, err := BuildHarnessImage(root, script, "claude-code", "2.1.353", sumFor("A"), false,
		func(p string) { phases = append(phases, p) }, testLog)
	if err != nil {
		t.Fatal(err)
	}
	if len(phases) == 0 || phases[0] != "fetching packages" {
		t.Fatalf("the phases are %v", phases)
	}
}

// fakeDocker writes an executable docker into dir that records its arguments
// and answers "ps" with one container id, so the cleanup's remove is reached
// too. It answers the path of the argument log.
func fakeDocker(t *testing.T, dir string) string {
	t.Helper()
	args := filepath.Join(dir, "docker-args.log")
	body := "#!/bin/sh\necho \"$@\" >> " + args + "\n" +
		"if [ \"$1\" = ps ]; then echo abc123; fi\nexit 0\n"
	fake := filepath.Join(dir, "docker")
	if err := os.WriteFile(fake, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	//nolint:gosec // the fake docker must be executable
	if err := os.Chmod(fake, 0o700); err != nil {
		t.Fatal(err)
	}
	return args
}

// onlyDockerIn leaves the runner's own PATH and the usual docker homes
// empty, so the only docker a test can reach is the one it puts in
// $HOME/.docker/bin: reachable through the extended PATH alone, which is what
// launchd leaves the runner with.
func onlyDockerIn(t *testing.T, home string) {
	t.Helper()
	old := dockerPathDirs
	dockerPathDirs = []string{t.TempDir()}
	t.Cleanup(func() { dockerPathDirs = old })
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
}

// A cancelled build takes its container with it: the script names the
// container by the staging dir, and the runner removes exactly that one.
func TestCancelledBuildRemovesItsContainer(t *testing.T) {
	requireSh(t)
	setBuildBudget(t, 100*time.Millisecond, 10*time.Second)
	dir := t.TempDir()
	args := fakeDocker(t, dir)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	root := t.TempDir()
	script := fakeScript(t, "#!/bin/sh\nsleep 5\n")
	if _, _, err := BuildHarnessImage(root, script, "claude-code", "2.1.352", sumFor("A"), false, nil, testLog); err == nil {
		t.Fatal("a build that never finishes is not a timeout")
	}
	data, err := os.ReadFile(args)
	if err != nil {
		t.Fatalf("the fake docker was never asked: %v", err)
	}
	want := "ps -q --filter label=hcc.build=" + filepath.Join(root, "claude-code.new")
	if !strings.Contains(string(data), want) {
		t.Fatalf("the cleanup asked for %q, not the build's own containers:\n%s", want, data)
	}
}

// The cleanup runs where the runner runs. Under launchd the runner's own PATH
// is /usr/bin:/bin:/usr/sbin:/sbin and docker is not there, so the cleanup
// resolves docker against the PATH the build script gets and calls it by its
// absolute path: a fake docker that only the extended PATH reaches is found,
// asked to list the build's containers and told to remove it.
func TestCleanupBuildContainersFindsDockerOnTheExtendedPath(t *testing.T) {
	requireSh(t)
	setBuildBudget(t, 100*time.Millisecond, 10*time.Second)
	home := t.TempDir()
	bin := filepath.Join(home, ".docker", "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	args := fakeDocker(t, bin)
	// The build script's own tools, and no docker: the PATH launchd leaves the
	// runner carries sleep, which the script needs to keep moving until the
	// stall cuts it.
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep on this host")
	}
	onlyDockerIn(t, home)
	if err := os.Symlink(sleep, filepath.Join(os.Getenv("PATH"), "sleep")); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	script := fakeScript(t, "#!/bin/sh\nsleep 5\n")
	if _, _, err := BuildHarnessImage(root, script, "claude-code", "2.1.352", sumFor("A"), false, nil, testLog); err == nil {
		t.Fatal("a build that never finishes is not a timeout")
	}
	data, err := os.ReadFile(args)
	if err != nil {
		t.Fatalf("the cleanup never reached the docker only the extended PATH holds: %v", err)
	}
	staging := filepath.Join(root, "claude-code.new")
	for _, want := range []string{"ps -q --filter label=hcc.build=" + staging, "rm -f abc123"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("the cleanup did not run %q:\n%s", want, data)
		}
	}
}

// A cleanup that cannot reach docker says so: a container left running keeps
// holding the image's disk, and a silent return hid that from the runner's log.
func TestCleanupBuildContainersSaysWhenDockerIsMissing(t *testing.T) {
	requireSh(t)
	onlyDockerIn(t, t.TempDir())
	var buf bytes.Buffer
	cleanupBuildContainers(slog.New(slog.NewTextHandler(&buf, nil)), filepath.Join(t.TempDir(), "claude-code.new"))
	if !strings.Contains(buf.String(), "docker") {
		t.Errorf("the cleanup said nothing about the docker it could not reach:\n%s", buf.String())
	}
}

// A container the remove failed on is named in the log too: the build is over
// and the container is still there, which is the one thing a person needs to
// hear about.
func TestCleanupBuildContainersSaysWhenARemoveFails(t *testing.T) {
	requireSh(t)
	dir := t.TempDir()
	fake := filepath.Join(dir, "docker")
	body := "#!/bin/sh\nif [ \"$1\" = ps ]; then echo abc123; fi\nif [ \"$1\" = rm ]; then exit 1; fi\nexit 0\n"
	if err := os.WriteFile(fake, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	//nolint:gosec // the fake docker must be executable
	if err := os.Chmod(fake, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	var buf bytes.Buffer
	cleanupBuildContainers(slog.New(slog.NewTextHandler(&buf, nil)), filepath.Join(t.TempDir(), "claude-code.new"))
	if !strings.Contains(buf.String(), "still running") {
		t.Errorf("the cleanup did not say the container is still running:\n%s", buf.String())
	}
}
