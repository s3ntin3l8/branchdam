package pipeline

import (
	"context"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// inPlaceRewrites records the paths the server is rewriting in place, so
// Commit can tell the server's own change from a new version of the file.
//
// A Result hashed while such a rewrite was running, or before one that has
// since finished, may describe either side of it. Committing it would compare
// the wrong fast_hash with the node's and version-collide the node, leaving
// its parent edges on the archived row. Such a Result is stale: commitOne
// only marks the node as seen.
//
// A rewrite that reaches the disk but not the row (the refresh failed) leaves
// an unrefreshedWrite behind, and a later Commit of the written file refreshes
// the row in place instead of versioning the node.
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
	// lastFail is the seq at which the latest failed rewrite ended.
	lastFail uint64
	// onFail is run once if the running rewrite fails; see afterFailure.
	onFail func()
	// unrefreshed is inert once the row no longer holds its old values.
	unrefreshed *unrefreshedWrite
}

// unrefreshedWrite is a file the server wrote and could not record.
type unrefreshedWrite struct {
	// The row as it was left, still describing the bytes before the write.
	nodeID   int64
	fastHash string
	size     int64
	mtime    int64
	// The written file, stat'ed as WriteTags returned.
	newSize    int64
	newModTime time.Time
}

// describes reports whether r read the file the server wrote over node's bytes.
// A change by another program moves the size or mtime and does not match.
func (u *unrefreshedWrite) describes(node sqlcgen.MediaNode, r Result) bool {
	if node.ID != u.nodeID || node.FastHash == nil || *node.FastHash != u.fastHash ||
		node.SizeBytes != u.size || node.MtimeUnix != u.mtime {
		return false
	}
	return r.Size == u.newSize && r.ModTime.Equal(u.newModTime)
}

// seq starts at 1 so that 0 means "no mark".
var inPlaceRewrites = &rewriteTracker{seq: 1, paths: make(map[string]*rewriteState)}

// begin registers a rewrite of path. The returned func ends it; call it after
// the node's refresh, so no Commit sees the new bytes against the old row, and
// say whether either of them failed.
func (t *rewriteTracker) begin(path string) (end func(failed bool)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.paths[path]
	if state == nil {
		state = &rewriteState{}
		t.paths[path] = state
	}
	state.active++
	return func(failed bool) {
		t.mu.Lock()
		state.active--
		t.seq++
		state.lastEnd = t.seq
		var run func()
		if failed {
			state.lastFail = t.seq
			run = state.onFail
		}
		state.onFail = nil
		t.mu.Unlock()
		if run != nil {
			run()
		}
	}
}

// afterFailure runs fn if a rewrite of path fails: at once when one has failed
// since mark, later when one is still running. It is how a read that Commit
// discarded for overlapping a rewrite gets taken again. fn runs without the
// mutex held.
func (t *rewriteTracker) afterFailure(path string, mark uint64, fn func()) {
	t.mu.Lock()
	state := t.paths[path]
	run := state != nil && state.lastFail > mark
	if state != nil && !run && state.active > 0 {
		state.onFail = fn
	}
	t.mu.Unlock()
	if run {
		fn()
	}
}

func (t *rewriteTracker) setUnrefreshed(path string, u *unrefreshedWrite) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if state := t.paths[path]; state != nil {
		state.unrefreshed = u
	}
}

func (t *rewriteTracker) unrefreshed(path string) *unrefreshedWrite {
	t.mu.Lock()
	defer t.mu.Unlock()
	if state := t.paths[path]; state != nil {
		return state.unrefreshed
	}
	return nil
}

// clearUnrefreshed forgets u once the row is refreshed, unless a later rewrite
// has replaced it.
func (t *rewriteTracker) clearUnrefreshed(path string, u *unrefreshedWrite) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if state := t.paths[path]; state != nil && state.unrefreshed == u {
		state.unrefreshed = nil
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

// noteUnrefreshedWrite records that child's file was written and its row was
// not refreshed. Call it while the rewrite is still registered. written is the
// file's stat from as WriteTags returned: a later one could describe another
// program's change. Without it nothing is recorded.
func noteUnrefreshedWrite(ctx context.Context, deps InheritDeps, child sqlcgen.MediaNode, written os.FileInfo) {
	if written == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), InheritWriteTimeout)
	defer cancel()
	// child was loaded before the node lock, so its row may have moved on.
	if current, err := deps.DB.Reader.GetMediaNodeByID(ctx, child.ID); err == nil {
		child = current
	}
	if child.FastHash == nil {
		return
	}
	u := &unrefreshedWrite{nodeID: child.ID, fastHash: *child.FastHash, size: child.SizeBytes, mtime: child.MtimeUnix}
	u.newSize, u.newModTime = written.Size(), written.ModTime()
	inPlaceRewrites.setUnrefreshed(child.FilePath, u)
}

// failedWriteReachedDisk reports whether a WriteTags that returned an error
// replaced the file all the same, as when the timeout kills exiftool after its
// rename. before and after are the file's stats around the write, carried what
// it held before. A file that changed counts only if it gained one of the
// values the write was stamping, so another program's change during a failed
// write is left to version the node, one that kept the file's metadata
// included. A file that changed and cannot be read back counts.
func failedWriteReachedDisk(ctx context.Context, deps InheritDeps, path string, before, after os.FileInfo, carried map[string]string, tags map[string]string) bool {
	if after == nil || (before != nil && os.SameFile(before, after) &&
		before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())) {
		return false
	}
	now, err := readTagValues(ctx, deps, path)
	if err != nil {
		return true
	}
	for tag, value := range tags {
		if carriesTag(now, tag, value) && !carriesTag(carried, tag, value) {
			return true
		}
	}
	return false
}

// readTagValues reads the tags path carries, keyed "Group:Name".
func readTagValues(ctx context.Context, deps InheritDeps, path string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), InheritWriteTimeout)
	defer cancel()
	exif, err := deps.Prober.Exif(ctx, path)
	if err != nil {
		return nil, err
	}
	return exif.Raw, nil
}

// carriesTag reports whether raw holds value under tag's name. The group is
// ignored: exiftool writes XMP-dc:Identifier and reads it back as XMP:Identifier.
func carriesTag(raw map[string]string, tag, value string) bool {
	name := tag[strings.LastIndex(tag, ":")+1:]
	for k, v := range raw {
		if v == value && k[strings.LastIndex(k, ":")+1:] == name {
			return true
		}
	}
	return false
}
