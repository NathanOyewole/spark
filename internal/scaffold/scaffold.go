// Package scaffold generates new projects from embedded templates.
//
// Templates live in templates/<name>/ and are rendered by plain token
// replacement (__SPARK_NAME__, __SPARK_MODULE__) rather than text/template:
// generated code (Go, TS) legitimately contains {{ }} sequences that must
// pass through untouched. Generation refuses to touch a non-empty target
// directory — scaffolding never overwrites existing work.
//
// A template file named "<output>.tmpl" is written as "<output>": this is
// required for files that would create a nested module boundary if
// embedded literally — a templates/go/go.mod makes the whole templates/go
// subtree invisible to //go:embed (verified experimentally).
package scaffold

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

//go:embed all:templates
var templatesFS embed.FS

const templatesRoot = "templates"

const (
	tokenName   = "__SPARK_NAME__"
	tokenModule = "__SPARK_MODULE__"
)

// List returns the available template names, sorted.
func List() []string {
	return listTemplates(templatesFS)
}

func listTemplates(efs fs.FS) []string {
	entries, err := fs.ReadDir(efs, templatesRoot)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names
}

var nameRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)

// ValidateName checks a project name is usable as a directory name and as
// a Go module / Cargo package / npm package name fragment.
func ValidateName(name string) error {
	if name == "" {
		return fmt.Errorf("name is required")
	}
	if !nameRE.MatchString(name) {
		return fmt.Errorf("invalid project name %q: must start with a letter and contain only letters, digits, '-' and '_'", name)
	}
	return nil
}

// Generate renders template into <parent>/<name>. Returns the sorted list
// of relative file paths written. Refuses non-empty existing targets.
func Generate(template, name, parent string) ([]string, error) {
	return generate(templatesFS, templatesRoot, template, name, parent)
}

func generate(efs fs.FS, root, template, name, parent string) ([]string, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	tdir := root + "/" + template
	info, err := fs.Stat(efs, tdir)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("unknown template %q (available: %s)", template, strings.Join(listTemplates(efs), ", "))
	}
	dest := filepath.Join(parent, name)
	createdDest := false
	if st, err := os.Stat(dest); err == nil {
		if !st.IsDir() {
			return nil, fmt.Errorf("%s already exists and is not a directory", dest)
		}
		entries, err := os.ReadDir(dest)
		if err != nil {
			return nil, err
		}
		if len(entries) > 0 {
			return nil, fmt.Errorf("%s already exists and is not empty — spark new refuses to overwrite", dest)
		}
	} else if os.IsNotExist(err) {
		createdDest = true
	} else {
		return nil, err
	}

	var written []string
	walkErr := fs.WalkDir(efs, tdir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(tdir, path)
		if err != nil {
			return err
		}
		rel = strings.TrimSuffix(rel, ".tmpl")
		data, err := fs.ReadFile(efs, path)
		if err != nil {
			return err
		}
		content := strings.ReplaceAll(string(data), tokenName, name)
		content = strings.ReplaceAll(content, tokenModule, name)
		out := filepath.Join(dest, rel)
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(out, []byte(content), 0o644); err != nil {
			return err
		}
		written = append(written, rel)
		return nil
	})
	if walkErr != nil {
		if createdDest {
			_ = os.RemoveAll(dest)
		}
		return nil, fmt.Errorf("generate %s: %w", template, walkErr)
	}
	sort.Strings(written)
	return written, nil
}
