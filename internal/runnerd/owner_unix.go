//go:build unix

package runnerd

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
)

// checkRootOwned fails unless path and every directory above it are owned
// by root and not writable by group or others (a writable parent would
// allow replacing the file).
func checkRootOwned(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	for p := path; ; p = filepath.Dir(p) {
		fi, err := os.Stat(p)
		if err != nil {
			return err
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("cannot read the owner of %s", p)
		}
		if st.Uid != 0 {
			return fmt.Errorf("%s must be owned by root (it is run as root via sudo)", p)
		}
		if fi.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("%s must not be writable by group or others", p)
		}
		if p == filepath.Dir(p) {
			return nil
		}
	}
}

// checkOwnedBySelf fails unless path is a regular file and it and its
// directory are owned by this process's user (or root) and not writable by
// group or others.
func checkOwnedBySelf(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	me := uint32(os.Getuid()) //nolint:gosec // a uid fits
	for _, p := range []string{path, filepath.Dir(path)} {
		fi, err := os.Stat(p)
		if err != nil {
			return err
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("cannot read the owner of %s", p)
		}
		if st.Uid != me && st.Uid != 0 {
			return fmt.Errorf("%s must be owned by the runner's user", p)
		}
		if fi.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("%s must not be writable by group or others", p)
		}
	}
	return nil
}

// checkDenyFile checks the admin's tool deny list. A missing file is an
// empty list, which is what a fresh host has, and is not an error. A file
// that is there must be reached without a symlink (a link could point at
// something someone else writes), must be a regular file, must be owned by
// root, this process's user or the runner's own user, and must not be
// writable by group or others: whoever could write it could lift a brake
// (ADR-0026).
func checkDenyFile(path, runnerUser string) error {
	if path == "" {
		return nil
	}
	fi, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s must be a regular file, not a link or a directory", path)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s must not be writable by group or others", path)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot read the owner of %s", path)
	}
	allowed := map[uint32]bool{0: true, uint32(os.Getuid()): true} //nolint:gosec // a uid fits
	if runnerUser != "" {
		if u, err := user.Lookup(runnerUser); err == nil {
			if uid, err := strconv.ParseUint(u.Uid, 10, 32); err == nil {
				allowed[uint32(uid)] = true
			}
		}
	}
	if !allowed[st.Uid] {
		return fmt.Errorf("%s must be owned by root or the runner's user", path)
	}
	return nil
}

// checkKeyDir checks the directory the runner reads the mirror's public
// keys from, and every key in it (ADR-0026). These keys are the trust
// anchor of on-demand tools: whoever can write one can sign an index of
// their own and put any package into a sandbox on the mirror's word. So
// the directory and each key must be owned by root or the runner's own
// user, writable by nobody else, and reached without a symlink - a link
// could point at a file someone else writes.
func checkKeyDir(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	// The directory itself and the one above it: a writable parent would
	// allow replacing it.
	for _, p := range []string{dir, filepath.Dir(dir)} {
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if err := checkKeyOwner(p, fi); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	n := 0
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", p)
		}
		if err := checkKeyOwner(p, fi); err != nil {
			return err
		}
		n++
	}
	if n == 0 {
		return fmt.Errorf("%s holds no keys", dir)
	}
	return nil
}

// checkKeyOwner fails unless fi is owned by root or this process's user
// and not writable by group or others.
func checkKeyOwner(path string, fi os.FileInfo) error {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot read the owner of %s", path)
	}
	if st.Uid != 0 && st.Uid != uint32(os.Getuid()) { //nolint:gosec // a uid fits
		return fmt.Errorf("%s must be owned by root or the runner's user", path)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s must not be writable by group or others", path)
	}
	return nil
}

func checkNotWorldReadable(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if fi.Mode().Perm()&0o004 != 0 {
		return fmt.Errorf("%s must not be readable by others", path)
	}
	return nil
}

// sameOwner gives f the owner of old (a no-op unless it differs, so a
// user can rewrite their own file).
func sameOwner(f *os.File, old os.FileInfo) error {
	st, ok := old.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot read the owner of %s", old.Name())
	}
	if int(st.Uid) == os.Geteuid() && int(st.Gid) == os.Getegid() {
		return nil
	}
	return f.Chown(int(st.Uid), int(st.Gid))
}
