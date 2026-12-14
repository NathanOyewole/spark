package scaffold

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestValidateName(t *testing.T) {
	for _, ok := range []string{"myapp", "my-app", "my_app2", "A", "a1"} {
		if err := ValidateName(ok); err != nil {
			t.Errorf("ValidateName(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"", "1app", "-app", "my/app", "my.app", "my app", "..", ".hidden"} {
		if err := ValidateName(bad); err == nil {
			t.Errorf("ValidateName(%q) = nil, want error", bad)
		}
	}
}

func TestGenerateWithMapFS(t *testing.T) {
	efs := fstest.MapFS{
		"templates/demo/main.txt":  {Data: []byte("hello __SPARK_NAME__ from __SPARK_MODULE__ {{mustpass}}")},
		"templates/demo/sub/x.txt": {Data: []byte("plain")},
		// .tmpl suffix is stripped on output (needed so files like go.mod
		// don't create nested-module boundaries that hide the template).
		"templates/demo/greeting.txt.tmpl": {Data: []byte("hi __SPARK_NAME__")},
	}
	parent := t.TempDir()
	files, err := generate(efs, "templates", "demo", "myapp", parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 || files[0] != "greeting.txt" || files[1] != "main.txt" || files[2] != filepath.Join("sub", "x.txt") {
		t.Fatalf("files = %v", files)
	}
	data, err := os.ReadFile(filepath.Join(parent, "myapp", "main.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "hello myapp from myapp {{mustpass}}" {
		t.Fatalf("content = %q", data)
	}
}

func TestGenerateRefusals(t *testing.T) {
	efs := fstest.MapFS{
		"templates/demo/main.txt": {Data: []byte("x")},
	}
	parent := t.TempDir()
	// Non-empty dest.
	dest := filepath.Join(parent, "myapp")
	os.MkdirAll(dest, 0o755)
	os.WriteFile(filepath.Join(dest, "keep.txt"), []byte("mine"), 0o644)
	if _, err := generate(efs, "templates", "demo", "myapp", parent); err == nil {
		t.Fatal("non-empty dest should be refused")
	}
	data, _ := os.ReadFile(filepath.Join(dest, "keep.txt"))
	if string(data) != "mine" {
		t.Fatalf("existing file harmed: %q", data)
	}
	// Dest is a file.
	os.WriteFile(filepath.Join(parent, "afile"), []byte("x"), 0o644)
	if _, err := generate(efs, "templates", "demo", "afile", parent); err == nil {
		t.Fatal("file dest should be refused")
	}
	// Unknown template lists available ones.
	if _, err := generate(efs, "templates", "nope", "myapp", t.TempDir()); err == nil ||
		!strings.Contains(err.Error(), "demo") {
		t.Fatalf("unknown template error should list available: %v", err)
	}
}

func TestRealTemplates(t *testing.T) {
	names := List()
	want := []string{"go", "rust", "ts"}
	if len(names) != len(want) {
		t.Fatalf("List() = %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("List() = %v, want %v", names, want)
		}
	}
	keyFiles := map[string][]string{
		"go":   {"go.mod", "main.go", "spark.json"},
		"rust": {"Cargo.toml", filepath.Join("src", "main.rs"), "spark.json"},
		"ts":   {"package.json", filepath.Join("src", "index.ts"), "spark.json", "tsconfig.json"},
	}
	for _, tmpl := range want {
		parent := t.TempDir()
		files, err := Generate(tmpl, "testapp", parent)
		if err != nil {
			t.Fatalf("%s: %v", tmpl, err)
		}
		for _, kf := range keyFiles[tmpl] {
			if _, err := os.Stat(filepath.Join(parent, "testapp", kf)); err != nil {
				t.Errorf("%s template missing %s", tmpl, kf)
			}
		}
		// No unreplaced tokens anywhere; spark.json parses.
		for _, rel := range files {
			data, err := os.ReadFile(filepath.Join(parent, "testapp", rel))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), "__SPARK_") {
				t.Errorf("%s/%s still contains a token", tmpl, rel)
			}
			if strings.Contains(string(data), "testapp") != true && rel == "README.md" {
				t.Errorf("%s/README.md should contain project name", tmpl)
			}
		}
		sparkJSON, err := os.ReadFile(filepath.Join(parent, "testapp", "spark.json"))
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Services []struct {
				Cmd []string `json:"cmd"`
			} `json:"services"`
		}
		if err := json.Unmarshal(sparkJSON, &doc); err != nil || len(doc.Services) != 1 || len(doc.Services[0].Cmd) == 0 {
			t.Fatalf("%s spark.json invalid: %v (%s)", tmpl, err, sparkJSON)
		}
	}
	// Go template module line uses the project name.
	parent := t.TempDir()
	if _, err := Generate("go", "testapp", parent); err != nil {
		t.Fatal(err)
	}
	gomod, _ := os.ReadFile(filepath.Join(parent, "testapp", "go.mod"))
	if !strings.Contains(string(gomod), "module testapp") {
		t.Fatalf("go.mod = %q", gomod)
	}
}
