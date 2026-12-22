//go:build !unix

package local

import "os/exec"

// configureBuildCmd does nothing off unix: there the build has no process
// group to take down with it.
func configureBuildCmd(*exec.Cmd) {}
