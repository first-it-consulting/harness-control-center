package main

import "syscall"

// halt asks the kernel to power off or to restart, at once.
func halt(poweroff bool) error {
	syscall.Sync()
	if poweroff {
		return syscall.Reboot(syscall.LINUX_REBOOT_CMD_POWER_OFF)
	}
	return syscall.Reboot(syscall.LINUX_REBOOT_CMD_RESTART)
}
