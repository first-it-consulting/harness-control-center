package local

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// The images a runner keeps for one harness live beside each other under
// the image root: the live one jobs boot from, and the previous one a
// rollback needs (a swap renames the old directory to <image>.prev). The
// kept list is that disk and nothing else: a stray directory under the root
// is not an image, and the live one is never deleted.

// keptHarnessDirs returns the directories a runner keeps for image, the
// live one first: <image> and <image>.prev, and only those that exist. The
// image name is validated here, because it reaches a path.
func keptHarnessDirs(imageRoot, image string) ([]string, error) {
	if !runner.ImageRe.MatchString(image) {
		return nil, fmt.Errorf("local: %q is not an image name", image)
	}
	live := filepath.Join(imageRoot, image)
	if st, err := os.Stat(live); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("local: this runner keeps no image %q", image)
	}
	dirs := []string{live}
	if st, err := os.Stat(live + ".prev"); err == nil && st.IsDir() {
		dirs = append(dirs, live+".prev")
	}
	return dirs, nil
}

// keptHarnessDir resolves the directory a kept version names: the previous
// image, and only when its own manifest carries that version. The live
// image is refused - it is the image jobs boot from - and so is any version
// nothing kept carries. Both halves of the name are validated before they
// reach the path, so a traversal in either is a refusal, not a directory.
func keptHarnessDir(imageRoot, image, version string) (string, error) {
	if !runner.ImageRe.MatchString(image) {
		return "", fmt.Errorf("local: %q is not an image name", image)
	}
	if !runner.SemverRe.MatchString(version) {
		return "", fmt.Errorf("local: %q is not a version", version)
	}
	live := filepath.Join(imageRoot, image)
	if cur, ok := manifestVersion(live); ok && cur == version {
		return "", errors.New("local: the live image is in use")
	}
	if kept, ok := manifestVersion(live + ".prev"); ok && kept == version {
		return live + ".prev", nil
	}
	return "", fmt.Errorf("local: no kept image at %s", version)
}

// manifestVersion is the version an image directory's manifest names, and
// whether it names one at all.
func manifestVersion(dir string) (string, bool) {
	entries, err := readImageManifest(dir)
	if err != nil || len(entries) == 0 || entries[0].Version == "" {
		return "", false
	}
	return entries[0].Version, true
}

// KeptHarnessImages lists the images a runner keeps for image: the live one
// and the previous one, each with the version its manifest names, the moment
// its directory was written and the bytes it holds. Nothing else under the
// image root is listed.
func KeptHarnessImages(imageRoot, image string) ([]runner.KeptImage, error) {
	dirs, err := keptHarnessDirs(imageRoot, image)
	if err != nil {
		return nil, err
	}
	var kept []runner.KeptImage
	for i, dir := range dirs {
		st, err := os.Stat(dir)
		if err != nil {
			return nil, err
		}
		size, err := dirSize(dir)
		if err != nil {
			return nil, err
		}
		version, _ := manifestVersion(dir)
		kept = append(kept, runner.KeptImage{Version: version, BuiltAt: st.ModTime(), Size: size, Current: i == 0})
	}
	return kept, nil
}

// DeleteKeptHarnessImage removes the kept image a version names and returns
// the bytes it freed. The live image and any version nothing kept carries
// are refused, and so is a name that is not a name.
func DeleteKeptHarnessImage(imageRoot, image, version string) (int64, error) {
	dir, err := keptHarnessDir(imageRoot, image, version)
	if err != nil {
		return 0, err
	}
	freed, err := dirSize(dir)
	if err != nil {
		return 0, err
	}
	if err := os.RemoveAll(dir); err != nil {
		return 0, err
	}
	return freed, nil
}

// dirSize is the bytes a directory's regular files hold: what a delete of
// that directory frees.
func dirSize(dir string) (int64, error) {
	var size int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			size += info.Size()
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return size, nil
}

// RemoveHarnessImage deletes an image's directory and the version kept beside
// it, and returns the bytes that freed. Only a base that was added goes this
// way (ADR-0035); the name decides that here once more, because this deletes.
func RemoveHarnessImage(imageRoot, image string) (int64, error) {
	if _, base := spec.SplitImage(image); base == spec.BaseAlpine || !runner.ImageRe.MatchString(image) {
		return 0, fmt.Errorf("%q is not a base that was added", image)
	}
	var freed int64
	for _, dir := range []string{filepath.Join(imageRoot, image), filepath.Join(imageRoot, image+".prev"), filepath.Join(imageRoot, image+".rolling-back")} {
		n, err := dirSize(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return freed, err
		}
		if err := os.RemoveAll(dir); err != nil {
			return freed, err
		}
		freed += n
	}
	return freed, nil
}
