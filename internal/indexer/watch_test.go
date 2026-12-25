package indexer

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

func testLogger() *slog.Logger { return slog.New(slog.DiscardHandler) }

// noRemovals is the stub onRemove for tests that never delete files: it logs
// rather than fails so a spurious removal callback is visible in the output.
func noRemovals(t *testing.T) func(string) error {
	t.Helper()
	return func(path string) error {
		t.Logf("watch removal (unexpected in this test): %s", path)
		return nil
	}
}

// noOverflows is the onOverflow callback for tests that do not expect an
// inotify queue overflow: it fails the test if one happens.
func noOverflows(t *testing.T) func(error) {
	t.Helper()
	return func(err error) {
		t.Errorf("watch overflow (unexpected in this test): %v", err)
	}
}

// waitFor polls cond until it's true or the deadline passes, failing the
// test otherwise. fsnotify delivery is asynchronous (a real kernel queue),
// so watch tests poll rather than asserting on a fixed sleep.
func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s", timeout)
}

// startWatch runs Watch on root until ctx is cancelled and returns once
// onReady has fired, so every change the caller makes afterwards is reported.
func startWatch(t *testing.T, ctx context.Context, root string, debounce time.Duration,
	onEvent func(Record) error, onRemove func(string) error) {
	t.Helper()
	ready := make(chan struct{})
	done := make(chan error, 1)
	onOverflow := noOverflows(t)
	go func() {
		done <- Watch(ctx, root, debounce, testLogger(), onEvent, onRemove, onOverflow, func(int) { close(ready) }, nil)
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("Watch returned before onReady: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("onReady never fired")
	}
}

func TestWatchReportsNewFile(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var seen []string

	startWatch(t, ctx, root, 20*time.Millisecond, func(r Record) error {
		mu.Lock()
		seen = append(seen, r.Path)
		mu.Unlock()
		return nil
	}, noRemovals(t))

	target := filepath.Join(root, "new.txt")
	if err := os.WriteFile(target, []byte("hello"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	waitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, p := range seen {
			if p == target {
				return true
			}
		}
		return false
	})
}

func TestWatchDebouncesRapidWrites(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var callCount int

	const debounce = 100 * time.Millisecond
	startWatch(t, ctx, root, debounce, func(r Record) error {
		mu.Lock()
		callCount++
		mu.Unlock()
		return nil
	}, noRemovals(t))

	target := filepath.Join(root, "burst.txt")
	// Ten rapid writes within well under the debounce window should
	// coalesce into far fewer than ten callbacks.
	for i := 0; i < 10; i++ {
		if err := os.WriteFile(target, []byte{byte(i)}, 0o644); err != nil {
			t.Fatalf("write fixture: %v", err)
		}
		// Paces the burst; each gap stays well inside the debounce window.
		time.Sleep(5 * time.Millisecond)
	}

	// Wait past the debounce window from the last write, then check: extra
	// callbacks that should not happen need a window to show up in.
	time.Sleep(debounce + 200*time.Millisecond)

	mu.Lock()
	got := callCount
	mu.Unlock()
	if got == 0 {
		t.Fatal("debounced callback never fired")
	}
	if got >= 10 {
		t.Errorf("callCount = %d, want well under 10 (writes should have coalesced)", got)
	}
}

func TestWatchTracksNewSubdirectory(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var seen []string
	startWatch(t, ctx, root, 20*time.Millisecond, func(r Record) error {
		mu.Lock()
		seen = append(seen, r.Path)
		mu.Unlock()
		return nil
	}, noRemovals(t))

	subdir := filepath.Join(root, "newsub")
	if err := os.Mkdir(subdir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// A probe report proves the new directory is watched: it comes either
	// from the walk that follows the watch add, or from the watch itself.
	probe := filepath.Join(subdir, "probe.txt")
	if err := os.WriteFile(probe, []byte("x"), 0o644); err != nil {
		t.Fatalf("write probe in new subdir: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return slices.Contains(seen, probe)
	})

	target := filepath.Join(subdir, "inside.txt")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatalf("write fixture in new subdir: %v", err)
	}

	waitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, p := range seen {
			if p == target {
				return true
			}
		}
		return false
	})
}

func TestWatchReportsRemoval(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var removed []string
	startWatch(t, ctx, root, 20*time.Millisecond, func(r Record) error { return nil },
		func(path string) error {
			mu.Lock()
			removed = append(removed, path)
			mu.Unlock()
			return nil
		})

	target := filepath.Join(root, "gone.txt")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if err := os.Remove(target); err != nil {
		t.Fatalf("remove fixture: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, p := range removed {
			if p == target {
				return true
			}
		}
		return false
	})
}

// TestWatchCallsOnReadyOnceInstalled backs the pipeline's restart heal
// (#735): onReady fires once, after every directory under root is watched,
// so a file created in a subdirectory the moment onReady returns is
// already reported by the watch.
func TestWatchCallsOnReadyOnceInstalled(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var seen []string
	var readyCalls atomic.Int32
	ready := make(chan struct{})
	go func() {
		_ = Watch(ctx, root, 20*time.Millisecond, testLogger(), func(r Record) error {
			mu.Lock()
			seen = append(seen, r.Path)
			mu.Unlock()
			return nil
		}, noRemovals(t), noOverflows(t), func(int) {
			if readyCalls.Add(1) == 1 {
				close(ready)
			}
		}, nil)
	}()

	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("onReady never fired")
	}
	// No sleep: the watch must already cover sub.
	target := filepath.Join(sub, "after-ready.txt")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, p := range seen {
			if p == target {
				return true
			}
		}
		return false
	})
	if got := readyCalls.Load(); got != 1 {
		t.Errorf("onReady calls = %d, want 1", got)
	}
}

// TestLogWatcherErrorDistinguishesOverflow backs #87: an operator must be
// able to tell "fsnotify's kernel queue overflowed, events were dropped"
// apart from any other watcher error in the logs -- a plain uniform "watch
// error" line for both looked identical to "nothing happened" at a glance.
func TestLogWatcherErrorDistinguishesOverflow(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))

	logWatcherError(log, fsnotify.ErrEventOverflow)
	overflowMsg := buf.String()
	if !strings.Contains(overflowMsg, "overflow") {
		t.Errorf("overflow log missing the word 'overflow': %q", overflowMsg)
	}
	if !strings.Contains(overflowMsg, "level=ERROR") {
		t.Errorf("overflow log level = %q, want ERROR (this is real, silent data loss at the kernel level)", overflowMsg)
	}

	buf.Reset()
	logWatcherError(log, errors.New("some other watcher error"))
	otherMsg := buf.String()
	if strings.Contains(otherMsg, "overflow") {
		t.Errorf("a non-overflow error was logged as an overflow: %q", otherMsg)
	}
	if !strings.Contains(otherMsg, "level=WARN") {
		t.Errorf("non-overflow log level = %q, want WARN", otherMsg)
	}

	if overflowMsg == otherMsg {
		t.Error("overflow and non-overflow errors produced identical log lines -- not distinguishable")
	}
}

func TestDebouncerStopAllPreventsPendingCallbacks(t *testing.T) {
	d := newDebouncer(20 * time.Millisecond)

	var mu sync.Mutex
	called := false

	d.trigger("key", func() {
		mu.Lock()
		called = true
		mu.Unlock()
	})

	// Stop before timer fires
	d.stopAll()

	// Wait past the delay: the callback must NOT run within this window.
	time.Sleep(50 * time.Millisecond)

	mu.Lock()
	got := called
	mu.Unlock()

	if got {
		t.Errorf("callback was executed after stopAll")
	}

	// Triggering on a stopped debouncer should also be a no-op
	d.trigger("key2", func() {
		mu.Lock()
		called = true
		mu.Unlock()
	})
	// Same window as above: nothing may fire on a stopped debouncer.
	time.Sleep(50 * time.Millisecond)

	mu.Lock()
	got2 := called
	mu.Unlock()

	if got2 {
		t.Errorf("callback was executed on closed debouncer")
	}
}

// A watch root whose own path contains a hidden component (e.g.
// /home/u/.local/share/dam, /mnt/.snapshots/x) must still deliver events:
// the hidden-path filter applies to the part below the root, not the root.
func TestWatchWorksWhenRootPathHasHiddenComponent(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".hidden-parent", "library")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var seen []string
	startWatch(t, ctx, root, 20*time.Millisecond, func(r Record) error {
		mu.Lock()
		seen = append(seen, r.Path)
		mu.Unlock()
		return nil
	}, noRemovals(t))

	target := filepath.Join(root, "photo.jpg")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, p := range seen {
			if p == target {
				return true
			}
		}
		return false
	})
}

// A directory that appears already populated (moved/copied in) must report
// the files it carries: only the directory itself used to produce an event,
// which was ignored, so its contents stayed unindexed until a manual scan.
func TestWatchReportsFilesInsideMovedInDirectory(t *testing.T) {
	root := t.TempDir()
	staging := t.TempDir() // outside the watch root, same filesystem
	populated := filepath.Join(staging, "trip")
	if err := os.MkdirAll(filepath.Join(populated, "day1"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"a.jpg", filepath.Join("day1", "b.jpg")} {
		if err := os.WriteFile(filepath.Join(populated, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	seen := map[string]bool{}
	startWatch(t, ctx, root, 20*time.Millisecond, func(r Record) error {
		mu.Lock()
		seen[r.Path] = true
		mu.Unlock()
		return nil
	}, noRemovals(t))

	dst := filepath.Join(root, "trip")
	if err := os.Rename(populated, dst); err != nil {
		t.Skipf("cross-dir rename unsupported here: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return seen[filepath.Join(dst, "a.jpg")] && seen[filepath.Join(dst, "day1", "b.jpg")]
	})
}

// A file that is still growing when the debounce fires (a large copy that
// paused for longer than the debounce) must not be reported half-written:
// hashing a partial file would index a wrong hash and later archive that node
// as a spurious "version collision". It is reported once, after it settles.
func TestWatchWaitsForGrowingFileToSettle(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The watcher treats a file as settled once its size holds for about
	// 2 x debounce, so each pause between chunks must exceed the debounce
	// (or a naive debounce would fire mid-copy) and stay well under twice
	// it. 1.3 x debounce leaves 0.7 x debounce of slack, which at 300ms
	// absorbs a scheduler stall on a loaded -race runner (#581).
	const debounce = 300 * time.Millisecond
	const pause = debounce * 13 / 10

	var mu sync.Mutex
	var sizes []int64
	startWatch(t, ctx, root, debounce, func(r Record) error {
		mu.Lock()
		sizes = append(sizes, r.Size)
		mu.Unlock()
		return nil
	}, noRemovals(t))

	target := filepath.Join(root, "big.mov")
	f, err := os.Create(target)
	if err != nil {
		t.Fatal(err)
	}
	// Append in chunks with pauses longer than the debounce but shorter than
	// the settle window.
	var total int64
	for i := 0; i < 4; i++ {
		n, _ := f.WriteString(strings.Repeat("x", 1000))
		total += int64(n)
		// No f.Sync(): the size is visible to Lstat from the page cache, and
		// an fsync that stalls on a busy disk stretches the gap between
		// chunks past the settle window (#557).
		time.Sleep(pause)
	}
	_ = f.Close()

	const timeout = 10 * time.Second
	waitFor(t, timeout, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(sizes) > 0 && sizes[len(sizes)-1] == total
	})
	// A late duplicate report could still be on its way. Rather than a fixed
	// grace sleep, wait until the report count has held still for
	// 3 x debounce (longer than the ~2 x debounce settle window, so a second
	// settle of the same file would land inside it). Only then is "exactly
	// once" a stable answer. The quiet wait gets its own deadline, set now
	// that the first wait has returned, rather than sharing one set before
	// it: a slow first wait must not starve this one of its budget.
	quiet := 3 * debounce
	quietDeadline := time.Now().Add(timeout)
	lastLen, lastChange := -1, time.Now()
	waitFor(t, time.Until(quietDeadline), func() bool {
		mu.Lock()
		n := len(sizes)
		mu.Unlock()
		if n != lastLen {
			lastLen, lastChange = n, time.Now()
			return false
		}
		return time.Since(lastChange) >= quiet
	})
	mu.Lock()
	defer mu.Unlock()
	for _, sz := range sizes {
		if sz != total {
			t.Fatalf("reported a partially written file (size %d of %d); all reports: %v", sz, total, sizes)
		}
	}
	if len(sizes) != 1 {
		t.Fatalf("reported %d times, want once after it settles; all reports: %v", len(sizes), sizes)
	}
}

// A callback that finishes its settle sleep while a newer trigger for the same
// path is armed must stand down: the newer callback reports the final state.
func TestDebouncerPendingTracksArmedTimer(t *testing.T) {
	d := newDebouncer(50 * time.Millisecond)
	defer d.stopAll()
	if d.pending("a") {
		t.Fatal("pending before any trigger")
	}
	fired := make(chan struct{})
	d.trigger("a", func() { close(fired) })
	if !d.pending("a") {
		t.Fatal("not pending after trigger")
	}
	select {
	case <-fired:
	case <-time.After(5 * time.Second):
		t.Fatal("timer never fired")
	}
	if d.pending("a") {
		t.Fatal("still pending after the timer fired")
	}
}

func TestWatchIgnoresPartFiles(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	seen := map[string]bool{}
	startWatch(t, ctx, root, 20*time.Millisecond, func(r Record) error {
		mu.Lock()
		seen[filepath.Base(r.Path)] = true
		mu.Unlock()
		return nil
	}, noRemovals(t))

	if err := os.WriteFile(filepath.Join(root, "staged.jpg.part"), []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "real.jpg"), []byte("complete"), 0o644); err != nil {
		t.Fatal(err)
	}

	waitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return seen["real.jpg"]
	})

	mu.Lock()
	defer mu.Unlock()
	if seen["staged.jpg.part"] {
		t.Fatalf("watcher reported .part file: %+v", seen)
	}
}

func TestWatchSkipsHousekeepingFiles(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	seen := map[string]bool{}
	startWatch(t, ctx, root, 20*time.Millisecond, func(r Record) error {
		mu.Lock()
		seen[filepath.Base(r.Path)] = true
		mu.Unlock()
		return nil
	}, noRemovals(t))

	for name, body := range map[string]string{
		"DJI_0001_D.SCR": "screen",
		"DJI_0001_D.THM": "thumb",
		"PP-101.db":      "camera-db",
		"desktop.ini":    "ini",
		"real.mp4":       "video",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	waitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return seen["real.mp4"]
	})

	mu.Lock()
	defer mu.Unlock()
	for _, skipped := range []string{"DJI_0001_D.SCR", "DJI_0001_D.THM", "PP-101.db", "desktop.ini"} {
		if seen[skipped] {
			t.Fatalf("watcher reported housekeeping file %s: %+v", skipped, seen)
		}
	}
}
