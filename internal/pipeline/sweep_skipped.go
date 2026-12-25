package pipeline

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
)

// skippedPaths is what one walk could not read: directories whose whole
// subtree went unobserved, and single entries that could not be stat'ed.
// Nothing at or under them is evidence of a deletion, so both MISSING sweeps
// leave them alone. Filled from the walk goroutine only.
type skippedPaths struct {
	paths map[string]struct{}
	// dirs and files count what the job's warning reports. A path that
	// vanished mid-walk is excluded from the sweeps but not counted: it is
	// not unreadable.
	dirs, files int
}

func (s *skippedPaths) add(path string, isDir bool, err error) {
	if s.paths == nil {
		s.paths = make(map[string]struct{})
	}
	s.paths[path] = struct{}{}
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case isDir:
		s.dirs++
	default:
		s.files++
	}
}

// covers reports whether path is a skipped path or lies under one. It looks up
// path and each of its ancestors, so its cost does not grow with the number of
// skips (a directory that lists but cannot be stat'ed skips every file in it).
func (s skippedPaths) covers(path string) bool {
	if len(s.paths) == 0 {
		return false
	}
	for {
		if _, ok := s.paths[path]; ok {
			return true
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false
		}
		path = parent
	}
}

// warning is the scan job's note about what could not be read, or "".
func (s skippedPaths) warning() string {
	if s.dirs == 0 && s.files == 0 {
		return ""
	}
	return fmt.Sprintf("unreadable directories: %d, unreadable files: %d -- nothing at or under them was marked MISSING this pass (see the server log for paths)", s.dirs, s.files)
}

// keepSkipped drops copies the walk could not have seen, so markMissing
// leaves them present.
func (unseen duplicateSweep) keepSkipped(s skippedPaths) {
	for path := range unseen {
		if s.covers(path) {
			delete(unseen, path)
		}
	}
}
