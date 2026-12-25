package pipeline

import (
	"context"
	"io/fs"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// DefaultStalePartMaxAge is the age threshold after which leftover upload
// staging files (*.part) are removed on server startup.
const DefaultStalePartMaxAge = 24 * time.Hour

// CleanupStalePartFiles walks every writable physical storage location in
// guard and removes regular *.part files whose mtime is older than maxAge
// (defaulting to DefaultStalePartMaxAge when <= 0). All removals route through
// guard.Remove. In the inbox only the server's own ".upload-*.part" files in the
// root are removed: other programs export their ".part" files there. Returns the
// number of removed files.
func CleanupStalePartFiles(ctx context.Context, guard *storage.Guard, maxAge time.Duration, log *slog.Logger) int {
	if guard == nil {
		return 0
	}
	if maxAge <= 0 {
		maxAge = DefaultStalePartMaxAge
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	cutoff := clock.Now().Add(-maxAge)
	removed := 0

	for _, loc := range guard.Locations() {
		if loc.IsVirtual || loc.ReadOnly {
			continue
		}
		if ctx.Err() != nil {
			break
		}

		err := filepath.WalkDir(loc.RootPath, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				if path == loc.RootPath {
					return walkErr
				}
				log.Warn("pipeline: skipping unreadable path during .part cleanup", "path", path, "err", walkErr)
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if d.IsDir() {
				if path != loc.RootPath && (loc.Inbox || d.Name() == ".trash" || d.Name()[0] == '.') {
					return filepath.SkipDir
				}
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			if !strings.HasSuffix(strings.ToLower(d.Name()), ".part") {
				return nil
			}
			if loc.Inbox && !strings.HasPrefix(d.Name(), ".upload-") {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil //nolint:nilerr // vanished since the listing; nothing to clean
			}
			if !info.ModTime().Before(cutoff) {
				return nil
			}
			if err := guard.Remove(path); err != nil {
				log.Warn("pipeline: remove stale .part file", "path", path, "err", err)
				return nil
			}
			removed++
			return nil
		})
		if err != nil && ctx.Err() == nil {
			log.Warn("pipeline: walk failed during .part cleanup", "location", loc.Name, "rootPath", loc.RootPath, "err", err)
		}
	}

	if removed > 0 {
		log.Info("pipeline: cleaned up stale .part upload staging files", "count", removed)
	}
	return removed
}
