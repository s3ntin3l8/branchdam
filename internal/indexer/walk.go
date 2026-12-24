// Package indexer discovers files: a full directory walk for initial scans,
// and an fsnotify watch for ongoing changes. Both do Lstat-level work only
// -- they never open a file -- so a full-disk walk completes in seconds
// regardless of file count. Hashing and metadata extraction are the
// caller's job, dispatched onto a bounded internal/workers.Pool (PR 6), not
// this package's.
package indexer

import (
	"context"
	"io/fs"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/mediatype"
)

// isPartFile reports whether name is a staging file (*.part, case-insensitive)
// that must never be indexed as a media asset.
func isPartFile(name string) bool {
	return strings.HasSuffix(strings.ToLower(name), ".part")
}

// Record is a shallow filesystem observation -- no bytes read, no hash
// computed.
type Record struct {
	Path      string
	Size      int64
	ModTime   time.Time
	IsDir     bool
	IsSymlink bool
}

// Walk performs a full directory walk rooted at root, calling onFile for
// every entry (files and symlinks; directories are traversed but not
// reported). Uses fs.WalkDir, which stats each entry from the directory
// read itself rather than a fresh syscall per file, and does not follow
// symlinks -- a symlink is reported via onFile with IsSymlink set, never
// traversed into, so the walk itself can never be misdirected. Whether to
// follow it (and what storage.Guard makes of the target) is the caller's
// decision.
//
// An unreadable path below root is skipped, not returned as an error. Every
// skip is reported to onSkip (which may be nil): isDir true means the whole
// subtree under path went unobserved, so the caller must not read the absence
// of anything under it as a deletion.
//
// Walk returns as soon as ctx is cancelled or the walk completes; it never
// blocks on onFile doing slow work -- callers must not hash inline here,
// only enqueue onto a workers.Pool.
func Walk(ctx context.Context, root string, onFile func(Record) error, onSkip func(path string, isDir bool, err error)) error {
	if onSkip == nil {
		onSkip = func(string, bool, error) {}
	}
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// A problem with the root itself (missing, unreadable) is the
			// caller's to know about. Anywhere below it, one unreadable
			// directory or entry (lost+found, a root-owned @eaDir, a flaky
			// NAS folder) must not abort the whole walk -- doing so failed
			// the scan every time and skipped the MISSING sweep. Skip it,
			// say so, and keep going.
			if path == root {
				return err
			}
			slog.Warn("indexer: skipping unreadable path", "path", path, "err", err)
			isDir := d != nil && d.IsDir()
			onSkip(path, isDir, err)
			if isDir {
				return filepath.SkipDir
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		isSymlink := d.Type()&fs.ModeSymlink != 0
		if d.IsDir() {
			if path != root && (d.Name() == ".trash" || d.Name()[0] == '.') {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name()[0] == '.' || isPartFile(d.Name()) || mediatype.IsHousekeepingFile(d.Name()) {
			return nil
		}

		info, err := d.Info()
		if err != nil {
			// Vanished between the directory read and the stat (or
			// unreadable): not worth failing the walk over.
			slog.Warn("indexer: skipping entry that could not be stat'ed", "path", path, "err", err)
			onSkip(path, false, err)
			return nil
		}
		return onFile(Record{
			Path:      path,
			Size:      info.Size(),
			ModTime:   info.ModTime(),
			IsDir:     false,
			IsSymlink: isSymlink,
		})
	})
}
