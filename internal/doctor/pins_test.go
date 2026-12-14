package doctor

import "testing"

func TestParseToolVersions(t *testing.T) {
	got := parseToolVersions("# comment\n\ngo 1.22.5\nnodejs 20.11.0 18.19.0\npython 3.12.1\n", ".tool-versions")
	if len(got) != 3 {
		t.Fatalf("want 3 pins, got %+v", got)
	}
	if got[0].Tool != "go" || got[0].Version != "1.22.5" {
		t.Fatalf("go pin wrong: %+v", got[0])
	}
	if got[1].Version != "20.11.0" {
		t.Fatalf("first version should win, got %+v", got[1])
	}
}

func TestParseMiseToml(t *testing.T) {
	content := `
[tools]
go = "1.22.5"
node = { version = "20.11.0" }
python = ["3.12.1", "3.11.0"] # trailing comment
# rust = "1.75.0"

[env]
FOO = "bar"
`
	got := parseMiseToml(content, "mise.toml")
	if len(got) != 3 {
		t.Fatalf("want 3 pins, got %+v", got)
	}
	want := map[string]string{"go": "1.22.5", "node": "20.11.0", "python": "3.12.1"}
	for _, p := range got {
		if want[p.Tool] != p.Version {
			t.Errorf("pin %+v, want version %q for %s", p, want[p.Tool], p.Tool)
		}
	}
}

func TestParseNvmrc(t *testing.T) {
	got := parseNvmrc("v20.11.0\n", ".nvmrc")
	if len(got) != 1 || got[0].Tool != "node" || got[0].Version != "20.11.0" || got[0].Alias {
		t.Fatalf("exact nvmrc wrong: %+v", got)
	}
	got = parseNvmrc("lts/iron\n", ".nvmrc")
	if len(got) != 1 || !got[0].Alias {
		t.Fatalf("alias nvmrc wrong: %+v", got)
	}
}

func TestVersionMatches(t *testing.T) {
	cases := []struct {
		pin, actual string
		want        bool
	}{
		{"1.22.5", "1.22.5", true},
		{"20", "20.11.0", true},
		{"20.11", "20.11.0", true},
		{"v20.11.0", "20.11.0", true},
		{"1.27.5", "1.27.5-X:nodwarf5", true},
		{"2.56", "2.56.1", true},
		{"2.5", "2.56.1", false}, // prefix but not at component boundary
		{"1.22.5", "1.27.5", false},
		{"20.11.0", "20.11", false},
		{"", "1.0.0", false},
	}
	for _, c := range cases {
		if got := versionMatches(c.pin, c.actual); got != c.want {
			t.Errorf("versionMatches(%q, %q) = %v, want %v", c.pin, c.actual, got, c.want)
		}
	}
}

func TestExtractVersion(t *testing.T) {
	cases := map[string]string{
		"go version go1.27.5-X:nodwarf5 linux/amd64": "1.27.5-X",
		"v26.15.0":                             "26.15.0",
		"git version 2.56.1":                   "2.56.1",
		"Python 3.14.10":                       "3.14.10",
		"rustc 1.100.1 (20ddd0171 2026-11-25)": "1.100.1",
		"no version here":                      "",
	}
	for in, want := range cases {
		if got := extractVersion(in); got != want {
			t.Errorf("extractVersion(%q) = %q, want %q", in, got, want)
		}
	}
}
