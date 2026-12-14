package cleaner

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseCandidatesSortsBySize(t *testing.T) {
	got := ParseCandidates([]string{
		"a/node_modules\t500\t3",
		"target\t2000\t9",
		"garbage",
		"x\tbad\t1",
	}, "/root")
	if len(got) != 2 {
		t.Fatalf("want 2, got %+v", got)
	}
	if got[0].Rel != "target" || got[0].Path != "/root/target" || got[0].Size != 2000 {
		t.Fatalf("sort/abs wrong: %+v", got[0])
	}
	if TotalSize(got) != 2500 {
		t.Fatalf("total = %d, want 2500", TotalSize(got))
	}
}

func TestParseLarge(t *testing.T) {
	got := ParseLarge([]string{"small\t10", "big\t100000", "bad"})
	if len(got) != 2 || got[0].Rel != "big" {
		t.Fatalf("bad parse/sort: %+v", got)
	}
}

func mkCandidate(t *testing.T, root, name string) Candidate {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "artifact"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return Candidate{Path: p, Rel: name}
}

func TestDeleteGuards(t *testing.T) {
	root := t.TempDir()

	// Happy path: known name, inside root, real dir.
	ok := mkCandidate(t, root, "target")
	if err := Delete(root, ok); err != nil {
		t.Fatalf("legit delete failed: %v", err)
	}
	if _, err := os.Stat(ok.Path); !os.IsNotExist(err) {
		t.Fatal("candidate still exists after delete")
	}

	// Unknown name: refused, untouched.
	src := mkCandidate(t, root, "src")
	if err := Delete(root, src); err == nil {
		t.Fatal("deleting src/ should be refused")
	}
	if _, err := os.Stat(src.Path); err != nil {
		t.Fatal("src/ was deleted despite refusal")
	}

	// Outside root: refused.
	outside := mkCandidate(t, t.TempDir(), "target")
	if err := Delete(root, outside); err == nil {
		t.Fatal("deleting outside root should be refused")
	}

	// The root itself: refused even if its name is a candidate name.
	parent := t.TempDir()
	namedRoot := filepath.Join(parent, "target")
	if err := os.MkdirAll(namedRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Delete(namedRoot, Candidate{Path: namedRoot}); err == nil {
		t.Fatal("deleting the scanned root itself should be refused")
	}

	// Symlink named like a candidate: refused, target untouched.
	realDir := mkCandidate(t, root, "real")
	link := filepath.Join(root, "node_modules")
	if err := os.Symlink(realDir.Path, link); err != nil {
		t.Fatal(err)
	}
	if err := Delete(root, Candidate{Path: link}); err == nil {
		t.Fatal("deleting a symlink should be refused")
	}
	if _, err := os.Stat(filepath.Join(realDir.Path, "artifact")); err != nil {
		t.Fatal("symlink target was harmed")
	}
}

func TestFormatBytes(t *testing.T) {
	cases := map[uint64]string{
		0:           "0 B",
		512:         "512 B",
		1024:        "1.0 KiB",
		1536:        "1.5 KiB",
		1024 * 1024: "1.0 MiB",
		5 << 30:     "5.0 GiB",
		1 << 40:     "1.0 TiB",
	}
	for in, want := range cases {
		if got := FormatBytes(in); got != want {
			t.Errorf("FormatBytes(%d) = %q, want %q", in, got, want)
		}
	}
}
