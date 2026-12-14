package doctor

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// --- version pin files: .tool-versions (asdf/mise legacy), mise.toml, .nvmrc

type pin struct {
	Tool    string // as written in the pin file (nodejs, golang, …)
	Version string
	Source  string // basename of the file it came from
	Alias   bool   // non-exact pin (e.g. nvmrc "lts/iron")
}

var (
	toolVersionsLine = regexp.MustCompile(`^(\S+)\s+(\S+)`)
	miseKV           = regexp.MustCompile(`^([A-Za-z0-9_-]+)\s*=\s*(.+)$`)
	miseVersionField = regexp.MustCompile(`version\s*=\s*"([^"]+)"`)
	firstQuoted      = regexp.MustCompile(`"([^"]+)"`)
	versionRE        = regexp.MustCompile(`[vV]?(\d+\.\d+(?:\.\d+)?(?:[-+][0-9A-Za-z.-]+)?)`)
)

// parseToolVersions parses .tool-versions content: "<tool> <version> …" per
// line, # comments allowed. First listed version wins (asdf semantics).
func parseToolVersions(content, source string) []pin {
	var out []pin
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if m := toolVersionsLine.FindStringSubmatch(line); m != nil {
			out = append(out, pin{Tool: m[1], Version: m[2], Source: source})
		}
	}
	return out
}

// parseMiseToml extracts [tools] entries from mise.toml content. Handles
// `go = "1.22.5"`, `node = { version = "20.11.0" }` and list values
// (first entry wins). Line-based on purpose: full TOML is overkill here.
func parseMiseToml(content, source string) []pin {
	var out []pin
	inTools := false
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "[") {
			inTools = line == "[tools]"
			continue
		}
		if !inTools || line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Strip trailing comment (naive: fine for version values).
		if i := strings.Index(line, " #"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		m := miseKV.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		val := m[2]
		version := ""
		if vm := miseVersionField.FindStringSubmatch(val); vm != nil {
			version = vm[1]
		} else if qm := firstQuoted.FindStringSubmatch(val); qm != nil {
			version = qm[1]
		}
		if version != "" {
			out = append(out, pin{Tool: m[1], Version: version, Source: source})
		}
	}
	return out
}

// parseNvmrc parses .nvmrc content into a node pin. Values like "lts/iron"
// or "stable" are aliases (Alias=true), exact versions start with a digit.
func parseNvmrc(content, source string) []pin {
	v := strings.TrimSpace(strings.Split(content, "\n")[0])
	v = strings.TrimPrefix(v, "v")
	if v == "" {
		return nil
	}
	alias := !(v[0] >= '0' && v[0] <= '9')
	return []pin{{Tool: "node", Version: v, Source: source, Alias: alias}}
}

func readPins(dir string) []pin {
	var pins []pin
	if data, err := os.ReadFile(filepath.Join(dir, ".tool-versions")); err == nil {
		pins = append(pins, parseToolVersions(string(data), ".tool-versions")...)
	}
	for _, name := range []string{"mise.toml", ".mise.toml"} {
		if data, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
			pins = append(pins, parseMiseToml(string(data), name)...)
			break
		}
	}
	if data, err := os.ReadFile(filepath.Join(dir, ".nvmrc")); err == nil {
		pins = append(pins, parseNvmrc(string(data), ".nvmrc")...)
	}
	return pins
}

// pinBinary maps a pinned tool name to candidate binaries to probe.
func pinBinary(tool string) (bins []string, args []string) {
	switch tool {
	case "nodejs", "node":
		return []string{"node"}, []string{"--version"}
	case "golang", "go":
		return []string{"go"}, []string{"version"}
	case "python":
		return []string{"python3", "python"}, []string{"--version"}
	case "rust":
		return []string{"rustc"}, []string{"--version"}
	default:
		return []string{tool}, []string{"--version"}
	}
}

// extractVersion pulls the first semver-ish token out of --version output.
func extractVersion(output string) string {
	if m := versionRE.FindStringSubmatch(output); m != nil {
		return m[1]
	}
	return ""
}

// versionMatches reports whether actual satisfies pin: exact match, or
// actual extends pin at a component boundary ("20" ⊃ "20.11.0",
// "1.27.5" ⊃ "1.27.5-X:…") — but "2.5" does not match "2.56.1".
func versionMatches(pin, actual string) bool {
	pin = strings.TrimPrefix(strings.TrimSpace(pin), "v")
	actual = strings.TrimPrefix(strings.TrimSpace(actual), "v")
	if pin == "" || actual == "" {
		return false
	}
	if actual == pin {
		return true
	}
	if strings.HasPrefix(actual, pin) {
		next := actual[len(pin)]
		return next == '.' || next == '-' || next == '+' || next == ':'
	}
	return false
}

func checkPins(dir string) []Check {
	pins := readPins(dir)
	var checks []Check
	for _, p := range pins {
		name := fmt.Sprintf("pin %s (%s)", p.Tool, p.Source)
		if p.Alias {
			checks = append(checks, Check{Name: name, Status: "ok",
				Detail: fmt.Sprintf("pinned as alias %q — exact version not verified", p.Version)})
			continue
		}
		bins, args := pinBinary(p.Tool)
		actual := ""
		for _, bin := range bins {
			if out, found := toolVersion(bin, args...); found {
				actual = extractVersion(out)
				break
			}
		}
		switch {
		case actual == "":
			checks = append(checks, Check{Name: name, Status: "fail",
				Detail: fmt.Sprintf("pinned %s %s but %s not found on PATH", p.Tool, p.Version, bins[0]),
				Hint:   "install it (e.g. via mise/asdf) or update the pin file"})
		case versionMatches(p.Version, actual):
			checks = append(checks, Check{Name: name, Status: "ok",
				Detail: fmt.Sprintf("actual %s matches pin %s", actual, p.Version)})
		default:
			checks = append(checks, Check{Name: name, Status: "warn",
				Detail: fmt.Sprintf("actual %s, pinned %s", actual, p.Version),
				Hint:   "install the pinned version (mise install / asdf install), or update the pin"})
		}
	}
	return checks
}
