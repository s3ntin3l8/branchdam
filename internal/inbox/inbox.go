// Package inbox takes in finished exports from the one storage location marked
// inbox: true (docs/curation.md 5.1). Poller notices files there, waits until
// they stop changing and records one inbox_items row per file. A file whose
// content the archive provably holds is filed against that node and removed;
// every other ready file is held for a person.
//
// The folder is polled, never watched: file events are unreliable on network
// mounts. Listing uses Lstat only, reads go through storage.Guard.OpenRead and
// the one write, removing a filed file, through storage.Guard.Remove. No
// filesystem call runs inside a database transaction.
package inbox

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// States of an inbox_items row.
const (
	StateWaiting   = "WAITING"
	StateHeld      = "HELD"
	StateFiled     = "FILED"
	StateDismissed = "DISMISSED"
	StateFailed    = "FAILED"
)

// Reasons recorded with a state.
const (
	// ReasonNoMatch: held, nothing in the archive has these bytes.
	ReasonNoMatch = "no_match"
	// ReasonDuplicateUnverified: held, a node records these bytes but its
	// file did not prove it, so the inbox copy is kept.
	ReasonDuplicateUnverified = "duplicate_unverified"
	// ReasonDuplicate: filed, the archive already holds these bytes.
	ReasonDuplicate = "duplicate"
	// ReasonReadError: failed, the file could not be read.
	ReasonReadError = "read_error"
	// ReasonRemoveFailed: failed, the file is archived but still in the inbox.
	ReasonRemoveFailed = "remove_failed"
)

// Location returns the inbox the guard currently knows, if any. A location
// whose root could not be resolved at startup is not in the guard, and one
// removed from config or disabled in the settings is not marked as the inbox.
func Location(guard *storage.Guard) (storage.Location, bool) {
	if guard == nil {
		return storage.Location{}, false
	}
	for _, l := range guard.Locations() {
		if l.Inbox && !l.IsVirtual {
			return l, true
		}
	}
	return storage.Location{}, false
}

// CheckRoots refuses an inbox that shares a directory tree with another
// location once symlinks are resolved. config's own check sees only the paths
// as written.
func CheckRoots(guard *storage.Guard) error {
	box, ok := Location(guard)
	if !ok {
		return nil
	}
	boxInfo, err := os.Stat(box.RootPath)
	if err != nil {
		return nil //nolint:nilerr // unreachable: nothing will be polled or removed
	}
	for _, l := range guard.Locations() {
		if l.ID == box.ID && l.RootPath == box.RootPath {
			continue
		}
		info, err := os.Stat(l.RootPath)
		same := err == nil && os.SameFile(info, boxInfo)
		if same || contains(l.RootPath, box.RootPath) || contains(box.RootPath, l.RootPath) {
			return fmt.Errorf("storage location %q: the inbox rootPath %q must not overlap storage location %q (%q)",
				box.Name, box.RootPath, l.Name, l.RootPath)
		}
	}
	return nil
}

func contains(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

// SkipName reports whether a file is hidden or still carries a temporary name.
// The poller never takes such a file.
func SkipName(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "~") || strings.HasSuffix(name, "~") ||
		strings.HasSuffix(lower, ".tmp") || strings.HasSuffix(lower, ".part")
}
