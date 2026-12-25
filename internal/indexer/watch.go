package indexer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/s3ntin3l8/branchdam/internal/mediatype"
)

// WatchFunc is the signature of Watch. Naming it lets a caller substitute
// its own implementation -- the pipeline's watcher supervisor does exactly
// that in tests, to simulate a watcher that dies or reports an overflow.
type WatchFunc func(ctx context.Context, root string, debounce time.Duration, log *slog.Logger,
	onEvent func(Record) error, onRemove func(path string) error, onOverflow func(error), onReady func(unwatched int), onUnwatched func(n int)) error

// Watch watches root and all its subdirectories for changes, calling
// onEvent for each path once activity on it has been quiet for debounce --
// so a burst of writes to the same file (e.g. an export tool flushing in
// chunks) produces one callback, not one per write. New subdirectories are
// watched automatically as they're created; fsnotify has no native
// recursive-watch API, so this package adds one path per directory itself.
//
// Watch blocks until ctx is cancelled or an unrecoverable error occurs.
// Lstat only, same as Walk -- onEvent's Record never implies the file has
// been opened. onRemove fires for a path that has genuinely disappeared
// (os.Lstat returns fs.ErrNotExist) after the debounce window; it may be nil.
//
// onOverflow, when non-nil, is called with fsnotify.ErrEventOverflow when
// the kernel's inotify queue overflowed: the kernel dropped events
// because this process was not draining fsnotify's channel fast enough,
// so the watcher has lost track of what changed on disk and the caller
// has to reconcile it (the pipeline answers with a differential sweep).
//
// onReady, when non-nil, is called once every directory under root has had
// its watch attempted, with the number that could not be watched (typically
// the inotify watch limit; those report no changes until a scan), before the first event is handled: from that moment on every
// change is reported, so a caller reconciling what happened before the
// watch existed (the pipeline's restart heal) has to start after it.
// Watch returns an error only before onReady -- once the watches are
// installed, it ends only with ctx's error or a closed fsnotify channel.
//
// onUnwatched, when non-nil, is called after onReady when that number
// changes: positive for directories created later that could not be watched,
// negative when unwatched ones are removed or renamed away.
func Watch(ctx context.Context, root string, debounce time.Duration, log *slog.Logger,
	onEvent func(Record) error, onRemove func(path string) error, onOverflow func(error), onReady func(unwatched int), onUnwatched func(n int)) error {
	return watch(ctx, root, debounce, log, onEvent, onRemove, onOverflow, onReady, onUnwatched,
		func(w *fsnotify.Watcher) addFunc { return w.Add })
}

// addFunc adds one directory to a watcher.
type addFunc func(path string) error

// watch is Watch with the directory add injectable, so a test can make it
// fail the way the inotify watch limit does.
func watch(ctx context.Context, root string, debounce time.Duration, log *slog.Logger,
	onEvent func(Record) error, onRemove func(path string) error, onOverflow func(error), onReady func(unwatched int), onUnwatched func(n int),
	newAdd func(*fsnotify.Watcher) addFunc) error {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("indexer: create watcher: %w", err)
	}
	defer func() { _ = watcher.Close() }()

	// The directories currently not watched. A set, not a running count, so a
	// renamed or recreated directory is not counted twice. A permission error
	// is not counted: the walk already logs that directory as unreadable, and
	// raising the inotify limit would not help it.
	unwatched := make(map[string]struct{})
	rawAdd := newAdd(watcher)
	add := func(path string) error {
		err := rawAdd(path)
		switch {
		case err == nil:
			delete(unwatched, path)
		case !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrPermission):
			unwatched[path] = struct{}{}
		}
		return err
	}
	// One summary Warn per watch attempt, at the first failure -- during the
	// initial walk or for a directory created later. A library over the
	// inotify limit would otherwise log thousands of lines.
	warned := false
	warnUnwatched := func(n int, firstErr error) {
		if warned || n == 0 {
			return
		}
		warned = true
		if log != nil {
			log.Warn("indexer: could not watch some directories (inotify limit? raise fs.inotify.max_user_watches); run a full scan to cover them",
				"root", root, "unwatched", n, "err", firstErr)
		}
	}

	// The location root itself must be watchable; only failures below it are
	// counted and skipped.
	if err := add(root); err != nil {
		return fmt.Errorf("indexer: watch %q: %w", root, err)
	}
	_, firstErr, err := addRecursive(add, root, log)
	if err != nil {
		return fmt.Errorf("indexer: watch %q: %w", root, err)
	}
	warnUnwatched(len(unwatched), firstErr)
	reported := len(unwatched)
	if onReady != nil {
		onReady(reported)
	}
	// report passes on how the set changed since the last report.
	report := func(firstErr error) {
		n := len(unwatched) - reported
		if n == 0 {
			return
		}
		reported = len(unwatched)
		warnUnwatched(len(unwatched), firstErr)
		if onUnwatched != nil {
			onUnwatched(n)
		}
	}

	deb := newDebouncer(debounce)
	defer deb.stopAll()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()

		case event, ok := <-watcher.Events:
			if !ok {
				return nil
			}
			if event.Has(fsnotify.Remove) || event.Has(fsnotify.Rename) {
				forgetUnder(unwatched, event.Name)
				report(nil)
			}
			handleEvent(add, root, event, deb, log, onEvent, onRemove, report)

		case werr, ok := <-watcher.Errors:
			if !ok {
				return nil
			}
			// An overflow is not fatal -- fsnotify keeps watching -- but
			// the kernel dropped events, so the watcher has lost track of
			// what changed on disk. Tell the caller so it can reconcile
			// (the pipeline answers with a differential sweep of the
			// location); logWatcherError still records it for the operator.
			if errors.Is(werr, fsnotify.ErrEventOverflow) && onOverflow != nil {
				onOverflow(werr)
			}
			logWatcherError(log, werr)
		}
	}
}

// logWatcherError logs an error from fsnotify's own Errors channel,
// distinguishing a genuine event-queue overflow (the kernel dropped events
// because this process wasn't draining fsnotify's channel fast enough --
// real, silent data loss at the OS level, distinct from any backpressure
// policy this package's own consumer applies) from any other watcher error,
// so an operator can tell "events were dropped" from "nothing happened."
// A full rescan of the affected location is the existing self-healing path
// for whatever an overflow missed -- the same fallback watcher.go's package
// doc already relies on for un-watched directory renames.
func logWatcherError(log *slog.Logger, werr error) {
	if log == nil {
		return
	}
	if errors.Is(werr, fsnotify.ErrEventOverflow) {
		log.Error("indexer: watch queue overflowed, filesystem events were dropped by the kernel -- run a full rescan of this location to catch up", "err", werr)
		return
	}
	log.Warn("indexer: watcher error", "err", werr)
}

// isHiddenBelow reports whether path (which must be root or below it) has a
// hidden or .trash component BELOW root. Components of root itself don't
// count: a library living under /home/u/.local/share/... or /mnt/.snapshots/...
// must not have every event silently dropped.
func isHiddenBelow(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." {
		return false
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == ".trash" || (len(part) > 0 && part[0] == '.') {
			return true
		}
	}
	return false
}

func handleEvent(add addFunc, root string, event fsnotify.Event, deb *debouncer, log *slog.Logger, onEvent func(Record) error, onRemove func(path string) error, report func(firstErr error)) {
	// Skip .trash, hidden paths, *.part staging files, and camera/OS housekeeping files
	if isHiddenBelow(root, event.Name) || isPartFile(filepath.Base(event.Name)) || mediatype.IsHousekeepingFile(filepath.Base(event.Name)) {
		return
	}

	// A newly created directory needs its own watch, and needs it added
	// promptly (not after the debounce delay) or files created inside it
	// in the same burst would be missed entirely. A directory that arrives
	// already populated (moved or copied in) produces no events for the
	// files it carries, so walk it and report them too -- otherwise they
	// stay unindexed until a manual full scan.
	if event.Has(fsnotify.Create) {
		if info, err := os.Lstat(event.Name); err == nil && info.IsDir() {
			// The new directory itself first, so events in it start arriving
			// before the walk below. addRecursive leaves its root to us.
			addErr := add(event.Name)
			_, firstErr, err := addRecursive(add, event.Name, log)
			if err != nil && log != nil {
				log.Warn("indexer: watch new directory", "err", err)
			}
			if addErr != nil && !errors.Is(addErr, fs.ErrNotExist) {
				firstErr = addErr
				if log != nil {
					log.Debug("indexer: could not watch directory", "path", event.Name, "err", addErr)
				}
			}
			report(firstErr)
			_ = filepath.WalkDir(event.Name, func(p string, d fs.DirEntry, werr error) error {
				if werr != nil {
					return nil //nolint:nilerr // best-effort walk; skip unreadable entries
				}
				if d.IsDir() {
					if p != event.Name && isHiddenBelow(root, p) {
						return filepath.SkipDir
					}
					return nil
				}
				if !isHiddenBelow(root, p) && !isPartFile(d.Name()) && !mediatype.IsHousekeepingFile(d.Name()) {
					triggerPath(deb, log, p, onEvent, onRemove)
				}
				return nil
			})
		}
	}

	triggerPath(deb, log, event.Name, onEvent, onRemove)
}

// forgetUnder drops dir and everything beneath it from set.
func forgetUnder(set map[string]struct{}, dir string) {
	prefix := dir + string(filepath.Separator)
	for path := range set {
		if path == dir || strings.HasPrefix(path, prefix) {
			delete(set, path)
		}
	}
}

// triggerPath debounces one path and, once quiet, reports it: onEvent for a
// present file, onRemove for a path that no longer exists.
func triggerPath(deb *debouncer, log *slog.Logger, path string, onEvent func(Record) error, onRemove func(path string) error) {
	deb.trigger(path, func() {
		info, err := os.Lstat(path)
		if err == nil && !info.IsDir() {
			// A debounce only says "no event for a while", not "the writer is
			// done": a multi-GB copy over SMB pauses longer than the debounce
			// and would be hashed half-written, indexing a wrong hash that
			// later archives the node as a spurious version collision. Sample
			// the file again one debounce later; if it moved, re-arm and wait.
			time.Sleep(deb.delay)
			again, aerr := os.Lstat(path)
			if aerr == nil && (again.Size() != info.Size() || !again.ModTime().Equal(info.ModTime())) {
				triggerPath(deb, log, path, onEvent, onRemove)
				return
			}
			info, err = again, aerr
			// A write event that landed during the settle sleep armed a fresh
			// timer for this path; that callback re-samples and reports the
			// final state, so reporting here too would be a duplicate.
			if deb.pending(path) {
				return
			}
		}
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && onRemove != nil {
				if rerr := onRemove(path); rerr != nil && log != nil {
					log.Warn("indexer: onRemove", "path", path, "err", rerr)
				}
			}
			return
		}
		if info.IsDir() {
			return
		}
		if err := onEvent(Record{
			Path:      path,
			Size:      info.Size(),
			ModTime:   info.ModTime(),
			IsDir:     false,
			IsSymlink: info.Mode()&fs.ModeSymlink != 0,
		}); err != nil && log != nil {
			log.Warn("indexer: onEvent", "path", path, "err", err)
		}
	})
}

// addRecursive adds a watch on every subdirectory beneath root; the caller
// adds root itself, since what a failure there means differs between them.
// fs.WalkDir never follows symlinks for recursion (a symlink's DirEntry.
// IsDir() is always false, even when it points at a directory), so a
// symlinked directory is naturally never watched here -- following one is a
// storage.Guard-mediated decision, not this package's.
//
// An error reading root is returned as err. Below it, an unreadable
// subdirectory is logged and skipped, and a failed watch add (e.g. the
// inotify watch limit) is counted in unwatched, with the first such error in
// firstErr (permission errors excepted), so one bad directory can't stop the watcher from starting.
// Directories skipped this way are covered by the next full scan. A
// directory that vanished mid-walk is not counted.
func addRecursive(add addFunc, root string, log *slog.Logger) (unwatched int, firstErr, err error) {
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return err
			}
			if log != nil {
				log.Warn("indexer: not watching unreadable path", "path", path, "err", err)
			}
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.IsDir() || path == root {
			return nil
		}
		if d.Name() == ".trash" || d.Name()[0] == '.' {
			return filepath.SkipDir
		}
		if addErr := add(path); addErr != nil && !errors.Is(addErr, fs.ErrNotExist) && !errors.Is(addErr, fs.ErrPermission) {
			unwatched++
			if firstErr == nil {
				firstErr = addErr
			}
			if log != nil {
				log.Debug("indexer: could not watch directory", "path", path, "err", addErr)
			}
		}
		return nil
	})
	return unwatched, firstErr, err
}

// debouncer coalesces repeated triggers for the same key within delay into
// a single call, fired delay after the last trigger for that key.
type debouncer struct {
	delay time.Duration

	mu     sync.Mutex
	closed bool
	timers map[string]*time.Timer
}

func newDebouncer(delay time.Duration) *debouncer {
	return &debouncer{delay: delay, timers: make(map[string]*time.Timer)}
}

func (d *debouncer) trigger(key string, fn func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	if t, ok := d.timers[key]; ok {
		t.Stop()
	}
	d.timers[key] = time.AfterFunc(d.delay, func() {
		d.mu.Lock()
		if d.closed {
			d.mu.Unlock()
			return
		}
		delete(d.timers, key)
		d.mu.Unlock()
		fn()
	})
}

// pending reports whether a trigger for key is armed and not yet fired.
func (d *debouncer) pending(key string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.timers[key]
	return ok
}

func (d *debouncer) stopAll() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	for k, t := range d.timers {
		t.Stop()
		delete(d.timers, k)
	}
}
