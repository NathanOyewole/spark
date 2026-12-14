package runner

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseConfig(t *testing.T) {
	cfg, err := ParseConfig([]byte(`{"services":[{"name":"api","cmd":["go","run","."]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.FailFastEnabled() {
		t.Fatal("failFast should default to true")
	}
	if cfg.Services[0].Label() != "api" {
		t.Fatalf("label = %q", cfg.Services[0].Label())
	}
	cfg2, _ := ParseConfig([]byte(`{"failFast":false,"services":[{"cmd":["true"]}]}`))
	if cfg2.FailFastEnabled() {
		t.Fatal("failFast=false not honoured")
	}
	if cfg2.Services[0].Label() != "true" {
		t.Fatalf("unnamed label = %q, want joined cmd", cfg2.Services[0].Label())
	}
}

func TestParseConfigErrors(t *testing.T) {
	if _, err := ParseConfig([]byte(`{}`)); err == nil {
		t.Fatal("empty services should error")
	}
	if _, err := ParseConfig([]byte(`{"services":[{"name":"x"}]}`)); err == nil {
		t.Fatal("empty cmd should error")
	}
	if _, err := ParseConfig([]byte(`not json`)); err == nil {
		t.Fatal("bad json should error")
	}
}

func TestLoadConfigResolvesDir(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "spark.json")
	os.WriteFile(p, []byte(`{"services":[{"name":"web","dir":"frontend","cmd":["bun","dev"]}]}`), 0o644)
	cfg, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "frontend")
	if cfg.Services[0].Dir != want {
		t.Fatalf("dir = %q, want %q", cfg.Services[0].Dir, want)
	}
}
