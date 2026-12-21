package local

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
)

// updateTimeout bounds one image build: the kernel and the base image are
// cached, so a rebuild is one Docker run.
const updateTimeout = 20 * time.Minute

// UpdateHarnessImage builds the image at a version and swaps it into the
// image root, keeping the old directory as <image>.prev for one rollback.
// The build is the repository's own script (hack/vz/build-images.sh,
// ADR-0016) and the validated version and integrity are its only inputs:
// the script fetches the tarball and verifies it against the integrity,
// the single point where the tarball is checked. A rollback swaps the
// previous directory back, the same path in reverse.
func UpdateHarnessImage(imageRoot, script, image, version, integrity string, rollback bool) ([]runner.HarnessVersion, error) {
	if !runner.SemverRe.MatchString(version) {
		return nil, runner.ErrBadVersion
	}
	if !runner.IntegrityRe.MatchString(integrity) {
		return nil, runner.ErrBadIntegrity
	}
	dir := filepath.Join(imageRoot, image)
	prev := dir + ".prev"
	if rollback {
		st, err := os.Stat(prev)
		if err != nil || !st.IsDir() {
			return nil, errors.New("there is no previous image to roll back to")
		}
		tmp := dir + ".rolling-back"
		if err := os.RemoveAll(tmp); err != nil {
			return nil, err
		}
		if err := os.Rename(dir, tmp); err != nil {
			return nil, err
		}
		if err := os.Rename(prev, dir); err != nil {
			_ = os.Rename(tmp, dir)
			return nil, err
		}
		_ = os.RemoveAll(tmp)
		return readImageManifest(dir)
	}
	staging := dir + ".new"
	if err := os.RemoveAll(staging); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), updateTimeout)
	defer cancel()
	//nolint:gosec // the script is the runner's own configured build script
	cmd := exec.CommandContext(ctx, script, staging)
	cmd.Env = append(os.Environ(), "CC_VERSION="+version, "CC_INTEGRITY="+integrity)
	out, err := cmd.CombinedOutput()
	if err != nil {
		_ = os.RemoveAll(staging)
		return nil, fmt.Errorf("the image build failed: %w: %s", err, tailOf(string(out)))
	}
	// The build writes the image inside its OUT directory (OUT/<image>/…),
	// so what swaps into place is that directory, not the whole OUT.
	src := filepath.Join(staging, image)
	if st, err := os.Stat(src); err != nil || !st.IsDir() {
		_ = os.RemoveAll(staging)
		return nil, fmt.Errorf("the image build left no %s directory", image)
	}
	if err := os.RemoveAll(prev); err != nil {
		_ = os.RemoveAll(staging)
		return nil, err
	}
	if err := os.Rename(dir, prev); err != nil {
		_ = os.RemoveAll(staging)
		return nil, err
	}
	if err := os.Rename(src, dir); err != nil {
		_ = os.Rename(prev, dir)
		return nil, err
	}
	_ = os.RemoveAll(staging)
	return readImageManifest(dir)
}

// readImageManifest returns what the image's harnesses.json reports.
func readImageManifest(dir string) ([]runner.HarnessVersion, error) {
	return runnerd.ReadHarnessManifest(filepath.Join(dir, "rootfs.ext4"))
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
