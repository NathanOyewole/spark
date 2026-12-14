package cli

import "os"

// signalTerminatePID hard-terminates a process by pid (Windows has no
// SIGTERM equivalent for other processes; TerminateProcess via Kill).
func signalTerminatePID(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}
