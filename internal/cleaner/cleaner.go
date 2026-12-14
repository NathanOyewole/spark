// Package cleaner finds regenerable build/dependency directories
// (spark-core does the measuring walk) and deletes them — with guards:
// only known directory names, strictly inside the scanned root, real
// directories (never symlinks). Deletion mistakes are unrecoverable, so
// every check here fails closed.
package cleaner

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"spark/internal/helper"
)

// KnownDirs must mirror spark-core's CANDIDATE_DIRS. It is the allow-list
// enforced again at delete time (defence in depth: even if the helper
// emitted something unexpected, we refuse to remove it).
var KnownDirs = map[string]bool{
	"target": true, "node_modules": true, ".venv": true, "venv": true,
	"__pycache__": true, ".cache": true, "dist": true, "build": true,
	".next": true, ".nuxt": true, "coverage": true,
	".pytest_cache": true, ".mypy_cache": true, ".tox": true,
}

type Candidate struct {
	Path  string `json:"path"` // absolute
	Rel   string `json:"rel"`
	Size  uint64 `json:"size_bytes"`
	Files uint64 `json:"files"`
}

type LargeFile struct {
	Rel  string `json:"rel"`
	Size uint64 `json:"size_bytes"`
}

// ParseCandidates parses spark-core du TSV. Pure — tested.
// rootAbs is prepended to relpaths to form absolute paths.
func ParseCandidates(lines []string, rootAbs string) []Candidate {
	var out []Candidate
	for _, l := range lines {
		f := strings.Split(l, "\t")
		if len(f) < 3 {
			continue
		}
		size, err1 := strconv.ParseUint(f[1], 10, 64)
		files, err2 := strconv.ParseUint(f[2], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		out = append(out, Candidate{
			Path:  filepath.Join(rootAbs, f[0]),
			Rel:   f[0],
			Size:  size,
			Files: files,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	return out
}

// ParseLarge parses spark-core large TSV. Pure — tested.
func ParseLarge(lines []string) []LargeFile {
	var out []LargeFile
	for _, l := range lines {
		f := strings.Split(l, "\t")
		if len(f) < 2 {
			continue
		}
		size, err := strconv.ParseUint(f[1], 10, 64)
		if err != nil {
			continue
		}
		out = append(out, LargeFile{Rel: f[0], Size: size})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	return out
}

func FindCandidates(dir string) ([]Candidate, string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, "", err
	}
	lines, err := helper.CandidatesLines(abs)
	if err != nil {
		return nil, abs, err
	}
	return ParseCandidates(lines, abs), abs, nil
}

func FindLarge(dir string, minBytes uint64) ([]LargeFile, string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, "", err
	}
	lines, err := helper.LargeLines(abs, minBytes)
	if err != nil {
		return nil, abs, err
	}
	return ParseLarge(lines), abs, nil
}

func TotalSize(cands []Candidate) uint64 {
	var total uint64
	for _, c := range cands {
		total += c.Size
	}
	return total
}

// Delete removes one candidate after re-validating it against the
// allow-list and the scanned root. Returns an error (and removes
// nothing) if any check fails. The caller passes rootAbs from the scan.
func Delete(rootAbs string, c Candidate) error {
	if err := validate(rootAbs, c.Path); err != nil {
		return err
	}
	return os.RemoveAll(c.Path)
}

func validate(rootAbs, path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	// Must be strictly inside the scanned root (never the root itself).
	rel, err := filepath.Rel(rootAbs, abs)
	if err != nil || rel == "." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || rel == ".." {
		return fmt.Errorf("refusing to delete %s: not strictly inside %s", abs, rootAbs)
	}
	if !KnownDirs[filepath.Base(abs)] {
		return fmt.Errorf("refusing to delete %s: %q is not a known regenerable directory", abs, filepath.Base(abs))
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to delete %s: it is a symlink", abs)
	}
	if !info.IsDir() {
		return fmt.Errorf("refusing to delete %s: not a directory", abs)
	}
	return nil
}

// FormatBytes renders a byte count human-readably (binary units).
func FormatBytes(n uint64) string {
	const unit = 1024
	switch {
	case n >= unit*unit*unit*unit:
		return fmt.Sprintf("%.1f TiB", float64(n)/(unit*unit*unit*unit))
	case n >= unit*unit*unit:
		return fmt.Sprintf("%.1f GiB", float64(n)/(unit*unit*unit))
	case n >= unit*unit:
		return fmt.Sprintf("%.1f MiB", float64(n)/(unit*unit))
	case n >= unit:
		return fmt.Sprintf("%.1f KiB", float64(n)/unit)
	default:
		return fmt.Sprintf("%d B", n)
	}
}
