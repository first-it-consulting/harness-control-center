package main

import (
	"fmt"
	"io"
)

// cmdHalt ends the VM: "halt poweroff" or "halt reboot". An image's init
// calls it as root where its distribution brings no such command (Wolfi's
// busybox has none, ADR-0035). The kernel refuses everybody else.
func cmdHalt(args []string, stderr io.Writer) int {
	if len(args) != 1 || (args[0] != "poweroff" && args[0] != "reboot") {
		fmt.Fprint(stderr, "usage: hcc-guest halt poweroff|reboot\n")
		return 2
	}
	if err := halt(args[0] == "poweroff"); err != nil {
		fmt.Fprintln(stderr, "hcc-guest halt:", err)
		return 1
	}
	return 0
}
