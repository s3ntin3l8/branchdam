package pipeline

import "sync"

// inPlaceRewrites records the paths the server is rewriting in place, so
// Commit can tell the server's own change from a new version of the file.
//
// A Result hashed while such a rewrite was running, or before one that has
// since finished, may describe either side of it. Committing it would compare
// the wrong fast_hash with the node's and version-collide the node, leaving
// its parent edges on the archived row. Such a Result is stale: commitOne
// only marks the node as seen.
//
// A claim on the scan's Deduper could not do this: the claim is released when
// the Result is delivered, before the batch that holds it is committed.
//
// The mutex is a leaf: nothing is called and no other lock is taken while it
// is held, so commitOne may ask from inside the writer transaction.
type rewriteTracker struct {
	mu    sync.Mutex
	seq   uint64
	paths map[string]*rewriteState
}

type rewriteState struct {
	active int
	// lastEnd is the seq at which the latest finished rewrite ended. The
	// entry stays for the life of the process, because a Result hashed before
	// that rewrite may still be waiting in a batch.
	lastEnd uint64
}

// seq starts at 1 so that 0 means "no mark".
var inPlaceRewrites = &rewriteTracker{seq: 1, paths: make(map[string]*rewriteState)}

// begin registers a rewrite of path. The returned func ends it; call it after
// the node's refresh, so no Commit sees the new bytes against the old row. If
// the write or the refresh fails the row may still describe the old bytes, and
// a file read afterwards is committed as any other change is.
func (t *rewriteTracker) begin(path string) (end func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.paths[path]
	if state == nil {
		state = &rewriteState{}
		t.paths[path] = state
	}
	state.active++
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		state.active--
		t.seq++
		state.lastEnd = t.seq
	}
}

// mark is taken before a file is read, and handed to overlaps with whatever
// was read.
func (t *rewriteTracker) mark() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.seq
}

// overlaps reports whether a read of path taken at mark may be stale: a
// rewrite is running, or one finished since. A zero mark (a Result that was
// not read by the hash stage) only sees running rewrites.
func (t *rewriteTracker) overlaps(path string, mark uint64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.paths[path]
	if state == nil {
		return false
	}
	return state.active > 0 || (mark != 0 && state.lastEnd > mark)
}
