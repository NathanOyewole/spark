package watcher

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestParseAndDiff(t *testing.T) {
	old := ParseSnapshot([]string{
		"a.go\t100\t10",
		"b.go\t100\t20",
		"gone.go\t100\t5",
		"bad line",
		"c.go\tx\t5",
	})
	if len(old) != 3 {
		t.Fatalf("parsed %d entries, want 3: %v", len(old), old)
	}
	newSnap := ParseSnapshot([]string{
		"a.go\t100\t10",  // unchanged
		"b.go\t200\t20",  // mtime changed
		"c.go\t100\t5",   // added
		"d.go\t100\t999", // size-only change handled below
	})
	changed := Diff(old, newSnap)
	want := []string{"b.go", "c.go", "d.go", "gone.go"}
	if len(changed) != len(want) {
		t.Fatalf("changed = %v, want %v", changed, want)
	}
	for i := range want {
		if changed[i] != want[i] {
			t.Fatalf("changed = %v, want %v (sorted)", changed, want)
		}
	}
	// Identical snapshots diff to nothing.
	if got := Diff(old, old); len(got) != 0 {
		t.Fatalf("self-diff = %v, want empty", got)
	}
}

func TestWatchDebouncesAndTagsServices(t *testing.T) {
	// Fake snapshots: root /a changes once, then settles.
	mu := sync.Mutex{}
	calls := 0
	snap := func(root string) (Snapshot, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if root == "/a" && calls > 2 {
			return ParseSnapshot([]string{"main.go\t200\t10"}), nil
		}
		if root == "/a" {
			return ParseSnapshot([]string{"main.go\t100\t10"}), nil
		}
		return ParseSnapshot([]string{"index.ts\t100\t10"}), nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var got []Change
	var gotMu sync.Mutex
	done := make(chan error, 1)
	go func() {
		done <- Watch(ctx, []Root{
			{Path: "/a", Services: []int{0}},
			{Path: "/b", Services: []int{1}},
		}, 30*time.Millisecond, 60*time.Millisecond, snap, func(c Change) {
			gotMu.Lock()
			got = append(got, c)
			gotMu.Unlock()
		})
	}()

	// Wait for exactly one batch (service 0 only), then cancel.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		gotMu.Lock()
		n := len(got)
		gotMu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-done

	gotMu.Lock()
	defer gotMu.Unlock()
	if len(got) != 1 {
		t.Fatalf("want exactly 1 change batch, got %d: %+v", len(got), got)
	}
	if len(got[0].Services) != 1 || got[0].Services[0] != 0 {
		t.Fatalf("batch tagged wrong services: %+v", got[0])
	}
	if len(got[0].Files) != 1 || got[0].Files[0] != "main.go" {
		t.Fatalf("batch files wrong: %+v", got[0])
	}
}
