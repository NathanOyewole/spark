package helper

import "testing"

func TestParsePorts(t *testing.T) {
	got := ParsePorts([]string{
		"8080\ttcp\t1234\tmyapp\t0.0.0.0",
		"5173\ttcp6\t987\tbun\t::1",
		"garbage",
		"3000\ttcp\tx\tbad\t0.0.0.0",
	})
	if len(got) != 2 {
		t.Fatalf("want 2 ports, got %d: %+v", len(got), got)
	}
	if got[0].Port != 5173 || got[1].Port != 8080 { // sorted by port
		t.Fatalf("not sorted: %+v", got)
	}
	if got[1].Process != "myapp" || got[1].Pid != 1234 {
		t.Fatalf("bad row: %+v", got[1])
	}
}

func TestParsePortsEmpty(t *testing.T) {
	if got := ParsePorts(nil); len(got) != 0 {
		t.Fatalf("want 0, got %+v", got)
	}
}

func TestParseProcs(t *testing.T) {
	got := ParseProcs([]string{
		"42\tcode\t1048576\tS",
		"7\tinit\t1024\tS",
		"bad\tline",
	})
	if len(got) != 2 || got[0].Pid != 42 || got[0].RSSKB != 1048576 || got[0].State != "S" {
		t.Fatalf("bad parse: %+v", got)
	}
}
