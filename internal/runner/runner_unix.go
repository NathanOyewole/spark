//go:build !windows

package runner

import (
	"os/exec"
	"syscall"
)

// prepareProcess puts the child in its own process group so the whole
// tree (service + its children) can be signalled together.
func prepareProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// terminateProcess SIGTERMs the child's whole process group (negative
// pid), falling back to killing just the child.
func terminateProcess(cmd *exec.Cmd) {
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM); err != nil {
		_ = cmd.Process.Kill()
	}
}

// killProcessTree hard-kills the process group (post-grace escalation).
func killProcessTree(pid int) {
	_ = syscall.Kill(-pid, syscall.SIGKILL)
}
