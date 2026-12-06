//go:build !unix

package runnerd

import (
	"errors"
	"os"
)

func checkRootOwned(string) error {
	return errors.New("the runner daemon is only supported on Linux")
}

func checkOwnedBySelf(string) error {
	return errors.New("the runner daemon is only supported on Linux and macOS")
}

// checkDenyFile checks the mode and owner of a file, which Windows has no
// equivalent of here: see owner_unix.go.
func checkDenyFile(string, string) error { return nil }

func checkKeyDir(string) error {
	return errors.New("the runner daemon is only supported on Linux and macOS")
}

func checkNotWorldReadable(string) error {
	return errors.New("the runner daemon is only supported on Linux")
}

func sameOwner(*os.File, os.FileInfo) error { return nil }
