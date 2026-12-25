package indexer

import "testing"

func TestUnwatchedSetForgetUnder(t *testing.T) {
	s := newUnwatchedSet()
	for _, p := range []string{"/r/a", "/r/a/b/c", "/r/a/b/c", "/r/ab", "/r/d"} {
		s.add(p)
	}
	// A file, an unknown path and a path sharing only a name prefix drop nothing.
	s.forgetUnder("/r/file.jpg")
	s.forgetUnder("/r/a/b/cc")
	if s.len() != 4 {
		t.Fatalf("len = %d, want 4", s.len())
	}
	// /r/a goes with its descendant; /r/ab stays.
	s.forgetUnder("/r/a")
	if s.len() != 2 {
		t.Fatalf("len after /r/a = %d, want 2", s.len())
	}
	s.forgetUnder("/r")
	if s.len() != 0 || len(s.below) != 0 {
		t.Errorf("after /r: len = %d, below = %v, want both empty", s.len(), s.below)
	}
}
