package envcheck

import (
	"os"
	"path/filepath"
	"testing"
)

func writeTemp(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestParseAndCompare(t *testing.T) {
	dir := t.TempDir()
	exPath := writeTemp(t, dir, ".env.example", "# comment\nDATABASE_URL=\nAPI_KEY=changeme\nexport DEBUG=false\nEMPTY_OK=\n")
	envPath := writeTemp(t, dir, ".env", "DATABASE_URL=postgres://x\nDEBUG=\nEXTRA=1\nAPI_KEY=\"quoted\"\nAPI_KEY=dup\n")

	ex, err := Parse(exPath)
	if err != nil {
		t.Fatal(err)
	}
	env, err := Parse(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(ex.Entries) != 4 {
		t.Fatalf("example entries = %d, want 4", len(ex.Entries))
	}
	d := Compare(ex, env)
	// EMPTY_OK is in the example but missing from env; DEBUG is empty in env.
	if !contains(d.Missing, "EMPTY_OK") || len(d.Missing) != 1 {
		t.Fatalf("missing = %v, want [EMPTY_OK]", d.Missing)
	}
	if len(d.Extra) != 1 || d.Extra[0] != "EXTRA" {
		t.Fatalf("extra = %v, want [EXTRA]", d.Extra)
	}
	if len(d.Empty) != 1 || d.Empty[0] != "DEBUG" {
		t.Fatalf("empty = %v, want [DEBUG]", d.Empty)
	}
	if len(d.Duplicates) != 1 || d.Duplicates[0] != "API_KEY" {
		t.Fatalf("duplicates = %v, want [API_KEY]", d.Duplicates)
	}
	if got := env.ByKey["API_KEY"].Value; got != "quoted" {
		t.Fatalf("quoted value not unquoted: %q", got)
	}
}

func TestSyncRefusesOverwrite(t *testing.T) {
	dir := t.TempDir()
	writeTemp(t, dir, ".env.example", "A=1\n")
	writeTemp(t, dir, ".env", "A=orig\n")
	if _, err := Sync(dir, false); !ErrExists(err) {
		t.Fatalf("want exists-error, got %v", err)
	}
	if _, err := Sync(dir, true); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, ".env"))
	if string(got) != "A=1\n" {
		t.Fatalf("forced sync wrong: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, ".env.bak.spark")); err != nil {
		t.Fatalf("backup missing: %v", err)
	}
}
