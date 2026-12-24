package local

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
	"github.com/first-it-consulting/harness-control-center/internal/safetext"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// A build is bounded by a stall budget, not a fixed total: it fails only when
// nothing moves for buildStallTimeout - no new output line and no growth of
// the staging directory - with buildCapTimeout as the overall backstop. A cold
// first fill on a slow line downloads for a long time without printing, so a
// fixed total would kill it; the stall budget lets slow progress run. Vars so
// a test can shorten them.
var (
	buildStallTimeout = 10 * time.Minute
	buildCapTimeout   = 90 * time.Minute
	buildPollInterval = 5 * time.Second
)

// BuildHarnessImage builds the image at a version into a staging directory
// next to the live one and returns the manifest entries the new image
// carries and where the build left them. The build is the repository's own
// script (hack/vz/build-images.sh, ADR-0016) and the validated version and
// integrity are its only inputs: the script fetches the tarball and
// verifies it against the integrity, the single point where the tarball is
// checked. The script builds every image; only the one asked for is ever
// swapped (SwapHarnessImage), and the staging directory is removed on
// every path, including the timeout.
func BuildHarnessImage(imageRoot, script, image, version, integrity string, rollback bool, progress func(string), log *slog.Logger) (staging string, entries []runner.HarnessVersion, err error) {
	if !runner.SemverRe.MatchString(version) {
		return "", nil, runner.ErrBadVersion
	}
	if !runner.IntegrityRe.MatchString(integrity) {
		return "", nil, runner.ErrBadIntegrity
	}
	if rollback {
		// A rollback builds nothing: the previous directory swaps back and
		// its manifest is what the image then carries.
		prev := filepath.Join(imageRoot, image+".prev")
		st, err := os.Stat(prev)
		if err != nil || !st.IsDir() {
			return "", nil, errors.New("there is no previous image to roll back to")
		}
		entries, err := readImageManifest(prev)
		if err != nil {
			return "", nil, err
		}
		return "", entries, nil
	}
	staging = filepath.Join(imageRoot, image+".new")
	if err := os.RemoveAll(staging); err != nil {
		return "", nil, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(staging)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), buildCapTimeout)
	defer cancel()
	// The stall detector watches the build from the side: it cancels when
	// nothing moves for the stall budget, naming the phase it last named.
	w := &buildWatch{stagingDir: staging, cacheDir: apkCacheDir(image), stallTimeout: buildStallTimeout, pollInterval: buildPollInterval}
	w.noteOutput()
	go w.watchStall(ctx, cancel)
	//nolint:gosec // the script is the runner's own configured build script
	cmd := exec.CommandContext(ctx, script, staging)
	// HCC_UPDATE_IMAGE names the image the build updates: the script then
	// builds that one rootfs and skips the kernel and the base, which the
	// swap would throw away anyway (ADR-0032).
	cmd.Env = buildEnv(version, integrity, image)
	// The script's "==" lines are its phases: the state wears the phase while
	// the build runs, and the last one names where a stalled build stopped.
	var buf bytes.Buffer
	cmd.Stdout = io.MultiWriter(&buf, &buildOutput{watch: w, progress: progress})
	cmd.Stderr = cmd.Stdout
	configureBuildCmd(cmd)
	// The script's docker child outlives the script when the build is cut
	// short; WaitDelay closes the pipes, so the cut ends the build.
	cmd.WaitDelay = 10 * time.Second
	err = cmd.Run()
	s := buf.String()
	if err != nil && ctx.Err() != nil {
		// The build was cut: its own container is named by the staging dir,
		// so exactly that one is removed and nothing else.
		cleanupBuildContainers(log, staging)
	}
	if err != nil {
		// The state, the event log and the readers wear one plain sentence;
		// the script's own tail goes to the runner's log and nowhere else.
		raw := tailOf(s)
		w.mu.Lock()
		stalled, phase := w.stalled, w.stallPhase
		w.mu.Unlock()
		switch {
		case stalled:
			msg := fmt.Sprintf("no progress for %s; nothing was changed", buildStallTimeout)
			if phase != "" {
				msg = fmt.Sprintf("no progress for %s while %s; nothing was changed", buildStallTimeout, phase)
			}
			return "", nil, &runner.UpdateBuildError{Mapped: msg, Raw: raw}
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			return "", nil, &runner.UpdateBuildError{
				Mapped: fmt.Sprintf("the image build took longer than %s; nothing was changed", buildCapTimeout),
				Raw:    raw,
			}
		case strings.Contains(s, "docker: command not found"):
			return "", nil, errors.New("docker is not installed; install Docker Desktop")
		case strings.Contains(s, "needs Docker"):
			// The script could not find docker at all: a PATH problem, not a
			// stopped daemon. With the usual homes appended to the script's
			// PATH this now means Docker Desktop is not installed.
			return "", nil, errors.New("docker was not found on the runner's PATH; install Docker Desktop")
		case strings.Contains(s, "Cannot connect to the Docker daemon"),
			strings.Contains(s, "failed to connect to the docker API"), strings.Contains(s, "Is the docker daemon running"):
			return "", nil, errors.New("docker is not running; start Docker Desktop and try again")
		case strings.Contains(s, "CHECKSUM MISMATCH"):
			return "", nil, &runner.UpdateBuildError{
				Mapped: "the downloaded package does not match the registry's checksum; nothing was changed",
				Raw:    raw,
			}
		case strings.Contains(s, "curl:"):
			return "", nil, &runner.UpdateBuildError{
				Mapped: "the package could not be downloaded: " + firstLineOf(s, "curl:"),
				Raw:    raw,
			}
		case strings.Contains(err.Error(), "exit status 137"):
			// The kernel compile is the memory hog; a SIGKILL there is the
			// system running out, and the plain sentence says so.
			return "", nil, &runner.UpdateBuildError{
				Mapped: "the build was stopped by the system, probably out of memory; nothing was changed",
				Raw:    raw,
			}
		default:
			return "", nil, &runner.UpdateBuildError{
				Mapped: fmt.Sprintf("the image build failed (%v); see the runner log", err),
				Raw:    raw,
			}
		}
	}
	src := filepath.Join(staging, image)
	st, err := os.Stat(src)
	if err != nil || !st.IsDir() {
		return "", nil, fmt.Errorf("the image build left no %s directory", image)
	}
	entries, err = readImageManifest(src)
	if err != nil {
		return "", nil, err
	}
	return staging, entries, nil
}

// dockerPathDirs are the usual homes of docker on a Mac. launchd starts the
// runner with /usr/bin:/bin:/usr/sbin:/sbin, so a build started from there
// finds no docker even with Docker Desktop running; the script's PATH gets
// these appended to the runner's own.
var dockerPathDirs = []string{
	"/usr/local/bin",
	"/opt/homebrew/bin",
	"/Applications/Docker.app/Contents/Resources/bin",
}

// buildEnv is the build script's environment: the runner's own, the versions
// the script checks against, and a PATH that reaches docker.
func buildEnv(version, integrity, image string) []string {
	env := append(os.Environ(),
		"CC_VERSION="+version, "CC_INTEGRITY="+integrity, "HCC_UPDATE_IMAGE="+image)
	return append(env, "PATH="+withDockerDirs(os.Getenv("PATH")))
}

// withDockerDirs appends the usual docker homes to path, keeping what the
// runner already had: a duplicate entry costs nothing, a missing one is the
// whole bug. Empty components are dropped - an empty entry on a PATH means
// the working directory - and every entry is kept once.
func withDockerDirs(path string) string {
	sep := string(os.PathListSeparator)
	seen := map[string]bool{}
	var dirs []string
	add := func(d string) {
		if d != "" && !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	for _, d := range strings.Split(path, sep) {
		add(d)
	}
	for _, d := range dockerPathDirs {
		add(d)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		add(filepath.Join(home, ".docker", "bin"))
	}
	return strings.Join(dirs, sep)
}

// HealHarnessImage puts an image back that a swap or a rollback left out of
// its place: cut off between its two moves (a power cut, a kill) there is no
// live image, only the one from before under its other name.
func HealHarnessImage(imageRoot, image string) (healed bool, err error) {
	dir := filepath.Join(imageRoot, image)
	switch _, err := os.Lstat(dir); {
	case err == nil:
		// What a finished rollback could not clear away must not be taken for
		// the live image after a later cut.
		return false, os.RemoveAll(dir + ".rolling-back")
	case !errors.Is(err, os.ErrNotExist):
		return false, err
	}
	for _, from := range []string{dir + ".rolling-back", dir + ".prev"} {
		if st, err := os.Lstat(from); err == nil && st.IsDir() {
			return true, os.Rename(from, dir)
		}
	}
	return false, nil
}

// SwapHarnessImage puts the staged image in place of the live one, keeping
// the old directory as <image>.prev for one rollback. An empty staging is
// a rollback: the previous directory swaps back, the same path in reverse.
func SwapHarnessImage(imageRoot, image, staging string) error {
	if _, err := HealHarnessImage(imageRoot, image); err != nil {
		return err
	}
	dir := filepath.Join(imageRoot, image)
	prev := dir + ".prev"
	if staging == "" {
		st, err := os.Stat(prev)
		if err != nil || !st.IsDir() {
			return errors.New("there is no previous image to roll back to")
		}
		tmp := dir + ".rolling-back"
		if err := os.RemoveAll(tmp); err != nil {
			return err
		}
		if err := os.Rename(dir, tmp); err != nil {
			return err
		}
		if err := os.Rename(prev, dir); err != nil {
			_ = os.Rename(tmp, dir)
			return err
		}
		_ = os.RemoveAll(tmp) // the rollback is done; the next one clears a rest
		return nil
	}
	src := filepath.Join(staging, image)
	if st, err := os.Stat(src); err != nil || !st.IsDir() {
		return fmt.Errorf("the staged build left no %s directory", image)
	}
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		// A base this runner did not have (ADR-0035): nothing to keep.
		if err := os.Rename(src, dir); err != nil {
			return err
		}
		_ = os.RemoveAll(staging)
		return nil
	}
	if err := os.RemoveAll(prev); err != nil {
		return err
	}
	if err := os.Rename(dir, prev); err != nil {
		return err
	}
	if err := os.Rename(src, dir); err != nil {
		_ = os.Rename(prev, dir)
		return err
	}
	// The build wrote every image; the ones not swapped are discarded. The
	// swap is done: a rest that stays (the next build clears it) is no failure.
	_ = os.RemoveAll(staging)
	return nil
}

// PreviousHarnessVersion reports the version the previous image of image
// carries, and whether there is one: a swap keeps the old directory as
// <image>.prev beside the live one, on every provider that keeps images on
// disk. The menu offers a roll back only where this says yes.
func PreviousHarnessVersion(imageRoot, image string) (string, bool) {
	entries, err := readImageManifest(filepath.Join(imageRoot, image+".prev"))
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if e.Name == image {
			return e.Version, true
		}
	}
	if len(entries) > 0 {
		return entries[0].Version, true
	}
	return "", false
}

// readImageManifest returns what the image's harnesses.json reports.
func readImageManifest(dir string) ([]runner.HarnessVersion, error) {
	return runnerd.ReadHarnessManifest(filepath.Join(dir, "rootfs.ext4"))
}

// firstLineOf returns the first line of s that contains mark, trimmed and
// cut short: the reason a download failed, in one line for a status.
func firstLineOf(s, mark string) string {
	for _, line := range strings.Split(s, "\n") {
		if strings.Contains(line, mark) {
			line = strings.TrimSpace(line)
			if len(line) > 200 {
				line = line[:200]
			}
			return line
		}
	}
	return "unknown reason"
}

// tailOf keeps the last of a build's output: the reason a build failed is
// at its end, and the whole log never fits a status line.
func tailOf(s string) string {
	const maxTail = 2000
	if len(s) <= maxTail {
		return s
	}
	return "…" + s[len(s)-maxTail:]
}

// buildWatch tracks whether a build is still moving: the last time it wrote
// output, the last phase it named, and the staging directory's size.
// watchStall fails a build that has not moved for stallTimeout; the overall
// cap is the context's own deadline. The durations are set from the package
// vars at construction so a test can shorten them.
type buildWatch struct {
	mu           sync.Mutex
	lastOutput   time.Time
	lastPhase    string
	stalled      bool
	stallPhase   string
	stagingDir   string
	cacheDir     string
	lastSize     int64
	stallTimeout time.Duration
	pollInterval time.Duration
	// now and probe are injected by a test to make the stall decision
	// deterministic; nil means the real default (the wall clock and the
	// directory sizes). No test waits on a real-time budget.
	now   func() time.Time
	probe func() int64
}

func (w *buildWatch) nowFn() func() time.Time {
	if w.now != nil {
		return w.now
	}
	return time.Now
}

func (w *buildWatch) probeFn() func() int64 {
	if w.probe != nil {
		return w.probe
	}
	return w.dirSize
}

func (w *buildWatch) noteOutput() {
	w.mu.Lock()
	w.lastOutput = w.nowFn()()
	w.mu.Unlock()
}

func (w *buildWatch) notePhase(phase string) {
	w.mu.Lock()
	w.lastPhase = phase
	w.lastOutput = w.nowFn()()
	w.mu.Unlock()
}

// dirSize is the total size of the staging and cache directories' files, 0
// when they do not exist yet: growth in either is progress, as is a new
// output line. A slow download lands its bytes in the cache dir (the build
// fetches into a mounted temp there), so watching it keeps a healthy slow
// line from reading as a stall.
func (w *buildWatch) dirSize() int64 {
	var total int64
	for _, dir := range []string{w.stagingDir, w.cacheDir} {
		if dir == "" {
			continue
		}
		_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if info, err := d.Info(); err == nil {
					total += info.Size()
				}
			}
			return nil
		})
	}
	return total
}

// apkCacheDir is the host directory the build's tool packages are cached in
// ($CACHE/apk): the same path build-images.sh computes, from the same
// environment, where a download's bytes land and the stall detector reads
// their growth. Empty when no home directory can be found, which simply
// leaves the cache dir unwatched.
func apkCacheDir(image string) string {
	cache := os.Getenv("HCC_BUILD_CACHE")
	if cache == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		cache = filepath.Join(home, "Library/Caches/hcc-build")
	}
	// build-images.sh keeps the packages of every base apart.
	if _, base := spec.SplitImage(image); base != spec.BaseAlpine {
		return filepath.Join(cache, "apk-"+base)
	}
	return filepath.Join(cache, "apk")
}

// checkTick is one stall check: it reads the probed size, notes progress when
// it grew since the last tick, and reports whether the build has stalled - no
// new output and no growth for stallTimeout - naming the phase it last named.
// watchStall calls it on every tick; a test calls it directly with the clock
// and the probe injected, so the decision is deterministic and free of any
// real-time budget.
func (w *buildWatch) checkTick(cancel context.CancelFunc) bool {
	if size := w.probeFn()(); size != w.lastSize {
		w.lastSize = size
		w.noteOutput()
	}
	w.mu.Lock()
	lp, phase := w.lastOutput, w.lastPhase
	w.mu.Unlock()
	if w.nowFn()().Sub(lp) > w.stallTimeout {
		w.mu.Lock()
		w.stalled, w.stallPhase = true, phase
		w.mu.Unlock()
		cancel()
		return true
	}
	return false
}

// watchStall cancels the build when it has not moved for stallTimeout. It
// runs until the context is done; the overall cap is the context's deadline.
func (w *buildWatch) watchStall(ctx context.Context, cancel context.CancelFunc) {
	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()
	w.lastSize = w.probeFn()()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if w.checkTick(cancel) {
				return
			}
		}
	}
}

// buildOutput notes that the build wrote output (progress for the stall
// detector) and reports each "==" line as a phase, for the state and for the
// stall message that names where the build stopped.
type buildOutput struct {
	watch    *buildWatch
	progress func(string)
	buf      []byte
}

func (o *buildOutput) Write(p []byte) (int, error) {
	o.watch.noteOutput()
	o.buf = append(o.buf, p...)
	for {
		i := bytes.IndexByte(o.buf, '\n')
		if i < 0 {
			break
		}
		line := string(o.buf[:i])
		o.buf = o.buf[i+1:]
		if rest, ok := strings.CutPrefix(line, "== "); ok {
			rest = strings.TrimSpace(rest)
			o.watch.notePhase(rest)
			if o.progress != nil {
				o.progress(rest)
			}
		}
	}
	return len(p), nil
}

// dockerBin resolves docker against the PATH the build script gets: launchd
// starts the runner with /usr/bin:/bin:/usr/sbin:/sbin, where docker is not,
// so a bare exec.Command("docker", ...) finds nothing and the cleanup leaves
// the container running. It answers "" when no docker is there.
func dockerBin() string {
	names := []string{"docker"}
	if runtime.GOOS == "windows" {
		names = append(names, "docker.exe")
	}
	sep := string(os.PathListSeparator)
	for _, dir := range strings.Split(withDockerDirs(os.Getenv("PATH")), sep) {
		if dir == "" {
			continue // an empty entry means the working directory
		}
		for _, n := range names {
			p := filepath.Join(dir, n)
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode().Perm()&0111 != 0 {
				return p
			}
		}
	}
	return ""
}

// cleanupBuildContainers removes the containers a cancelled build left
// running: the build script names them by the staging directory, so only
// the cancelled build's own containers are ever removed. docker is called by
// its absolute path, because the runner's own PATH under launchd does not
// reach it. What could not be done is logged, because a container left
// running keeps holding the image's disk.
func cleanupBuildContainers(log *slog.Logger, staging string) {
	docker := dockerBin()
	if docker == "" {
		log.Warn("a cancelled build left its containers running; docker was not found on the PATH",
			"staging", safetext.Line(staging))
		return
	}
	//nolint:gosec // the filter names the build's own staging directory
	out, err := exec.Command(docker, "ps", "-q", "--filter", "label=hcc.build="+staging).Output()
	if err != nil {
		log.Warn("a cancelled build left its containers running; docker could not list them", "error", safetext.Line(err.Error()))
		return
	}
	for _, id := range strings.Fields(string(out)) {
		//nolint:gosec // the id comes from docker's own listing
		if err := exec.Command(docker, "rm", "-f", id).Run(); err != nil {
			log.Warn("a cancelled build's container is still running", "error", safetext.Line(err.Error()))
		}
	}
}
