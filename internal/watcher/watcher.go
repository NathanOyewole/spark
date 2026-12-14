// Package watcher polls spark-core directory snapshots and reports
// debounced change batches, tagged with the services they affect.
//
// Polling (rather than native fsnotify/inotify) keeps it dependency-free
// in both Go and Rust, behaves identically over WSL/network mounts, and
// the snapshot walk is purely spark-core's job — this package only diffs.
package watcher

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"spark/internal/helper"
)

type FileState struct {
	MtimeNs int64
	Size    int64
}

// Snapshot maps relpath -> state.
type Snapshot map[string]FileState

// ParseSnapshot parses spark-core snapshot TSV lines. Pure — tested.
func ParseSnapshot(lines []string) Snapshot {
	snap := Snapshot{}
	for _, l := range lines {
		f := strings.Split(l, "\t")
		if len(f) < 3 {
			continue
		}
		mtime, err1 := strconv.ParseInt(f[1], 10, 64)
		size, err2 := strconv.ParseInt(f[2], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		snap[f[0]] = FileState{MtimeNs: mtime, Size: size}
	}
	return snap
}

// Diff returns sorted relpaths added, removed or modified between snapshots.
func Diff(old, new Snapshot) []string {
	var changed []string
	for path, st := range new {
		if prev, ok := old[path]; !ok || prev != st {
			changed = append(changed, path)
		}
	}
	for path := range old {
		if _, ok := new[path]; !ok {
			changed = append(changed, path)
		}
	}
	sort.Strings(changed)
	return changed
}

// Root is a watched directory and the service indices it belongs to.
type Root struct {
	Path     string
	Services []int
}

// Change is one debounced batch: files changed under a root, and the
// services that should restart because of it.
type Change struct {
	Root     string
	Files    []string
	Services []int
}

// SnapshotFunc fetches a snapshot for a root path. Injectable for tests.
type SnapshotFunc func(root string) (Snapshot, error)

// HelperSnapshot is the production SnapshotFunc, via spark-core.
func HelperSnapshot(ignores []string) SnapshotFunc {
	return func(root string) (Snapshot, error) {
		lines, err := helper.SnapshotLines(root, ignores)
		if err != nil {
			return nil, err
		}
		return ParseSnapshot(lines), nil
	}
}

const (
	DefaultInterval = 600 * time.Millisecond
	DefaultDebounce = 300 * time.Millisecond
	minInterval     = 50 * time.Millisecond
)

// Watch polls roots until ctx is cancelled, invoking onChange once per
// debounced batch of changes. Baseline is taken immediately; a root that
// errors during baseline is retried until it succeeds or ctx ends.
func Watch(ctx context.Context, roots []Root, interval, debounce time.Duration, snap SnapshotFunc, onChange func(Change)) error {
	if interval < minInterval {
		interval = minInterval
	}
	if debounce < 0 {
		debounce = 0
	}
	baseline := map[string]Snapshot{}
	for len(baseline) < len(roots) {
		for _, r := range roots {
			if _, ok := baseline[r.Path]; ok {
				continue
			}
			s, err := snap(r.Path)
			if err == nil {
				baseline[r.Path] = s
			}
		}
		if len(baseline) < len(roots) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(interval):
			}
		}
	}

	var pendingSince time.Time
	pending := false
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case now := <-ticker.C:
			current := map[string]Snapshot{}
			batches := []Change{}
			for _, r := range roots {
				s, err := snap(r.Path)
				if err != nil {
					current[r.Path] = baseline[r.Path] // keep old baseline; retry next tick
					continue
				}
				current[r.Path] = s
				if files := Diff(baseline[r.Path], s); len(files) > 0 {
					batches = append(batches, Change{Root: r.Path, Files: files, Services: r.Services})
				}
			}
			if len(batches) > 0 {
				if !pending {
					pending = true
					pendingSince = now
				}
				// Editors often write several files in a burst (and some
				// write temp+rename): only fire once changes go quiet.
				if now.Sub(pendingSince) >= debounce {
					for _, b := range batches {
						onChange(b)
					}
					baseline = current
					pending = false
				}
				continue
			}
			if pending && now.Sub(pendingSince) >= debounce {
				// Changes netted out (e.g. reverted) before firing.
				baseline = current
				pending = false
			}
		}
	}
}

// FormatChange renders a Change for logs, e.g. "src/main.go, go.mod (3 files)".
func FormatChange(c Change) string {
	const maxShown = 3
	shown := c.Files
	suffix := ""
	if len(shown) > maxShown {
		shown = shown[:maxShown]
		suffix = fmt.Sprintf(" (+%d more)", len(c.Files)-maxShown)
	}
	return fmt.Sprintf("%s%s — %d file(s) changed", strings.Join(shown, ", "), suffix, len(c.Files))
}
