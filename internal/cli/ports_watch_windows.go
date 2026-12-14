package cli

// makeRawMode is a no-op on Windows: console reads stay line-buffered, so
// `q` quits after Enter and Ctrl-C arrives as a normal SIGINT handled by
// signal.NotifyContext in cmdPortsWatch. (Console raw mode would need
// Win32 GetConsoleMode/SetConsoleMode — a future refinement.)
func makeRawMode(fd uintptr) (restore func(), ok bool) {
	return nil, false
}
