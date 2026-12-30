//go:build unix

package local

import (
	"os/exec"
	"syscall"
)

// configureBuildCmd puts the build script in its own process group, so a
// cancelled build takes its children with it instead of leaving them.
func configureBuildCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
