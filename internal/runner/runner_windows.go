package runner

import (
	"os"
	"os/exec"
)

// prepareProcess is a no-op on Windows: there are no process groups to
// assign (Job Objects would be the equivalent, but TerminateProcess via
// Process.Kill is immediate and cannot be ignored, so the Unix
// TERM-then-KILL escalation collapses to a single hard terminate).
func prepareProcess(cmd *exec.Cmd) {}

// terminateProcess hard-terminates the child (TerminateProcess).
func terminateProcess(cmd *exec.Cmd) {
	_ = cmd.Process.Kill()
}

// killProcessTree is the post-grace escalation; on Windows the initial
// terminate is already hard, so this is just a belt-and-braces re-kill
// by pid (in case the pid was resolved after start).
func killProcessTree(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}
