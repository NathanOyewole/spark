//go:build !windows

package cli

import "syscall"

// signalTerminatePID sends SIGTERM to a process by pid (unix).
func signalTerminatePID(pid int) error {
	return syscall.Kill(pid, syscall.SIGTERM)
}
