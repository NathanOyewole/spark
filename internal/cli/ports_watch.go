package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"spark/internal/helper"
	"spark/internal/ui"
)

// --- spark ports --watch: live-refreshing port table -----------------------
// Polls spark-core, redraws in the alternate screen, marks new listeners
// with '+' (green when colour is on) and lists just-closed listeners for
// one frame. Quit with q, Esc, Ctrl-C, or SIGTERM.

type portKey struct {
	proto string
	port  int
	pid   int
}

func keyOf(p helper.Port) portKey { return portKey{p.Proto, p.Port, p.Pid} }

// diffPorts reports listeners added/gone between two snapshots. A port
// whose owner pid changed counts as gone + added.
func diffPorts(oldList, newList []helper.Port) (added, gone []helper.Port) {
	oldSet := make(map[portKey]bool, len(oldList))
	for _, p := range oldList {
		oldSet[keyOf(p)] = true
	}
	newSet := make(map[portKey]bool, len(newList))
	for _, p := range newList {
		newSet[keyOf(p)] = true
	}
	for _, p := range newList {
		if !oldSet[keyOf(p)] {
			added = append(added, p)
		}
	}
	for _, p := range oldList {
		if !newSet[keyOf(p)] {
			gone = append(gone, p)
		}
	}
	return added, gone
}

func filterPortsList(ports []helper.Port, filter string) []helper.Port {
	if filter == "" {
		return ports
	}
	needle := strings.ToLower(filter)
	var out []helper.Port
	for _, p := range ports {
		line := strings.ToLower(fmt.Sprintf("%d %s %s %d", p.Port, p.Proto, p.Process, p.Pid))
		if strings.Contains(line, needle) {
			out = append(out, p)
		}
	}
	return out
}

// renderWatchFrame renders one frame (without the clear-screen prefix).
func renderWatchFrame(ports []helper.Port, added map[portKey]bool, gone []helper.Port, filter string, now time.Time) string {
	var b strings.Builder
	header := fmt.Sprintf("%s watching · %s · %d listener(s) · q/Ctrl-C to quit",
		ui.Bold("spark ports --watch"), now.Format("15:04:05"), len(ports))
	if filter != "" {
		header += ui.Dim(" · filter " + strconv.Quote(filter))
	}
	b.WriteString(header + "\n\n")
	rows := [][]string{{"", ui.Bold("PORT"), ui.Bold("PROTO"), ui.Bold("PID"), ui.Bold("PROCESS"), ui.Bold("ADDRESS")}}
	for _, p := range ports {
		mark := " "
		port := strconv.Itoa(p.Port)
		if added[keyOf(p)] {
			mark = ui.Green("+")
			port = ui.Green(port)
		}
		rows = append(rows, []string{mark, port, p.Proto, strconv.Itoa(p.Pid), p.Process, p.Addr})
	}
	if len(ports) == 0 {
		b.WriteString("no listening ports" + filterSuffix(filter) + "\n")
	} else {
		b.WriteString(ui.Table(rows))
	}
	if len(gone) > 0 {
		parts := make([]string, len(gone))
		for i, p := range gone {
			parts[i] = fmt.Sprintf("%d/%s %s (pid %d)", p.Port, p.Proto, p.Process, p.Pid)
		}
		b.WriteString("\n" + ui.Red("closed:") + " " + strings.Join(parts, ", ") + "\n")
	}
	return b.String()
}

// runPortsWatch is the testable loop: fetch → diff → render, until ctx is
// cancelled or quit is closed.
func runPortsWatch(ctx context.Context, fetch func() ([]helper.Port, error), filter string, interval time.Duration, out io.Writer, quit <-chan struct{}) {
	if interval < 100*time.Millisecond {
		interval = 100 * time.Millisecond
	}
	var prev []helper.Port
	var gone []helper.Port
	first := true
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		ports, err := fetch()
		if err == nil {
			current := filterPortsList(ports, filter)
			addedList, goneNow := diffPorts(prev, current)
			added := make(map[portKey]bool, len(addedList))
			for _, p := range addedList {
				added[keyOf(p)] = true
			}
			if first {
				added = map[portKey]bool{}
				gone = nil
			} else {
				gone = goneNow
			}
			first = false
			prev = current
			_, _ = io.WriteString(out, "\x1b[H\x1b[2J"+renderWatchFrame(current, added, gone, filter, time.Now()))
		} else {
			_, _ = io.WriteString(out, "\x1b[H\x1b[2J"+ui.Red("spark ports --watch: "+err.Error())+"\n")
		}
		select {
		case <-ctx.Done():
			return
		case <-quit:
			return
		case <-ticker.C:
		}
	}
}

func cmdPortsWatch(filter string, interval time.Duration) int {
	fi, err := os.Stdout.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		fmt.Fprintln(os.Stderr, "spark ports --watch needs a terminal (stdout is not a TTY)")
		return 2
	}
	restore, _ := makeRawMode(os.Stdin.Fd()) // best-effort; Ctrl-C signal still works without it
	fmt.Fprint(os.Stdout, "\x1b[?1049h\x1b[?25l")
	defer func() {
		fmt.Fprint(os.Stdout, "\x1b[?25h\x1b[?1049l\n")
		if restore != nil {
			restore()
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	quit := make(chan struct{})
	go func() {
		buf := make([]byte, 1)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil || n == 0 {
				close(quit)
				return
			}
			switch buf[0] {
			case 'q', 'Q', 3, 27: // q, Ctrl-C (raw mode), Esc
				close(quit)
				return
			}
		}
	}()

	runPortsWatch(ctx, helper.Ports, filter, interval, os.Stdout, quit)
	return 0
}

// --- raw terminal mode (Linux termios via stdlib syscall only) -------------

func makeRawMode(fd uintptr) (restore func(), ok bool) {
	var old syscall.Termios
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(syscall.TCGETS), uintptr(unsafe.Pointer(&old))); errno != 0 {
		return nil, false
	}
	raw := old
	raw.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP |
		syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON
	raw.Oflag &^= syscall.OPOST
	raw.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	raw.Cflag &^= syscall.CSIZE | syscall.PARENB
	raw.Cflag |= syscall.CS8
	raw.Cc[syscall.VMIN] = 1
	raw.Cc[syscall.VTIME] = 0
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(syscall.TCSETS), uintptr(unsafe.Pointer(&raw))); errno != 0 {
		return nil, false
	}
	return func() {
		_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(syscall.TCSETS), uintptr(unsafe.Pointer(&old)))
	}, true
}
