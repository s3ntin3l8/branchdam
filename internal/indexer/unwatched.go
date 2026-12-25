package indexer

import (
	"path/filepath"
	"strings"
)

// unwatchedSet is the set of directories that could not be watched. It also
// counts, per ancestor, the members below it, so forgetUnder -- run on the
// event loop for every removed or renamed path, files included -- only scans
// the set when there is something beneath that path to drop.
type unwatchedSet struct {
	paths map[string]struct{}
	below map[string]int
}

func newUnwatchedSet() *unwatchedSet {
	return &unwatchedSet{paths: make(map[string]struct{}), below: make(map[string]int)}
}

func (s *unwatchedSet) len() int { return len(s.paths) }

func (s *unwatchedSet) add(path string) {
	if _, ok := s.paths[path]; ok {
		return
	}
	s.paths[path] = struct{}{}
	s.count(path, 1)
}

func (s *unwatchedSet) remove(path string) {
	if _, ok := s.paths[path]; !ok {
		return
	}
	delete(s.paths, path)
	s.count(path, -1)
}

// count adds delta to every ancestor of path.
func (s *unwatchedSet) count(path string, delta int) {
	for dir := filepath.Dir(path); dir != path; path, dir = dir, filepath.Dir(dir) {
		if s.below[dir] += delta; s.below[dir] == 0 {
			delete(s.below, dir)
		}
	}
}

// forgetUnder drops dir and everything beneath it.
func (s *unwatchedSet) forgetUnder(dir string) {
	s.remove(dir)
	if s.below[dir] == 0 {
		return
	}
	prefix := dir + string(filepath.Separator)
	for path := range s.paths {
		if strings.HasPrefix(path, prefix) {
			s.remove(path)
		}
	}
}
