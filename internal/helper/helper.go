// Package helper locates and talks to spark-core, the Rust scanning
// sidecar (ports/processes from /proc). Protocol: TSV lines, no header.
package helper

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

type Port struct {
	Port    int    `json:"port"`
	Proto   string `json:"proto"`
	Pid     int    `json:"pid"`
	Process string `json:"process"`
	Addr    string `json:"addr"`
}

type Proc struct {
	Pid     int    `json:"pid"`
	Process string `json:"process"`
	RSSKB   uint64 `json:"rss_kb"`
	State   string `json:"state"`
}

// Locate finds spark-core: $SPARK_CORE, beside this executable, on PATH,
// then the usual cargo build outputs (handy before `make install`).
func Locate() (string, error) {
	if v := os.Getenv("SPARK_CORE"); v != "" {
		if _, err := os.Stat(v); err == nil {
			return v, nil
		}
		return "", fmt.Errorf("SPARK_CORE=%s does not exist", v)
	}
	// On Windows the helper is spark-core.exe; Go's Stat does not append
	// extensions, so try both names in each candidate directory.
	names := []string{"spark-core"}
	if runtime.GOOS == "windows" {
		names = append(names, "spark-core.exe")
	}
	var dirs []string
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		dirs = append(dirs, dir,
			filepath.Join(dir, "..", "crates", "spark-core", "target", "release"),
			filepath.Join(dir, "..", "crates", "spark-core", "target", "debug"))
	}
	dirs = append(dirs,
		filepath.Join("crates", "spark-core", "target", "release"),
		filepath.Join("crates", "spark-core", "target", "debug"))
	for _, d := range dirs {
		for _, n := range names {
			c := filepath.Join(d, n)
			if _, err := os.Stat(c); err == nil {
				return c, nil
			}
		}
	}
	if p, err := exec.LookPath("spark-core"); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("spark-core not found — run `make build` (or set SPARK_CORE)")
}

func runCore(args ...string) ([]string, error) {
	bin, err := Locate()
	if err != nil {
		return nil, err
	}
	out, err := exec.Command(bin, args...).Output()
	if err != nil {
		return nil, fmt.Errorf("spark-core %v: %w", args, err)
	}
	var lines []string
	for _, l := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if l != "" {
			lines = append(lines, l)
		}
	}
	return lines, nil
}

// ParsePorts parses spark-core ports TSV. Pure — unit-tested.
func ParsePorts(lines []string) []Port {
	var ports []Port
	for _, l := range lines {
		f := strings.Split(l, "\t")
		if len(f) < 5 {
			continue
		}
		port, err1 := strconv.Atoi(f[0])
		pid, err2 := strconv.Atoi(f[2])
		if err1 != nil || err2 != nil {
			continue
		}
		ports = append(ports, Port{Port: port, Proto: f[1], Pid: pid, Process: f[3], Addr: f[4]})
	}
	sort.Slice(ports, func(i, j int) bool {
		if ports[i].Port != ports[j].Port {
			return ports[i].Port < ports[j].Port
		}
		return ports[i].Proto < ports[j].Proto
	})
	return ports
}

// ParseProcs parses spark-core procs TSV. Pure — unit-tested.
func ParseProcs(lines []string) []Proc {
	var procs []Proc
	for _, l := range lines {
		f := strings.Split(l, "\t")
		if len(f) < 4 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		rss, err2 := strconv.ParseUint(f[2], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		procs = append(procs, Proc{Pid: pid, Process: f[1], RSSKB: rss, State: f[3]})
	}
	return procs
}

func Ports() ([]Port, error) {
	lines, err := runCore("ports")
	if err != nil {
		return nil, err
	}
	return ParsePorts(lines), nil
}

func Procs() ([]Proc, error) {
	lines, err := runCore("procs")
	if err != nil {
		return nil, err
	}
	return ParseProcs(lines), nil
}

// SnapshotLines returns spark-core snapshot TSV lines for dir
// (RELPATH \t MTIME_NS \t SIZE), skipping dirs named in ignores
// (plus spark-core's built-in list: .git, target, node_modules, …).
func SnapshotLines(dir string, ignores []string) ([]string, error) {
	args := append([]string{"snapshot", dir}, ignores...)
	return runCore(args...)
}

// CandidatesLines returns spark-core du TSV lines for dir
// (RELPATH \t SIZE_BYTES \t FILE_COUNT) — cleanable directories.
func CandidatesLines(dir string) ([]string, error) {
	return runCore("du", dir)
}

// LargeLines returns spark-core large TSV lines for dir
// (RELPATH \t SIZE_BYTES) for files at least minBytes large.
func LargeLines(dir string, minBytes uint64) ([]string, error) {
	return runCore("large", dir, strconv.FormatUint(minBytes, 10))
}

// Available reports whether the helper can be found (for graceful fallback).
func Available() bool {
	_, err := Locate()
	return err == nil
}
