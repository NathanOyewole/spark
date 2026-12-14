// Package doctor: "is this project/environment healthy?" checks.
// Each check is ok (fine), warn (probably fix soon) or fail (broken/blocking).
package doctor

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"spark/internal/envcheck"
	"spark/internal/helper"
)

type Check struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok | warn | fail
	Detail string `json:"detail"`
	Hint   string `json:"hint,omitempty"`
}

// CommonPort describes a well-known dev port and what usually owns it.
type CommonPort struct {
	Port int
	What string
}

var CommonPorts = []CommonPort{
	{3000, "dev servers (Next.js, Rails, …)"},
	{5173, "Vite"},
	{8000, "Django / FastAPI / PHP"},
	{8080, "generic dev servers"},
	{5432, "PostgreSQL"},
	{6379, "Redis"},
	{27017, "MongoDB"},
	{11434, "Ollama"},
}

// Summary counts statuses.
func Summary(checks []Check) (ok, warn, fail int) {
	for _, c := range checks {
		switch c.Status {
		case "ok":
			ok++
		case "warn":
			warn++
		case "fail":
			fail++
		}
	}
	return
}

// Run executes every check against dir. ports may be nil (helper
// unavailable) — then common ports are probed by TCP dial instead.
func Run(dir string, ports []helper.Port) []Check {
	return RunDeep(dir, ports, false)
}

// RunDeep is Run plus (when deep is true) outdated-dependency checks,
// which shell out to ecosystem tools and may need the network.
func RunDeep(dir string, ports []helper.Port, deep bool) []Check {
	var checks []Check
	checks = append(checks, checkToolchains(dir)...)
	checks = append(checks, checkProject(dir)...)
	checks = append(checks, checkEnv(dir)...)
	checks = append(checks, checkGit(dir)...)
	checks = append(checks, checkPorts(ports)...)
	checks = append(checks, checkPins(dir)...)
	checks = append(checks, checkCerts(dir, time.Now())...)
	if deep {
		checks = append(checks, checkOutdated(dir, realOutdatedOps())...)
	}
	return checks
}

func exists(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

func toolVersion(name string, args ...string) (string, bool) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", false
	}
	out, err := exec.Command(path, args...).CombinedOutput()
	first := strings.TrimSpace(strings.Split(string(out), "\n")[0])
	if err != nil && first == "" {
		return path, true
	}
	return first, true
}

var toolchains = []struct {
	name    string
	version []string
	// neededBy returns a project file that makes this tool required, if any.
	neededBy string
}{
	{"git", []string{"--version"}, ".git"},
	{"go", []string{"version"}, "go.mod"},
	{"cargo", []string{"--version"}, "Cargo.toml"},
	{"rustc", []string{"--version"}, "Cargo.toml"},
	{"bun", []string{"--version"}, "bun.lockb"},
	{"node", []string{"--version"}, "package.json"},
	{"python3", []string{"--version"}, "pyproject.toml"},
	{"docker", []string{"--version"}, "docker-compose.yml"},
	{"make", []string{"--version"}, "Makefile"},
}

func checkToolchains(dir string) []Check {
	var checks []Check
	for _, t := range toolchains {
		needed := t.neededBy != "" && exists(dir, t.neededBy)
		ver, found := toolVersion(t.name, t.version...)
		switch {
		case found:
			short := strings.Fields(ver)
			detail := ver
			if len(short) > 2 && t.name == "go" {
				detail = short[2] // "go version go1.27 ..." -> go1.27...
			}
			checks = append(checks, Check{Name: t.name, Status: "ok", Detail: detail})
		case needed:
			checks = append(checks, Check{Name: t.name, Status: "fail",
				Detail: fmt.Sprintf("missing, but %s needs it", t.neededBy),
				Hint:   "install it, or remove the project files"})
		default:
			checks = append(checks, Check{Name: t.name, Status: "warn", Detail: "not found"})
		}
	}
	return checks
}

func checkProject(dir string) []Check {
	var checks []Check
	isGo, isRust, isJS := exists(dir, "go.mod"), exists(dir, "Cargo.toml"), exists(dir, "package.json")
	py := exists(dir, "pyproject.toml") || exists(dir, "requirements.txt")
	switch {
	case isGo || isRust || isJS || py:
		var stacks []string
		if isGo {
			stacks = append(stacks, "Go")
		}
		if isRust {
			stacks = append(stacks, "Rust")
		}
		if isJS {
			stacks = append(stacks, "JS/TS")
		}
		if py {
			stacks = append(stacks, "Python")
		}
		checks = append(checks, Check{Name: "project", Status: "ok",
			Detail: strings.Join(stacks, " + ") + " detected"})
	default:
		checks = append(checks, Check{Name: "project", Status: "warn",
			Detail: "no go.mod / Cargo.toml / package.json / pyproject.toml here",
			Hint:   "run spark from your project root (or pass --dir)"})
	}
	if isJS {
		lockfiles := []string{"bun.lock", "bun.lockb", "package-lock.json", "yarn.lock", "pnpm-lock.yaml"}
		found := false
		for _, lf := range lockfiles {
			if exists(dir, lf) {
				found = true
				checks = append(checks, Check{Name: "lockfile", Status: "ok", Detail: lf})
			}
		}
		if !found {
			checks = append(checks, Check{Name: "lockfile", Status: "warn",
				Detail: "package.json has no lockfile",
				Hint:   "install deps once to pin exact versions"})
		}
	}
	if exists(dir, "docker-compose.yml") || exists(dir, "compose.yml") || exists(dir, "compose.yaml") {
		checks = append(checks, Check{Name: "compose", Status: "ok", Detail: "docker compose file present"})
	}
	return checks
}

func checkEnv(dir string) []Check {
	example := envcheck.ExamplePath(dir)
	envFile := filepath.Join(dir, ".env")
	if example == "" && !exists(dir, ".env") {
		return []Check{{Name: "env", Status: "ok", Detail: "no .env / .env.example — nothing to check"}}
	}
	if example == "" {
		return []Check{{Name: "env", Status: "warn", Detail: ".env exists but no .env.example",
			Hint: "add an example file so teammates know which keys are required"}}
	}
	if !exists(dir, ".env") {
		return []Check{{Name: "env", Status: "warn",
			Detail: fmt.Sprintf("%s exists but .env is missing", filepath.Base(example)),
			Hint:   "run `spark env sync` to create one"}}
	}
	ex, err1 := envcheck.Parse(example)
	env, err2 := envcheck.Parse(envFile)
	if err1 != nil || err2 != nil {
		return []Check{{Name: "env", Status: "fail", Detail: "could not parse env files"}}
	}
	d := envcheck.Compare(ex, env)
	if d.Clean() {
		return []Check{{Name: "env", Status: "ok",
			Detail: fmt.Sprintf(".env matches %s (%d keys)", filepath.Base(example), len(env.ByKey))}}
	}
	var problems []string
	if len(d.Missing) > 0 {
		problems = append(problems, fmt.Sprintf("missing keys: %s", strings.Join(d.Missing, ", ")))
	}
	if len(d.Empty) > 0 {
		problems = append(problems, fmt.Sprintf("empty values: %s", strings.Join(d.Empty, ", ")))
	}
	if len(d.Duplicates) > 0 {
		problems = append(problems, fmt.Sprintf("duplicate keys: %s", strings.Join(d.Duplicates, ", ")))
	}
	return []Check{{Name: "env", Status: "warn", Detail: strings.Join(problems, "; "),
		Hint: "run `spark env check` for detail"}}
}

func gitOut(dir string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	return strings.TrimSpace(string(out)), err
}

func checkGit(dir string) []Check {
	if _, err := gitOut(dir, "rev-parse", "--is-inside-work-tree"); err != nil {
		return []Check{{Name: "git", Status: "warn", Detail: "not a git repository"}}
	}
	var checks []Check
	branch, _ := gitOut(dir, "branch", "--show-current")
	if branch == "" {
		branch = "(detached HEAD)"
	}
	status, _ := gitOut(dir, "status", "--porcelain")
	dirty := 0
	if status != "" {
		dirty = len(strings.Split(status, "\n"))
	}
	detail := fmt.Sprintf("branch %s", branch)
	if dirty > 0 {
		detail += fmt.Sprintf(", %d uncommitted file(s)", dirty)
	}
	checks = append(checks, Check{Name: "git", Status: "ok", Detail: detail})

	// Ahead/behind vs upstream, when one exists.
	if _, err := gitOut(dir, "rev-parse", "@{u}"); err == nil {
		if ab, err := gitOut(dir, "rev-list", "--left-right", "--count", "@{u}...HEAD"); err == nil {
			f := strings.Fields(ab)
			if len(f) == 2 {
				behind, _ := strconv.Atoi(f[0])
				if behind > 0 {
					checks = append(checks, Check{Name: "git upstream", Status: "warn",
						Detail: fmt.Sprintf("%d commit(s) behind upstream", behind),
						Hint:   "git pull"})
				}
			}
		}
	}
	return checks
}

func checkPorts(ports []helper.Port) []Check {
	byPort := map[int][]helper.Port{}
	for _, p := range ports {
		byPort[p.Port] = append(byPort[p.Port], p)
	}
	var checks []Check
	helperUp := ports != nil
	for _, cp := range CommonPorts {
		if ours, busy := byPort[cp.Port]; busy {
			owner := ours[0].Process
			if ours[0].Pid > 0 {
				owner = fmt.Sprintf("%s (pid %d)", owner, ours[0].Pid)
			}
			checks = append(checks, Check{Name: fmt.Sprintf("port %d", cp.Port), Status: "warn",
				Detail: fmt.Sprintf("in use by %s — %s", owner, cp.What),
				Hint:   fmt.Sprintf("spark ports --kill %d", cp.Port)})
			continue
		}
		if !helperUp {
			// Fallback: probe by dialing. Open = busy, owner unknown.
			addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(cp.Port))
			conn, err := net.DialTimeout("tcp", addr, 150*time.Millisecond)
			if err == nil {
				conn.Close()
				checks = append(checks, Check{Name: fmt.Sprintf("port %d", cp.Port), Status: "warn",
					Detail: fmt.Sprintf("in use (spark-core unavailable, owner unknown) — %s", cp.What)})
				continue
			}
		}
		checks = append(checks, Check{Name: fmt.Sprintf("port %d", cp.Port), Status: "ok",
			Detail: "free — " + cp.What})
	}
	return checks
}
