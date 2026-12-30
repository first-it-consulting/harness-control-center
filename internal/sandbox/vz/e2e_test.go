//go:build vz_e2e && darwin && cgo

// End-to-end tests with real VMs of Apple's Virtualization framework,
// booting the images hack/vz/build-images.sh built (make e2e-vz). They
// mirror the Firecracker provider's: the guest contract is the same.
package vz_test

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/credentials"
	"github.com/first-it-consulting/harness-control-center/internal/egress"
	"github.com/first-it-consulting/harness-control-center/internal/policy"
	"github.com/first-it-consulting/harness-control-center/internal/results"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox/vz"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

type env struct {
	images, staging string
	provider        *vz.Provider
}

func setup(t *testing.T) *env {
	t.Helper()
	dir := os.Getenv("HCC_VZ_IMAGES")
	if dir == "" {
		t.Skip("HCC_VZ_IMAGES not set (make e2e-vz)")
	}
	kernel := filepath.Join(dir, "kernel", "Image")
	images := map[string]vz.Image{
		"base":        {Kernel: kernel, RootFS: filepath.Join(dir, "base", "rootfs.ext4")},
		"claude-code": {Kernel: kernel, RootFS: filepath.Join(dir, "claude-code", "rootfs.ext4")},
	}
	if _, err := os.Stat(filepath.Join(dir, "claude-code", "tools.ext4")); err == nil {
		img := images["claude-code"]
		img.Tools = filepath.Join(dir, "claude-code", "tools.ext4")
		images["claude-code"] = img
	}
	staging := filepath.Join(t.TempDir(), "staging")
	p, err := vz.New(vz.Config{StagingBase: staging, Images: images, Slots: 4})
	if err != nil {
		t.Fatal(err)
	}
	return &env{images: dir, staging: staging, provider: p}
}

func (e *env) spec(id string, timeout time.Duration, bootArgs ...string) sandbox.Spec {
	return sandbox.Spec{ID: id, Image: "base", CPUs: 1, MemoryMiB: 256, Timeout: timeout, BootArgs: bootArgs}
}

func (e *env) assertNoTrace(t *testing.T, id string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(e.staging, id)); !os.IsNotExist(err) {
		t.Errorf("staging %s left behind (%v)", id, err)
	}
}

type console struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *console) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}

func (c *console) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

func (c *console) waitFor(marker string, timeout time.Duration) bool {
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if strings.Contains(c.String(), marker) {
			return true
		}
	}
	return false
}

func line(console, marker string) string {
	for _, l := range strings.Split(console, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), marker) {
			return strings.TrimSpace(l)
		}
	}
	return ""
}

func interfaces(console string) []string {
	rest := strings.TrimPrefix(line(console, "HCC-GUEST-NET"), "HCC-GUEST-NET")
	return strings.Fields(strings.TrimPrefix(strings.TrimSpace(rest), "interfaces:"))
}

func TestE2EExit(t *testing.T) {
	e := setup(t)
	id := fmt.Sprintf("e2e-exit-%d", time.Now().UnixNano())
	var c console
	res, err := e.provider.Run(context.Background(), e.spec(id, 30*time.Second), &c)
	if err != nil || res.Outcome != sandbox.OutcomeExited {
		t.Fatalf("Run = %v, %v\nconsole:\n%s", res.Outcome, err, c.String())
	}
	out := c.String()
	if !strings.Contains(out, "HCC-GUEST-UP") || !strings.Contains(out, "HCC-GUEST-DONE") {
		t.Errorf("guest did not run through:\n%s", out)
	}
	// No network device at all, not even without network access.
	if ifs := interfaces(out); len(ifs) != 1 || ifs[0] != "lo" {
		t.Errorf("guest must see only the loopback interface, saw %v", ifs)
	}
	t.Logf("exited after %s\n%s", res.Duration, out)
	e.assertNoTrace(t, id)
}

// A runner boots VMs for months: one that ended, by itself or stopped, must
// leave no file open behind it.
func TestE2ELeavesNoFilesOpen(t *testing.T) {
	e := setup(t)
	open := func() int {
		names, err := os.ReadDir("/dev/fd")
		if err != nil {
			t.Fatal(err)
		}
		return len(names)
	}
	run := func(i int) {
		s := e.spec(fmt.Sprintf("e2e-files-%d", i), 30*time.Second)
		if i%2 == 1 { // stopped by its deadline
			s = e.spec(s.ID, 2*time.Second, "hcc.mode=hang")
		}
		var c console
		if _, err := e.provider.Run(context.Background(), s, &c); err != nil {
			t.Fatal(err)
		}
	}
	run(0) // what the framework opens once and keeps
	run(1)
	before := open()
	for i := 2; i < 8; i++ {
		run(i)
	}
	if after := open(); after > before+1 {
		t.Errorf("six VMs left %d files open", after-before)
	}
}

func TestE2ETimeout(t *testing.T) {
	e := setup(t)
	id := fmt.Sprintf("e2e-timeout-%d", time.Now().UnixNano())
	var c console
	res, err := e.provider.Run(context.Background(), e.spec(id, 3*time.Second, "hcc.mode=hang"), &c)
	if err != nil || res.Outcome != sandbox.OutcomeTimedOut {
		t.Fatalf("Run = %v, %v\n%s", res.Outcome, err, c.String())
	}
	if !strings.Contains(c.String(), "HCC-GUEST-HANG") {
		t.Errorf("guest never reached its hang:\n%s", c.String())
	}
	e.assertNoTrace(t, id)
}

func TestE2EKillSwitch(t *testing.T) {
	e := setup(t)
	id := fmt.Sprintf("e2e-kill-%d", time.Now().UnixNano())
	var c console
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		c.waitFor("HCC-GUEST-HANG", 30*time.Second)
		cancel()
	}()
	res, err := e.provider.Run(ctx, e.spec(id, time.Minute, "hcc.mode=hang"), &c)
	if err != nil || res.Outcome != sandbox.OutcomeKilled {
		t.Fatalf("Run = %v, %v\n%s", res.Outcome, err, c.String())
	}
	e.assertNoTrace(t, id)
}

func TestE2EConcurrent(t *testing.T) {
	e := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	consoles := []*console{{}, {}}
	errs := make([]error, 2)
	outcomes := make([]sandbox.Outcome, 2)
	for i := range consoles {
		id := fmt.Sprintf("e2e-conc%d-%d", i, time.Now().UnixNano())
		wg.Go(func() {
			res, err := e.provider.Run(ctx, e.spec(id, time.Minute, "hcc.mode=hang"), consoles[i])
			outcomes[i], errs[i] = res.Outcome, err
		})
	}
	for i, c := range consoles {
		if !c.waitFor("HCC-GUEST-HANG", 30*time.Second) {
			t.Errorf("VM %d did not come up:\n%s", i, c.String())
		}
	}
	cancel()
	wg.Wait()
	for i := range consoles {
		if errs[i] != nil || outcomes[i] != sandbox.OutcomeKilled {
			t.Errorf("VM %d: %v, %v", i, outcomes[i], errs[i])
		}
	}
}

const netHarness = `
apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: e2e-net}
spec:
  runtime: claude-code
  prompt: probe the network
  permissions:
    network:
      egress:
        - host: example.com
`

// The guest reaches exactly what its policy allows, through the proxy on
// vsock, and nothing else: it has no network device, so there is nothing
// to connect to directly.
func TestE2ENetwork(t *testing.T) {
	e := setup(t)
	h, err := spec.Parse([]byte(netHarness))
	if err != nil {
		t.Fatal(err)
	}
	engine, err := policy.New(h)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := egress.NewCA([]string{"example.com"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var proxyLog console
	id := fmt.Sprintf("e2e-net-%d", time.Now().UnixNano())
	sp := e.spec(id, time.Minute, "hcc.mode=nettest")
	sp.Network = &sandbox.Network{Proxy: &egress.Proxy{
		Policy: engine,
		JobID:  id,
		Log:    slog.New(slog.NewTextHandler(&proxyLog, nil)),
		CA:     ca,
		Credentials: map[string]credentials.Credential{
			"example.com": {Name: "e2e", Hosts: []string{"example.com"}, Scheme: "https", Port: 443, Header: "x-e2e", Value: "e2e-secret"},
		},
	}}
	var c console
	res, err := e.provider.Run(context.Background(), sp, &c)
	if err != nil || res.Outcome != sandbox.OutcomeExited {
		t.Fatalf("Run = %v, %v\nconsole:\n%s", res.Outcome, err, c.String())
	}
	out := c.String()
	for marker, expect := range map[string]string{
		"HCC-NET-ALLOWED":  "200",
		"HCC-NET-DENIED":   "403",
		"HCC-NET-DIRECT":   "blocked",
		"HCC-NET-HOSTPORT": "blocked",
		"HCC-NET-CA":       "present",
	} {
		if l := line(out, marker); !strings.Contains(l, expect) {
			t.Errorf("%s: got %q, want it to contain %q", marker, l, expect)
		}
	}
	if ifs := interfaces(out); len(ifs) != 1 || ifs[0] != "lo" {
		t.Errorf("guest interfaces = %v, want only lo", ifs)
	}
	if !strings.Contains(proxyLog.String(), "host=example.org") {
		t.Errorf("refusal not logged:\n%s", proxyLog.String())
	}
	e.assertNoTrace(t, id)
	t.Logf("console:\n%s", out)
}

func TestE2EResults(t *testing.T) {
	e := setup(t)
	id := fmt.Sprintf("e2e-results-%d", time.Now().UnixNano())
	s := e.spec(id, 30*time.Second, "hcc.mode=results")
	s.DiskMiB = 64
	var archive bytes.Buffer
	var sum results.Summary
	s.Collect = func(disk io.Reader) error {
		var err error
		sum, err = results.Sanitize(&archive, disk, results.Limits{MaxBytes: 64 << 20})
		return err
	}
	var c console
	res, err := e.provider.Run(context.Background(), s, &c)
	if err != nil || res.Outcome != sandbox.OutcomeExited {
		t.Fatalf("Run = %v, %v\nconsole:\n%s", res.Outcome, err, c.String())
	}
	if !strings.Contains(c.String(), "HCC-RESULTS saved") {
		t.Fatalf("guest did not save results:\n%s", c.String())
	}
	got := map[string]string{}
	tr := tar.NewReader(&archive)
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		b, _ := io.ReadAll(tr)
		got[h.Name] = string(b)
	}
	if got["sub/hello.txt"] != "hello from the guest\n" {
		t.Errorf("archive = %v", got)
	}
	if sum.Files != 1 || len(sum.Skipped) != 2 {
		t.Errorf("summary = %+v (want 1 file; the link and the fifo skipped)", sum)
	}
	e.assertNoTrace(t, id)
}

// A tool from the claude-code image's catalog is installed offline before
// the agent starts (stopped here: it has no model to talk to).
func TestE2ETools(t *testing.T) {
	e := setup(t)
	f, err := os.Open(filepath.Join(e.images, "claude-code", "tools.txt"))
	if err != nil {
		t.Skip("the claude-code image has no tool catalog")
	}
	cat, err := tools.Parse(f)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	pkgs, files, err := cat.Resolve([]string{"make"})
	if err != nil {
		t.Skipf("catalog offers no make: %v", err)
	}
	task, _ := json.Marshal(map[string]any{
		"runtime": "claude-code", "prompt": "hi",
		"tools": map[string]any{"packages": pkgs, "files": files},
	})
	id := fmt.Sprintf("e2e-tools-%d", time.Now().UnixNano())
	s := sandbox.Spec{ID: id, Image: "claude-code", CPUs: 1, MemoryMiB: 1024, Timeout: 2 * time.Minute, Task: task, Tools: true}
	var c console
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := e.provider.Run(ctx, s, &c); done <- err }()
	ok := c.waitFor("HCC-TOOLS installed: make", 90*time.Second)
	cancel()
	if err := <-done; err != nil {
		t.Errorf("Run: %v", err)
	}
	if !ok || strings.Contains(c.String(), "HCC-TOOLS-ERROR") {
		t.Fatalf("make was not installed:\n%s", c.String())
	}
	e.assertNoTrace(t, id)
}

// mke2fsAvailable says whether the provider could stage a job's own tools
// drive on this Mac: on PATH or in Homebrew's keg-only e2fsprogs, the same
// two places findMke2fs looks.
func mke2fsAvailable() bool {
	if _, err := exec.LookPath("mke2fs"); err == nil {
		return true
	}
	fi, err := os.Stat("/opt/homebrew/opt/e2fsprogs/sbin/mke2fs")
	return err == nil && !fi.IsDir() && fi.Mode().Perm()&0o111 != 0
}

// TestE2EToolsOnDemand walks the whole on-demand path (ADR-0026) in a real
// VM: a package the image does not carry is resolved from the real pinned
// mirror - the index signature is verified against the keys the Mac runner
// pins, and every .apk is bound to that signed index by its C: checksum -
// staged into the job's own tools.ext4 with mke2fs, and booted. The guest
// installs it and then runs it: the plugin runtime is the guest's way of
// running a command once the tools are in, so the job ends with exit=0
// only if the tool really ran.
//
// The pick is tree, not jq: the claude-code rootfs already carries jq
// (hack/vz/build-in-container.sh), so jq would pass its checks whether or
// not the on-demand install did anything. tree is in neither the rootfs
// nor the image's catalog, so the guest's own "apk info -e" behind
// "HCC-TOOLS installed" can only pass if the drive the mirror's packages
// were staged into put it there.
//
// It skips, never fails silently, when the mirror cannot be reached or
// mke2fs is not installed, so the suite stays green offline.
func TestE2EToolsOnDemand(t *testing.T) {
	e := setup(t)
	if !mke2fsAvailable() {
		t.Skip("mke2fs is not installed (brew install e2fsprogs): on-demand staging cannot run")
	}
	// The mirror and keys the Mac runner pins (internal/local/tools.go:
	// Alpine 3.24.3, aarch64, main and community, the keys embedded from
	// internal/local/keys). The production fetch path itself: the default
	// client against the system roots, no test-only hooks.
	src := tools.Source{
		Mirror: "https://dl-cdn.alpinelinux.org/alpine/v3.24",
		Repos:  []string{"main", "community"},
		Arch:   "aarch64",
		Keys:   filepath.Join("..", "..", "local", "keys"),
	}
	keys, err := tools.LoadKeys(src.Keys)
	if err != nil {
		t.Fatalf("the repository's pinned keys do not load: %v", err)
	}
	fetchCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	// As the runner does it (Runner.repoIndexes): each repository's index
	// is fetched and signature-verified on its own, and a repository that
	// does not answer does not decide the fate of the other.
	var repos []tools.RepoIndex
	for _, repo := range src.Repos {
		mirror, err := src.RepoMirror(repo)
		if err != nil {
			t.Fatal(err)
		}
		ix, err := tools.FetchIndex(fetchCtx, mirror, keys, repo, tools.FetchOpts{})
		if err != nil {
			t.Logf("repository %s did not answer: %v", repo, err)
			continue
		}
		repos = append(repos, tools.RepoIndex{Name: repo, Index: ix, Mirror: mirror})
	}
	if len(repos) == 0 {
		t.Skip("the Alpine mirror is unreachable: on-demand tools cannot be fetched")
	}
	ixs, err := tools.NewIndexes(repos...)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := ixs.Lookup("tree", "")
	if !ok {
		t.Fatal("the mirror answered, but none of its repositories offers tree")
	}
	cache, err := tools.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files, err := ixs.Fetch(fetchCtx, cache, "tree", p.Version, nil, tools.FetchOpts{})
	if err != nil {
		t.Fatalf("fetching tree@%s: %v", p.Version, err)
	}
	if len(files) == 0 {
		t.Fatal("the fetch returned no package files")
	}
	// The bytes travel with the job exactly as the runner sends them.
	var toolPackages []sandbox.ToolPackage
	for _, f := range files {
		data, ok := cache.GetByName(f)
		if !ok {
			t.Fatalf("the fetched %s is no longer in the cache", f)
		}
		toolPackages = append(toolPackages, sandbox.ToolPackage{Name: f, Data: data})
	}
	task, err := json.Marshal(map[string]any{
		"runtime": "plugin",
		"plugin": map[string]any{
			"name": "toolcheck", "type": "notifier",
			// A script from the bundle, not "tree --version" directly:
			// busybox su parses a leading "--" argument of its own, so
			// the tool's flags must not reach it.
			"command": []string{"./run.sh"},
		},
		"tools": map[string]any{"packages": []string{"tree"}, "files": files},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := fmt.Sprintf("e2e-tools-demand-%d", time.Now().UnixNano())
	s := sandbox.Spec{ID: id, Image: "claude-code", CPUs: 1, MemoryMiB: 1024,
		Timeout: 3 * time.Minute, Task: task, Tools: true,
		ToolPackages: toolPackages, Bundle: minimalTar(t)}
	runCtx, cancelRun := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancelRun()
	var c console
	res, err := e.provider.Run(runCtx, s, &c)
	out := c.String()
	if err != nil || res.Outcome != sandbox.OutcomeExited {
		t.Fatalf("Run = %v, %v\nconsole:\n%s", res.Outcome, err, out)
	}
	if got := line(out, "HCC-TOOLS installed:"); got != "HCC-TOOLS installed: tree" {
		t.Errorf("installed marker = %q, want %q\nconsole:\n%s", got, "HCC-TOOLS installed: tree", out)
	}
	if !strings.Contains(out, "HCC-RESULT-END exit=0") {
		t.Errorf("the tool did not run to exit 0:\n%s", out)
	}
	for _, bad := range []string{"HCC-TOOLS-ERROR", "HCC-PLUGIN-ERROR"} {
		if strings.Contains(out, bad) {
			t.Errorf("the guest reported %s:\n%s", bad, out)
		}
	}
	t.Logf("tree@%s installed on demand and ran (exit 0)\n%s", p.Version, out)
	e.assertNoTrace(t, id)
}

// TestE2EPluginNotifierArgs pins hcc-7rt4: a notifier plugin whose command
// carries an option-looking argument must run. Busybox su parses such an
// argument as one of its own options when the command travels as arguments
// of su ("su: unrecognized option"), so the guest's init quotes the command
// into its -c string instead. jq --version is in the image and exits 0, so
// the job ending clean proves the command ran with its argument.
func TestE2EPluginNotifierArgs(t *testing.T) {
	e := setup(t)
	task, err := json.Marshal(map[string]any{
		"runtime": "plugin",
		"plugin": map[string]any{
			"name": "argcheck", "type": "notifier",
			"command": []string{"jq", "--version"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := fmt.Sprintf("e2e-plugin-args-%d", time.Now().UnixNano())
	s := sandbox.Spec{ID: id, Image: "claude-code", CPUs: 1, MemoryMiB: 1024,
		Timeout: 2 * time.Minute, Task: task, Bundle: minimalTar(t)}
	var c console
	res, err := e.provider.Run(context.Background(), s, &c)
	out := c.String()
	if err != nil || res.Outcome != sandbox.OutcomeExited {
		t.Fatalf("Run = %v, %v\nconsole:\n%s", res.Outcome, err, out)
	}
	if !strings.Contains(out, "HCC-PLUGIN-START argcheck (notifier)") {
		t.Errorf("the plugin never started:\n%s", out)
	}
	if !strings.Contains(out, "jq-") {
		t.Errorf("jq never ran (no version on the console):\n%s", out)
	}
	if !strings.Contains(out, "HCC-RESULT-END exit=0") {
		t.Errorf("the plugin did not end clean:\n%s", out)
	}
	if strings.Contains(out, "HCC-PLUGIN-ERROR") {
		t.Errorf("the guest reported a plugin error:\n%s", out)
	}
	e.assertNoTrace(t, id)
}

// minimalTar is the smallest bundle the guest's plugin runtime unpacks:
// run.sh runs the tool the job installed on demand, and its exit code is
// the job's proof the tool ran.
func minimalTar(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	add := func(name, body string, mode int64) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	add("run.sh", "#!/bin/sh\nexec tree --version\n", 0o755)
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
