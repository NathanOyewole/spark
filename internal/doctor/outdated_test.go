package doctor

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseGoOutdated(t *testing.T) {
	out := "example.com/myapp\n" +
		"github.com/davecgh/go-spew v1.1.0 => v1.1.1\n" +
		"github.com/pkg/errors v0.9.1\n" +
		"local/replace v0.0.0 => ./local/path\n" + // replace directive: not an update
		"github.com/foo/bar v2.0.0 [v2.1.0]\n" + // bracket form from `go list -m -u`
		"golang.org/x/sys v0.17.0 => v0.18.0\n"
	n, ex := parseGoOutdated(out)
	if n != 3 {
		t.Fatalf("want 3 outdated, got %d (%v)", n, ex)
	}
	if len(ex) != 3 || !strings.Contains(ex[0], "go-spew") {
		t.Fatalf("examples wrong: %v", ex)
	}
}

func TestParseJSOutdatedNpm(t *testing.T) {
	out := `{
  "lodash": {"current": "4.17.20", "wanted": "4.17.21", "latest": "4.17.21", "location": "node_modules/lodash"},
  "react": {"current": "18.2.0", "wanted": "18.2.0", "latest": "18.2.0", "location": "node_modules/react"}
}`
	n, ex, err := parseJSOutdated(out)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || len(ex) != 1 || !strings.Contains(ex[0], "lodash") {
		t.Fatalf("npm parse: n=%d ex=%v", n, ex)
	}
}

func TestParseJSOutdatedArray(t *testing.T) {
	out := `[{"name":"bun-a","current":"1.0.0","latest":"2.0.0"},{"name":"bun-b","current":"3.0.0","latest":"3.0.0"}]`
	n, ex, err := parseJSOutdated(out)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || !strings.Contains(ex[0], "bun-a") {
		t.Fatalf("array parse: n=%d ex=%v", n, ex)
	}
	if _, _, err := parseJSOutdated("not json"); err == nil {
		t.Fatal("garbage should error")
	}
	if n, _, err := parseJSOutdated(""); n != 0 || err != nil {
		t.Fatalf("empty: n=%d err=%v", n, err)
	}
}

func TestParseCargoOutdated(t *testing.T) {
	out := `{"dependencies": {"incompatible": [{"name": "serde", "latest": "1.0.220"}], "transitive": []}}`
	n, ok := parseCargoOutdated(out)
	if !ok || n != 1 {
		t.Fatalf("cargo parse: n=%d ok=%v", n, ok)
	}
	if _, ok := parseCargoOutdated("nope"); ok {
		t.Fatal("garbage should not parse")
	}
}

func fakeOps(outputs map[string]string, missing map[string]bool) outdatedOps {
	return outdatedOps{
		run: func(dir, name string, args ...string) (string, error) {
			key := name + " " + strings.Join(args, " ")
			if out, ok := outputs[key]; ok {
				return out, nil
			}
			// generic fallback keyed by tool name
			if out, ok := outputs[name]; ok {
				return out, nil
			}
			return "", fmt.Errorf("no fake output for %s", key)
		},
		lookPath: func(name string) (string, error) {
			if missing[name] {
				return "", fmt.Errorf("%s not found", name)
			}
			return "/fake/" + name, nil
		},
	}
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCheckOutdatedGoAndJS(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "go.mod", "module x\n")
	writeFile(t, dir, "package.json", "{}")
	writeFile(t, dir, "package-lock.json", "{}")
	ops := fakeOps(map[string]string{
		"go list -m -u all":     "x v0.0.0\ngithub.com/a/b v1.0.0 => v1.1.0\n",
		"npm":                   `{"lodash": {"current": "4.17.20", "latest": "4.17.21"}}`,
		"cargo-outdated UNUSED": "",
	}, map[string]bool{})
	checks := checkOutdated(dir, ops)
	if len(checks) != 2 {
		t.Fatalf("want Go+JS checks, got %+v", checks)
	}
	if checks[0].Name != "deps (Go)" || checks[0].Status != "warn" {
		t.Fatalf("go check wrong: %+v", checks[0])
	}
	if checks[1].Name != "deps (JS)" || checks[1].Status != "warn" {
		t.Fatalf("js check wrong: %+v", checks[1])
	}
}

func TestCheckOutdatedMissingTools(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "package.json", "{}")
	writeFile(t, dir, "Cargo.toml", "[package]\nname=\"x\"\n")
	ops := fakeOps(nil, map[string]bool{"npm": true, "cargo-outdated": true})
	checks := checkOutdated(dir, ops)
	if len(checks) != 2 {
		t.Fatalf("want JS+Rust missing-tool warns, got %+v", checks)
	}
	for _, c := range checks {
		if c.Status != "warn" {
			t.Fatalf("missing tool should warn: %+v", c)
		}
	}
}

// Regression: the real runner must execute in the target dir, not the
// process cwd (which silently checks the wrong project).
func TestRealOutdatedOpsRunsInDir(t *testing.T) {
	if _, err := fakeOps(nil, nil).lookPath("go"); err != nil {
		t.Skip("go not on PATH")
	}
	dir := t.TempDir()
	writeFile(t, dir, "go.mod", "module example.com/fixture123\n\ngo 1.23\n")
	out, err := realOutdatedOps().run(dir, "go", "list", "-m", "-u", "all")
	if err != nil {
		t.Fatalf("go list in fixture: %v (out=%q)", err, out)
	}
	if !strings.Contains(out, "example.com/fixture123") {
		t.Fatalf("ran in wrong dir? output:\n%s", out)
	}
}

func TestCheckOutdatedUpToDate(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "go.mod", "module x\n")
	ops := fakeOps(map[string]string{"go": "x\n"}, nil)
	checks := checkOutdated(dir, ops)
	if len(checks) != 1 || checks[0].Status != "ok" {
		t.Fatalf("want single ok, got %+v", checks)
	}
}
