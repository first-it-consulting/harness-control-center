//go:build !windows

package control

import "syscall"

// errnoInUse is the "port already taken" errno of the unix family.
func errnoInUse(errno syscall.Errno) bool {
	return errno == syscall.EADDRINUSE
}
