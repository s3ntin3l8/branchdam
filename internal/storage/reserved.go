package storage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// trashDirName is the soft-delete buffer branchDAM keeps at a location's root
// (internal/pipeline's trashPathFor).
const trashDirName = ".trash"

// ErrReservedPath is returned for a path inside a location that branchDAM
// keeps for itself: anything in a .trash directory, or a *.part staging file.
// Such a file is never a media asset (the indexer skips both), so no node may
// name it and no download route may serve it. Use errors.As to detect it.
type ErrReservedPath struct {
	Path     string
	Location string
}

func (e *ErrReservedPath) Error() string {
	return fmt.Sprintf("storage: %q is reserved for the server's own use in location %q", e.Path, e.Location)
}

// HasTrashSegment reports whether any segment of the location-relative path
// rel is the trash directory. The match ignores case because a location may
// sit on a case-insensitive filesystem.
func HasTrashSegment(rel string) bool {
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		if strings.EqualFold(seg, trashDirName) {
			return true
		}
	}
	return false
}

func isPartName(path string) bool {
	return strings.HasSuffix(strings.ToLower(filepath.Base(path)), ".part")
}

// ResolveUntrusted is Resolve for a path the server did not produce itself (an
// agent payload). It returns the location and the one spelling of path to look
// up and store: cleaned, so "a/./b", "a//b" and "a/x/../b" all name the same
// node as "a/b". A path that leaves every location fails as in Resolve, and a
// reserved one fails with *ErrReservedPath, whether it is spelled out or
// reached through a symlink.
//
// The returned path is only cleaned, not symlink-resolved: the scanner records
// paths under the configured root as the operator spelled it, and the two must
// match. Virtual locations have no trash or staging files, so only the
// cleaning applies to them.
func (g *Guard) ResolveUntrusted(path string) (Location, string, error) {
	if strings.ContainsRune(path, 0) {
		return Location{}, "", fmt.Errorf("storage: resolve %q: path contains a NUL byte", path)
	}
	clean := filepath.Clean(path)
	loc, canon, err := g.resolveCanonical(clean)
	if err != nil {
		return Location{}, "", err
	}
	if !loc.IsVirtual && g.isReserved(loc, clean, canon) {
		return Location{}, "", &ErrReservedPath{Path: path, Location: loc.Name}
	}
	return loc, clean, nil
}

// IsReserved reports whether path names a reserved file (see ErrReservedPath).
// A path that does not resolve is not reported as reserved; opening it through
// the Guard fails on its own.
func (g *Guard) IsReserved(path string) bool {
	var reserved *ErrReservedPath
	_, _, err := g.ResolveUntrusted(path)
	return errors.As(err, &reserved)
}

// OpenMedia is OpenRead for a node's recorded path when the bytes, or anything
// derived from them, are shown to a client. It refuses a reserved path with
// *ErrReservedPath, so a row recorded before agent paths were checked cannot
// expose a trashed or half-uploaded file.
func (g *Guard) OpenMedia(path string) (*os.File, error) {
	var reserved *ErrReservedPath
	if _, _, err := g.ResolveUntrusted(path); errors.As(err, &reserved) {
		return nil, reserved
	}
	return g.OpenRead(path)
}

// isReserved checks both spellings of a path in loc: canon (symlink-free)
// catches a link that leads into the trash, clean catches a trash directory
// that is itself a link to somewhere else.
func (g *Guard) isReserved(loc Location, clean, canon string) bool {
	if isPartName(clean) || isPartName(canon) {
		return true
	}
	if HasTrashSegment(strings.TrimPrefix(canon, loc.RootPath)) {
		return true
	}
	// clean may spell the root through a symlink, so it cannot be compared
	// with RootPath directly. A trash segment counts only when its parent is
	// inside a location (any of them: the link may lead into another one); one
	// above every root is the operator's own choice.
	for dir := clean; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if !strings.EqualFold(filepath.Base(dir), trashDirName) {
			continue
		}
		parent, err := canonicalize(filepath.Dir(dir))
		if err != nil {
			return true
		}
		for _, l := range g.Locations() {
			if !l.IsVirtual && (parent == l.RootPath || strings.HasPrefix(parent, l.RootPath+string(filepath.Separator))) {
				return true
			}
		}
	}
	return false
}
