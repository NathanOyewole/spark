package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// --- outdated dependency checks (opt-in via --deep; needs network/tools)

type outdatedRunner func(dir, name string, args ...string) (string, error)

type outdatedOps struct {
	run      outdatedRunner
	lookPath func(string) (string, error)
}

func realOutdatedOps() outdatedOps {
	return outdatedOps{
		run: func(dir, name string, args ...string) (string, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Dir = dir
			out, err := cmd.Output()
			return string(out), err
		},
		lookPath: exec.LookPath,
	}
}

// goUpdateLine matches both shapes of outdated-module line:
//
//	"mod v1.0.0 => v1.1.0"     (arrow form)
//	"mod v1.1.0 [v1.1.1]"      (bracket form printed by `go list -m -u`)
//
// Replace directives ("mod v0.0.0 => ./local/path") are excluded by the
// v-prefixed RHS requirement.
var goUpdateLine = regexp.MustCompile(`^(\S+)\s+(\S+)\s+(?:=>\s+(v[0-9][^\s]*)|\[(v[0-9][^\]]*)\])\s*$`)

func parseGoOutdated(output string) (count int, examples []string) {
	for _, line := range strings.Split(output, "\n") {
		m := goUpdateLine.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		newer := m[3]
		if newer == "" {
			newer = m[4]
		}
		count++
		if len(examples) < 3 {
			examples = append(examples, fmt.Sprintf("%s %s -> %s", m[1], m[2], newer))
		}
	}
	return count, examples
}

type outdatedEntry struct {
	Current string
	Latest  string
}

// parseJSOutdated parses npm/bun/pnpm outdated JSON. Handles:
//
//	npm:  {"pkg": {"current": "...", "latest": "...", ...}, ...}
//	bun:  [{"name": "pkg", "current": "...", "latest": "..."}]  (array)
//	pnpm: [{"name": "pkg", "current": "...", "latest": "..."}] (array)
//
// An entry counts as outdated when latest != "" and latest != current.
func parseJSOutdated(output string) (count int, examples []string, err error) {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return 0, nil, nil
	}
	entries := map[string]outdatedEntry{}
	if strings.HasPrefix(trimmed, "[") {
		var arr []struct {
			Name    string `json:"name"`
			Current string `json:"current"`
			Latest  string `json:"latest"`
		}
		if err := json.Unmarshal([]byte(trimmed), &arr); err != nil {
			return 0, nil, err
		}
		for _, e := range arr {
			entries[e.Name] = outdatedEntry{Current: e.Current, Latest: e.Latest}
		}
	} else {
		var obj map[string]outdatedEntryJSON
		if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
			return 0, nil, err
		}
		for name, e := range obj {
			// npm omits "current" when node_modules is absent; "wanted"
			// (the installed/locked version) is the next best thing.
			current := e.Current
			if current == "" {
				current = e.Wanted
			}
			entries[name] = outdatedEntry{Current: current, Latest: e.Latest}
		}
	}
	for name, e := range entries {
		if e.Latest != "" && e.Latest != e.Current {
			count++
			if len(examples) < 3 {
				examples = append(examples, fmt.Sprintf("%s %s -> %s", name, e.Current, e.Latest))
			}
		}
	}
	return count, examples, nil
}

type outdatedEntryJSON struct {
	Current string `json:"current"`
	Wanted  string `json:"wanted"`
	Latest  string `json:"latest"`
}

// parseCargoOutdated counts incompatible upgrades in `cargo outdated
// --format json` output: {"dependencies": {"incompatible": [{"name":...,
// "latest": "..."}]}}. Returns (count, ok) — ok=false if unparseable.
func parseCargoOutdated(output string) (int, bool) {
	var doc struct {
		Dependencies struct {
			Incompatible []struct {
				Name   string `json:"name"`
				Latest string `json:"latest"`
			} `json:"incompatible"`
		} `json:"dependencies"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(output)), &doc); err != nil {
		return 0, false
	}
	return len(doc.Dependencies.Incompatible), true
}

func outdatedCheck(name string, count int, examples []string, hint string) Check {
	if count == 0 {
		return Check{Name: name, Status: "ok", Detail: "all dependencies up to date"}
	}
	detail := fmt.Sprintf("%d outdated", count)
	if len(examples) > 0 {
		detail += " (e.g. " + strings.Join(examples, ", ") + ")"
	}
	return Check{Name: name, Status: "warn", Detail: detail, Hint: hint}
}

func checkOutdated(dir string, ops outdatedOps) []Check {
	var checks []Check

	if exists(dir, "go.mod") {
		out, err := ops.run(dir, "go", "list", "-m", "-u", "all")
		if err != nil && strings.TrimSpace(out) == "" {
			checks = append(checks, Check{Name: "deps (Go)", Status: "warn",
				Detail: "could not check (go list failed — offline?)", Hint: "go list -m -u all"})
		} else {
			n, ex := parseGoOutdated(out)
			checks = append(checks, outdatedCheck("deps (Go)", n, ex, "go get -u ./..."))
		}
	}

	if exists(dir, "package.json") {
		tool, args, hint := jsOutdatedCommand(dir)
		if _, err := ops.lookPath(tool); err != nil {
			checks = append(checks, Check{Name: "deps (JS)", Status: "warn",
				Detail: fmt.Sprintf("%s not found on PATH", tool)})
		} else {
			out, _ := ops.run(dir, tool, args...) // npm exits 1 when outdated exist; output still parses
			n, ex, perr := parseJSOutdated(out)
			if perr != nil {
				checks = append(checks, Check{Name: "deps (JS)", Status: "warn",
					Detail: "could not parse outdated output", Hint: hint})
			} else {
				checks = append(checks, outdatedCheck("deps (JS)", n, ex, hint))
			}
		}
	}

	if exists(dir, "Cargo.toml") {
		if _, err := ops.lookPath("cargo-outdated"); err != nil {
			checks = append(checks, Check{Name: "deps (Rust)", Status: "warn",
				Detail: "cargo-outdated not installed", Hint: "cargo install cargo-outdated"})
		} else {
			out, _ := ops.run(dir, "cargo-outdated", "--format", "json")
			if n, ok := parseCargoOutdated(out); ok {
				checks = append(checks, outdatedCheck("deps (Rust)", n, nil, "cargo update"))
			} else {
				checks = append(checks, Check{Name: "deps (Rust)", Status: "warn",
					Detail: "could not parse cargo outdated output", Hint: "cargo outdated"})
			}
		}
	}
	return checks
}

func jsOutdatedCommand(dir string) (tool string, args []string, hint string) {
	switch {
	case exists(dir, "bun.lockb") || exists(dir, "bun.lock"):
		return "bun", []string{"outdated", "--json"}, "bun update"
	case exists(dir, "pnpm-lock.yaml"):
		return "pnpm", []string{"outdated", "--format", "json"}, "pnpm update"
	default:
		return "npm", []string{"outdated", "--json"}, "npm update"
	}
}
