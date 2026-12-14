// Package envcheck parses .env-style files and diffs them against an
// example file. Values are never exposed beyond emptiness — .env files
// hold secrets, so spark reports keys only.
package envcheck

import (
	"os"
	"path/filepath"
	"strings"
)

type Entry struct {
	Key   string
	Value string // raw, internal only — never printed by the CLI
	Line  int
}

type File struct {
	Path       string
	Entries    []Entry
	ByKey      map[string]Entry
	Duplicates []string
}

func Parse(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	f := &File{Path: path, ByKey: map[string]Entry{}}
	for i, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue // tolerate junk lines rather than dying
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		e := Entry{Key: key, Value: unquote(strings.TrimSpace(val)), Line: i + 1}
		if _, dup := f.ByKey[key]; dup {
			f.Duplicates = append(f.Duplicates, key)
		} else {
			f.ByKey[key] = e
		}
		f.Entries = append(f.Entries, e)
	}
	return f, nil
}

func unquote(v string) string {
	if len(v) >= 2 {
		if (v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'') {
			return v[1 : len(v)-1]
		}
	}
	return v
}

type Diff struct {
	Missing    []string // in example, not in env
	Extra      []string // in env, not in example
	Empty      []string // in env with empty values
	Duplicates []string
}

func (d Diff) Clean() bool {
	return len(d.Missing) == 0 && len(d.Empty) == 0 && len(d.Duplicates) == 0
}

// Compare diffs env against example (the source of truth for required keys).
func Compare(example, env *File) Diff {
	var d Diff
	for _, e := range example.Entries {
		if _, ok := env.ByKey[e.Key]; !ok {
			if !contains(d.Missing, e.Key) {
				d.Missing = append(d.Missing, e.Key)
			}
		}
	}
	for _, e := range env.Entries {
		if _, ok := example.ByKey[e.Key]; !ok && !contains(d.Extra, e.Key) {
			d.Extra = append(d.Extra, e.Key)
		}
	}
	seenEmpty := map[string]bool{}
	for _, e := range env.Entries {
		if e.Value == "" && !seenEmpty[e.Key] {
			seenEmpty[e.Key] = true
			d.Empty = append(d.Empty, e.Key)
		}
	}
	d.Duplicates = env.Duplicates
	return d
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// ExamplePath returns the first existing example file in dir, if any.
func ExamplePath(dir string) string {
	for _, name := range []string{".env.example", ".env.sample", ".env.template"} {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// Sync writes a fresh .env from an example file's raw contents.
// Refuses to overwrite unless force; backs up before overwriting.
func Sync(dir string, force bool) (string, error) {
	example := ExamplePath(dir)
	if example == "" {
		return "", os.ErrNotExist
	}
	target := filepath.Join(dir, ".env")
	if _, err := os.Stat(target); err == nil {
		if !force {
			return "", errExists
		}
		if err := copyFile(target, target+".bak.spark"); err != nil {
			return "", err
		}
	}
	data, err := os.ReadFile(example)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(target, data, 0o600); err != nil {
		return "", err
	}
	return target, nil
}

var errExists = &syncError{"envExists"}

type syncError struct{ s string }

func (e *syncError) Error() string {
	return ".env already exists (use --force to overwrite; a .bak.spark backup is kept)"
}

// ErrExists lets callers distinguish "refuse overwrite" from I/O errors.
func ErrExists(err error) bool {
	_, ok := err.(*syncError)
	return ok
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o600)
}
