//go:build windows

package control

import "syscall"

// errnoInUse is WSAEADDRINUSE (10048): "Only one usage of each socket
// address ... is normally permitted." Go's Windows syscall package keeps
// its own small errno list, so syscall.EADDRINUSE there is NOT the
// Winsock code a bind failure carries - CI proved it. The test runs on
// Windows and catches any drift.
func errnoInUse(errno syscall.Errno) bool {
	return errno == syscall.Errno(10048) // WSAEADDRINUSE
}
