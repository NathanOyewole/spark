package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"spark/internal/helper"
)

func p(port, pid int, proc string) helper.Port {
	return helper.Port{Port: port, Proto: "tcp", Pid: pid, Process: proc, Addr: "0.0.0.0"}
}

func TestDiffPorts(t *testing.T) {
	oldList := []helper.Port{p(8080, 10, "a"), p(9090, 11, "b")}
	newList := []helper.Port{p(8080, 10, "a"), p(5173, 12, "c")}
	added, gone := diffPorts(oldList, newList)
	if len(added) != 1 || added[0].Port != 5173 {
		t.Fatalf("added = %+v, want [5173]", added)
	}
	if len(gone) != 1 || gone[0].Port != 9090 {
		t.Fatalf("gone = %+v, want [9090]", gone)
	}
	// Pid change on same port = gone + added.
	added, gone = diffPorts([]helper.Port{p(8080, 10, "a")}, []helper.Port{p(8080, 99, "a2")})
	if len(added) != 1 || len(gone) != 1 {
		t.Fatalf("restarted owner: added=%+v gone=%+v, want 1 each", added, gone)
	}
	// Identical → nothing.
	added, gone = diffPorts(oldList, oldList)
	if len(added) != 0 || len(gone) != 0 {
		t.Fatalf("identical: added=%v gone=%v", added, gone)
	}
}

func TestRenderWatchFrame(t *testing.T) {
	ports := []helper.Port{p(8080, 10, "a"), p(5173, 12, "c")}
	added := map[portKey]bool{keyOf(ports[1]): true}
	gone := []helper.Port{p(9090, 11, "b")}
	frame := renderWatchFrame(ports, added, gone, "", time.Date(2026, 6, 15, 14, 32, 5, 0, time.UTC))
	for _, want := range []string{"spark ports --watch", "14:32:05", "2 listener(s)", "8080", "5173", "+", "closed:", "9090/tcp b (pid 11)"} {
		if !strings.Contains(frame, want) {
			t.Errorf("frame missing %q:\n%s", want, frame)
		}
	}
	empty := renderWatchFrame(nil, nil, nil, "vite", time.Now())
	if !strings.Contains(empty, `no listening ports matching "vite"`) {
		t.Errorf("empty frame wrong:\n%s", empty)
	}
}

func TestRunPortsWatchLoop(t *testing.T) {
	frames := [][]helper.Port{
		{p(8080, 10, "a")},
		{p(8080, 10, "a"), p(9090, 11, "b")},
		{p(9090, 11, "b")},
	}
	calls := 0
	fetch := func() ([]helper.Port, error) {
		i := calls
		if i >= len(frames) {
			i = len(frames) - 1
		}
		calls++
		return frames[i], nil
	}
	// NB: runPortsWatch clamps interval to >=100ms, so allow several frames.
	ctx, cancel := context.WithTimeout(context.Background(), 450*time.Millisecond)
	defer cancel()
	var buf bytes.Buffer
	runPortsWatch(ctx, fetch, "", 5*time.Millisecond, &buf, make(chan struct{}))
	out := buf.String()
	if !strings.Contains(out, "8080") || !strings.Contains(out, "9090") {
		t.Fatalf("frames missing ports:\n%s", out)
	}
	if !strings.Contains(out, "closed:") || !strings.Contains(out, "8080/tcp a (pid 10)") {
		t.Fatalf("closed line missing:\n%s", out)
	}
	if calls < 3 {
		t.Fatalf("fetch called %d times, want >=3", calls)
	}
}

func TestFilterPortsList(t *testing.T) {
	ports := []helper.Port{p(5173, 1, "bun"), p(8080, 2, "python3")}
	if got := filterPortsList(ports, "BUN"); len(got) != 1 || got[0].Port != 5173 {
		t.Fatalf("by name: %+v", got)
	}
	if got := filterPortsList(ports, "808"); len(got) != 1 || got[0].Port != 8080 {
		t.Fatalf("by port: %+v", got)
	}
	if got := filterPortsList(ports, ""); len(got) != 2 {
		t.Fatalf("empty filter should keep all: %+v", got)
	}
}
