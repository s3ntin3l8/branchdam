package indexer

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

// TestWatchReportsUnwatchedDirectories fails every directory add after the
// first K, the way the inotify watch limit does: onReady gets the number of
// directories beyond K, later failures reach onUnwatched, and the whole
// attempt logs a single Warn plus one Debug line per failed directory.
func TestWatchReportsUnwatchedDirectories(t *testing.T) {
	const limit, subdirs = 3, 5
	root := t.TempDir()
	for i := range subdirs {
		if err := os.Mkdir(filepath.Join(root, fmt.Sprintf("d%d", i)), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}

	var adds atomic.Int32
	newAdd := func(w *fsnotify.Watcher) addFunc {
		return func(path string) error {
			if adds.Add(1) > limit {
				return syscall.ENOSPC
			}
			return w.Add(path)
		}
	}

	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ready := make(chan int, 1)
	later := make(chan int, 8)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- watch(ctx, root, 20*time.Millisecond, log,
			func(Record) error { return nil }, nil, nil,
			func(n int) { ready <- n },
			func(n int) { later <- n },
			newAdd)
	}()

	select {
	case n := <-ready:
		// The root and limit-1 subdirectories got watches.
		if want := subdirs + 1 - limit; n != want {
			t.Errorf("onReady unwatched = %d, want %d", n, want)
		}
	case err := <-done:
		t.Fatalf("watch returned before onReady: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("onReady never fired")
	}

	// A directory created later, with a child, adds to the count.
	staged := filepath.Join(t.TempDir(), "new")
	if err := os.MkdirAll(filepath.Join(staged, "child"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Rename(staged, filepath.Join(root, "new")); err != nil {
		t.Fatalf("rename: %v", err)
	}
	select {
	case n := <-later:
		if n != 2 {
			t.Errorf("onUnwatched n = %d, want 2", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("onUnwatched never fired")
	}

	// Renaming an unwatched directory drops it from the count before it is
	// counted again under its new name, so the total does not grow.
	if err := os.Rename(filepath.Join(root, "new"), filepath.Join(root, "renamed")); err != nil {
		t.Fatalf("rename: %v", err)
	}
	for _, want := range []int{-2, 2} {
		select {
		case n := <-later:
			if n != want {
				t.Errorf("onUnwatched n = %d, want %d", n, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("onUnwatched never fired for the rename")
		}
	}

	// Join the watch before reading its log buffer.
	cancel()
	<-done
	if got := strings.Count(logs.String(), "level=WARN"); got != 1 {
		t.Errorf("Warn lines = %d, want 1:\n%s", got, logs.String())
	}
	// Each failed add: the initial walk's, then "new" and its child, then the
	// same two again under "renamed".
	wantDebug := subdirs + 1 - limit + 4
	if got := strings.Count(logs.String(), `level=DEBUG msg="indexer: could not watch directory"`); got != wantDebug {
		t.Errorf("Debug lines = %d, want %d:\n%s", got, wantDebug, logs.String())
	}
}
