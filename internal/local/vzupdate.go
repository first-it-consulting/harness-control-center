package local

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
)

// updateTimeout bounds one image build: the kernel and the base image are
// cached, so a rebuild is one Docker run. A var so a test can shorten it.
var updateTimeout = 20 * time.Minute

// BuildHarnessImage builds the image at a version into a staging directory
// next to the live one and returns the manifest entries the new image
// carries and where the build left them. The build is the repository's own
// script (hack/vz/build-images.sh, ADR-0016) and the validated version and
// integrity are its only inputs: the script fetches the tarball and
// verifies it against the integrity, the single point where the tarball is
// checked. The script builds every image; only the one asked for is ever
// swapped (SwapHarnessImage), and the staging directory is removed on
// every path, including the timeout.
func BuildHarnessImage(imageRoot, script, image, version, integrity string, rollback bool, progress func(string)) (staging string, entries []runner.HarnessVersion, err error) {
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
	ctx, cancel := context.WithTimeout(context.Background(), updateTimeout)
	defer cancel()
	//nolint:gosec // the script is the runner's own configured build script
	cmd := exec.CommandContext(ctx, script, staging)
	// HCC_UPDATE_IMAGE names the image the build updates: the script then
	// builds that one rootfs and skips the kernel and the base, which the
	// swap would throw away anyway (ADR-0032).
	cmd.Env = append(os.Environ(), "CC_VERSION="+version, "CC_INTEGRITY="+integrity, "HCC_UPDATE_IMAGE="+image)
	// The script's "==" lines are its phases: the state wears the phase
	// while the build runs, so a stalled build says where it stalled.
	var buf bytes.Buffer
	cmd.Stdout = io.MultiWriter(&buf, &phaseWriter{progress: progress})
	cmd.Stderr = cmd.Stdout
	configureBuildCmd(cmd)
	// The script's docker child outlives the script when the deadline
	// hits; WaitDelay closes the pipes, so the timeout ends the build.
	cmd.WaitDelay = 10 * time.Second
	err = cmd.Run()
	out := buf.Bytes()
	if err != nil && ctx.Err() != nil {
		// The deadline hit: the build's own container is named by the
		// staging dir, so exactly that one is removed and nothing else.
		cleanupBuildContainers(staging)
	}
	if err != nil {
		// The state, the event log and the readers wear one plain sentence;
		// the script's own tail goes to the runner's log and nowhere else.
		raw := tailOf(string(out))
		switch {
		case ctx.Err() != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
			return "", nil, &runner.UpdateBuildError{
				Mapped: fmt.Sprintf("the image build took longer than %s; nothing was changed", updateTimeout),
				Raw:    raw,
			}
		case strings.Contains(string(out), "needs Docker"), strings.Contains(string(out), "Cannot connect to the Docker daemon"):
			return "", nil, errors.New("docker is not running; start Docker Desktop and try again")
		case strings.Contains(string(out), "CHECKSUM MISMATCH"):
			return "", nil, &runner.UpdateBuildError{
				Mapped: "the downloaded package does not match the registry's checksum; nothing was changed",
				Raw:    raw,
			}
		case strings.Contains(string(out), "curl:"):
			return "", nil, &runner.UpdateBuildError{
				Mapped: "the package could not be downloaded: " + firstLineOf(string(out), "curl:"),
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

// SwapHarnessImage puts the staged image in place of the live one, keeping
// the old directory as <image>.prev for one rollback. An empty staging is
// a rollback: the previous directory swaps back, the same path in reverse.
func SwapHarnessImage(imageRoot, image, staging string) error {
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
		return os.RemoveAll(tmp)
	}
	src := filepath.Join(staging, image)
	if st, err := os.Stat(src); err != nil || !st.IsDir() {
		return fmt.Errorf("the staged build left no %s directory", image)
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
	// The build wrote every image; the ones not swapped are discarded.
	return os.RemoveAll(staging)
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

// phaseWriter turns the script's "==" lines into phase reports: one
// callback per line, carrying the line after the marker.
type phaseWriter struct {
	progress func(string)
	buf      []byte
}

func (w *phaseWriter) Write(p []byte) (int, error) {
	if w.progress == nil {
		return len(p), nil
	}
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		line := string(w.buf[:i])
		w.buf = w.buf[i+1:]
		if rest, ok := strings.CutPrefix(line, "== "); ok {
			w.progress(strings.TrimSpace(rest))
		}
	}
	return len(p), nil
}

// cleanupBuildContainers removes the containers a cancelled build left
// running: the build script names them by the staging directory, so only
// the cancelled build's own containers are ever removed.
func cleanupBuildContainers(staging string) {
	//nolint:gosec // the filter names the build's own staging directory
	out, err := exec.Command("docker", "ps", "-q", "--filter", "label=hcc.build="+staging).Output()
	if err != nil {
		return
	}
	for _, id := range strings.Fields(string(out)) {
		//nolint:gosec // the id comes from docker's own listing
		_ = exec.Command("docker", "rm", "-f", id).Run()
	}
}
