// Package runner: run several services at once with prefixed, coloured
// logs — the `spark run` command. Config is plain JSON (stdlib only).
//
// A single event loop owns all service state and selects over: process
// results, OS signals, and restart requests (from `spark watch`). Keeping
// every state transition in one goroutine avoids locks and races.
package runner

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"spark/internal/ui"
)

type Service struct {
	Name string            `json:"name"`
	Dir  string            `json:"dir,omitempty"` // relative to config file
	Cmd  []string          `json:"cmd"`           // argv, no shell
	Env  map[string]string `json:"env,omitempty"`
}

type Config struct {
	FailFast *bool     `json:"failFast,omitempty"` // stop all when one exits; default true
	Services []Service `json:"services"`
}

func (s Service) Label() string {
	if s.Name != "" {
		return s.Name
	}
	return strings.Join(s.Cmd, " ")
}

func (c Config) FailFastEnabled() bool {
	return c.FailFast == nil || *c.FailFast
}

func ParseConfig(data []byte) (Config, error) {
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse config: %w", err)
	}
	if len(cfg.Services) == 0 {
		return cfg, fmt.Errorf("config has no services")
	}
	for i, s := range cfg.Services {
		if len(s.Cmd) == 0 {
			return cfg, fmt.Errorf("service %d (%s) has empty cmd", i, s.Label())
		}
	}
	return cfg, nil
}

func LoadConfig(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	cfg, err := ParseConfig(data)
	if err != nil {
		return cfg, err
	}
	// Resolve service dirs relative to the config file, not the cwd.
	base := filepath.Dir(path)
	for i := range cfg.Services {
		if cfg.Services[i].Dir == "" {
			cfg.Services[i].Dir = base
		} else if !filepath.IsAbs(cfg.Services[i].Dir) {
			cfg.Services[i].Dir = filepath.Join(base, cfg.Services[i].Dir)
		}
	}
	return cfg, nil
}

// DefaultConfigPath finds spark.json in dir.
func DefaultConfigPath(dir string) string {
	for _, name := range []string{"spark.json", "spark.config.json"} {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// Options controls RunWithOptions.
type Options struct {
	NoFailFast bool
	// RestartCh receives service indices to restart (or -1 for all).
	// Nil disables restarts. Sends must not block forever after Run
	// returns — buffer the channel and/or select on a context.
	RestartCh <-chan int
}

func Run(cfg Config, noFailFast bool) int {
	return RunWithOptions(cfg, Options{NoFailFast: noFailFast})
}

type result struct {
	idx int
	gen int
	err error
}

type state struct {
	svc Service
	idx int
	cmd *exec.Cmd // nil while stopped/restarting
	gen int
}

// RunWithOptions starts all services, prefixes their output, forwards
// SIGINT/SIGTERM, restarts services on demand, and (under failFast) stops
// the rest when the first service exits. Returns a process exit code:
// the first non-zero service exit code, else 0 (1 if a service failed
// to start at all).
func RunWithOptions(cfg Config, opts Options) int {
	failFast := cfg.FailFastEnabled() && !opts.NoFailFast
	results := make(chan result, len(cfg.Services))
	states := make([]*state, len(cfg.Services))
	for i, svc := range cfg.Services {
		states[i] = &state{svc: svc, idx: i}
	}

	running := 0
	exitCode := 0
	for _, st := range states {
		if startService(st, results) {
			running++
		} else if exitCode == 0 {
			exitCode = 1
		}
	}
	if running == 0 {
		return exitCode
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	stopping := false
	pendingRestart := map[int]bool{}

	stopAll := func() {
		for _, st := range states {
			stopService(st)
		}
	}

	for running > 0 {
		select {
		case r := <-results:
			st := states[r.idx]
			if r.gen != st.gen {
				continue // stale result from a previous generation
			}
			st.cmd = nil
			if pendingRestart[r.idx] && !stopping {
				// Expected exit: this service is being restarted.
				delete(pendingRestart, r.idx)
				if startService(st, results) {
					// still running: count unchanged
				} else {
					running--
					if exitCode == 0 {
						exitCode = 1
					}
					if failFast && !stopping {
						stopping = true
						stopAll()
					}
				}
				continue
			}
			delete(pendingRestart, r.idx)
			running--
			// Record failures only for exits we did not cause: once
			// stopping (Ctrl-C / failFast teardown), a service dying by
			// our SIGTERM is expected, not a failure. Signal-killed
			// processes report ExitCode() == -1, which maps to 1.
			if !stopping && r.err != nil && exitCode == 0 {
				exitCode = 1
				if ee, ok := r.err.(*exec.ExitError); ok && ee.ExitCode() > 0 {
					exitCode = ee.ExitCode()
				}
			}
			if failFast && !stopping {
				stopping = true
				stopAll()
			}

		case idx := <-opts.RestartCh:
			if stopping {
				continue
			}
			targets := []int{idx}
			if idx < 0 {
				targets = targets[:0]
				for i := range states {
					targets = append(targets, i)
				}
			}
			for _, t := range targets {
				if t < 0 || t >= len(states) {
					continue
				}
				st := states[t]
				switch {
				case st.cmd != nil && !pendingRestart[t]:
					pendingRestart[t] = true
					stopService(st)
				case st.cmd == nil && !pendingRestart[t]:
					// Service already dead (e.g. exited under
					// --no-failfast): bring it straight back.
					if startService(st, results) {
						running++
					}
				}
			}

		case sig := <-sigCh:
			fmt.Fprintf(os.Stderr, "\n%s received (%s), stopping services…\n", ui.Yellow("spark"), sig)
			stopping = true
			pendingRestart = map[int]bool{}
			stopAll()
		}
	}
	return exitCode
}

// startService wires a service's stdout/stderr to prefixed pumps and
// launches its waiter. Returns false if the process could not start.
func startService(st *state, results chan<- result) bool {
	cmd := exec.Command(st.svc.Cmd[0], st.svc.Cmd[1:]...)
	cmd.Dir = st.svc.Dir
	cmd.Env = append(os.Environ(), envPairs(st.svc.Env)...)
	// Own process group so we can signal the whole tree.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	prefix := ui.Service(st.idx, st.svc.Label())
	stdout, err1 := cmd.StdoutPipe()
	stderr, err2 := cmd.StderrPipe()
	if err1 != nil || err2 != nil {
		fmt.Fprintf(os.Stderr, "%s failed to start: %v\n", prefix, firstErr(err1, err2))
		return false
	}
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed to start: %v\n", prefix, err)
		return false
	}
	st.cmd = cmd
	st.gen++
	gen := st.gen
	go pumpReader(stdout, prefix)
	go pumpReader(stderr, prefix)
	go func() { results <- result{idx: st.idx, gen: gen, err: cmd.Wait()} }()
	return true
}

func firstErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

func envPairs(m map[string]string) []string {
	var out []string
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	return out
}

func pumpReader(r io.Reader, prefix string) {
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadString('\n')
		if line != "" {
			fmt.Fprintf(os.Stdout, "%s %s", prefix, line)
			if !strings.HasSuffix(line, "\n") {
				fmt.Fprintln(os.Stdout)
			}
		}
		if err != nil {
			return
		}
	}
}

// stopService SIGTERMs the service's whole process group, escalating to
// SIGKILL after a grace period for TERM-ignorers.
func stopService(st *state) {
	if st.cmd == nil || st.cmd.Process == nil {
		return
	}
	pid := st.cmd.Process.Pid
	// Negative pid = whole process group (children included).
	if err := syscall.Kill(-pid, syscall.SIGTERM); err != nil {
		_ = st.cmd.Process.Kill()
	}
	go func() {
		time.Sleep(5 * time.Second)
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}()
}
