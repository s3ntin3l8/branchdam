package publish

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
)

// The states and methods of a published_copies row.
const (
	StatePending   = "PENDING"
	StatePublished = "PUBLISHED"
	StateRemoving  = "REMOVING"
	StateRemoved   = "REMOVED"
	StateConflict  = "CONFLICT"
	StateFailed    = "FAILED"

	methodLink = "LINK"
	methodCopy = "COPY"
	// MethodPreview is a JPEG made from a RAW's embedded preview.
	MethodPreview = "PREVIEW"
)

const (
	retryBase = time.Minute
	retryMax  = 6 * time.Hour
)

// errInterrupted stops a pass where a crash would (tests only).
var errInterrupted = errors.New("publish: interrupted")

const (
	msgForeign       = "a file that publishing did not write is at this path"
	msgChanged       = "the file changed after it was published"
	msgSourceMissing = "the source file is missing; keeping this copy, which may be the only one"
)

// fileID is what identifies the content written at a path.
type fileID struct {
	hash  string
	size  int64
	mtime int64
}

// apply makes one file's copy match the decision.
func (w *Worker) apply(ctx context.Context, nodeID int64, publish bool) error {
	row, err := w.db.Reader.GetPublishedCopyBySource(ctx, nodeID)
	found := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("get published copy: %w", err)
	}
	if !found && !publish {
		return nil
	}
	// The file is no longer waiting to be replaced. After a removal the note
	// stays until the file is published again.
	if found && (publish || row.State == StatePublished) && (row.HandoverNote != "" || row.HandoverDone != "") {
		if err := w.setHandover(ctx, &row, "", "", "", 0, 0); err != nil {
			return err
		}
	}
	if !found {
		// A file that waits to be removed after a move to the archive is
		// published from the archive, never from where it is.
		moved, err := w.pendingMoveSource(ctx, nodeID)
		if err != nil || moved {
			return err
		}
	}
	node, err := w.db.Reader.GetMediaNodeByID(ctx, nodeID)
	if err != nil {
		return fmt.Errorf("get node %d: %w", nodeID, err)
	}
	if !publish {
		return w.unpublish(ctx, row, node)
	}
	if mediatype.IsRaw(node.FileExt) {
		return w.publishPreview(ctx, row, found, node)
	}
	if !found {
		return w.publishNew(ctx, node)
	}
	return w.publishExisting(ctx, row, node)
}

// publishNew renders and reserves the path of a first publish.
func (w *Worker) publishNew(ctx context.Context, node sqlcgen.MediaNode) error {
	path, err := w.freePath(ctx, node, node.FileName)
	if err != nil {
		return err
	}
	src, srcErr := w.readSource(node)
	params := sqlcgen.ReservePublishedCopyParams{
		SourceNodeID: node.ID, Path: path, Method: methodLink, State: StatePending,
		SourceHash: src.hash, SizeBytes: src.size, MtimeUnix: src.mtime,
	}
	if srcErr != nil {
		params.State, params.Error = StateFailed, srcErr.Error()
		params.RetryCount, params.NextRetryUnix = 1, nextRetry(1)
	}
	var row sqlcgen.PublishedCopy
	if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		row, err = q.ReservePublishedCopy(ctx, params)
		return err
	}); err != nil {
		return fmt.Errorf("reserve %s: %w", path, err)
	}
	if srcErr != nil {
		w.log.Warn("publish: cannot read source", "nodeID", node.ID, "err", srcErr)
		return nil
	}
	if err := w.interrupted("reserved"); err != nil {
		return err
	}
	return w.place(ctx, row, node, src)
}

// publishExisting brings a stored path up to date: it finishes an interrupted
// step, replaces a stale copy, or writes a removed one again.
func (w *Worker) publishExisting(ctx context.Context, row sqlcgen.PublishedCopy, node sqlcgen.MediaNode) error {
	if err := w.removePart(row); err != nil {
		return w.fail(ctx, row, err)
	}
	info, err := lstatFile(row.Path)
	if err != nil {
		return w.fail(ctx, row, err)
	}
	if info == nil {
		return w.replace(ctx, row, node)
	}
	if foreign(row) {
		return w.foreignConflict(ctx, row)
	}
	// An adopted export stays exactly as it is, even where the archive file
	// was rewritten since: it is refreshed once the rules apply to it.
	if row.Adopted == 1 && row.State == StatePublished {
		return w.clearError(ctx, row)
	}
	srcInfo, err := lstatFile(node.FilePath)
	if err != nil {
		return w.fail(ctx, row, err)
	}
	if srcInfo == nil {
		// Keep what is there; the source may come back.
		return w.fail(ctx, row, fmt.Errorf("source %s: %w", node.FilePath, fs.ErrNotExist))
	}

	if os.SameFile(info, srcInfo) {
		// A hardlink always holds the source's bytes.
		if row.State == StatePublished && sameStat(info, row) {
			return w.clearError(ctx, row)
		}
		src, err := w.readSource(node)
		if err != nil {
			return w.fail(ctx, row, err)
		}
		return w.commit(ctx, row, node, methodLink, src)
	}

	ours, err := w.matchesRecord(row, info)
	if err != nil {
		return w.fail(ctx, row, err)
	}
	if !ours {
		if row.State == StatePending {
			return w.foreignConflict(ctx, row)
		}
		return w.conflict(ctx, row, msgChanged)
	}
	if row.Method == methodCopy || row.State == StatePending {
		// In full: a sampled hash misses a rewrite that keeps size and mtime.
		hash, err := w.fullHash(node.FilePath)
		if err != nil {
			return w.fail(ctx, row, err)
		}
		if hash == row.SourceHash {
			if row.State == StatePublished {
				return w.clearError(ctx, row)
			}
			// A finished copy whose commit did not happen.
			return w.commit(ctx, row, node, methodCopy, fileID{hash: row.SourceHash, size: row.SizeBytes, mtime: row.MtimeUnix})
		}
	}
	// Stale: the source was rewritten since. Remove and write again.
	removed, err := w.remove(ctx, row, node)
	if err != nil || !removed {
		return err
	}
	row.State, row.Error, row.RetryCount = StateRemoved, "", 0
	return w.replace(ctx, row, node)
}

// clearError drops the error of an earlier attempt from a copy that is fine.
func (w *Worker) clearError(ctx context.Context, row sqlcgen.PublishedCopy) error {
	if row.Error == "" {
		return nil
	}
	return w.setState(ctx, row.ID, row.State, "", 0, 0)
}

// replace writes the file of an existing row at its stored path.
func (w *Worker) replace(ctx context.Context, row sqlcgen.PublishedCopy, node sqlcgen.MediaNode) error {
	src, err := w.readSource(node)
	if err != nil {
		return w.fail(ctx, row, err)
	}
	if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.SetPublishedCopyPending(ctx, sqlcgen.SetPublishedCopyPendingParams{
			ID: row.ID, SourceHash: src.hash, SizeBytes: src.size, MtimeUnix: src.mtime,
		})
	}); err != nil {
		return fmt.Errorf("reserve %s: %w", row.Path, err)
	}
	row.State, row.SourceHash, row.SizeBytes, row.MtimeUnix = StatePending, src.hash, src.size, src.mtime
	if err := w.interrupted("reserved"); err != nil {
		return err
	}
	return w.place(ctx, row, node, src)
}

func (w *Worker) unpublish(ctx context.Context, row sqlcgen.PublishedCopy, node sqlcgen.MediaNode) error {
	if row.State == StateRemoved {
		return w.clearError(ctx, row)
	}
	if err := w.removePart(row); err != nil {
		return w.fail(ctx, row, err)
	}
	_, err := w.remove(ctx, row, node)
	return err
}

// remove deletes the copy of row if it is still what was written, and reports
// whether the path is now free. A file that is anything else stays, as a
// CONFLICT.
func (w *Worker) remove(ctx context.Context, row sqlcgen.PublishedCopy, node sqlcgen.MediaNode) (bool, error) {
	info, err := lstatFile(row.Path)
	if err != nil {
		return false, w.fail(ctx, row, err)
	}
	if info == nil {
		return true, w.finishRemoval(ctx, row)
	}
	if foreign(row) {
		return false, w.foreignConflict(ctx, row)
	}
	srcInfo, err := lstatFile(node.FilePath)
	if err != nil {
		return false, w.fail(ctx, row, err)
	}
	// A trashed source was moved or given up on purpose. Any other missing
	// source may leave a hardlink as the last copy of the bytes.
	if srcInfo == nil && node.LifecycleState != "TRASHED" {
		return false, w.conflict(ctx, row, msgSourceMissing)
	}
	ours := srcInfo != nil && os.SameFile(info, srcInfo)
	if !ours {
		if ours, err = w.matchesRecord(row, info); err != nil {
			return false, w.fail(ctx, row, err)
		}
	}
	if !ours || row.Path == node.FilePath {
		if row.State == StatePending {
			return false, w.foreignConflict(ctx, row)
		}
		return false, w.conflict(ctx, row, msgChanged)
	}
	if err := w.checkExportPath(row.Path); err != nil {
		return false, w.fail(ctx, row, err)
	}
	if err := w.setState(ctx, row.ID, StateRemoving, "", row.RetryCount, 0); err != nil {
		return false, err
	}
	if err := w.interrupted("removing"); err != nil {
		return false, err
	}
	if err := w.guard.Remove(row.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		row.State = StateRemoving
		return false, w.fail(ctx, row, err)
	}
	w.changed = true
	if err := w.interrupted("removed"); err != nil {
		return false, err
	}
	return true, w.finishRemoval(ctx, row)
}

// finishRemoval records that nothing is at the path and archives the copy's
// node. A node a person trashed stays trashed.
func (w *Worker) finishRemoval(ctx context.Context, row sqlcgen.PublishedCopy) error {
	err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var ids []int64
		if row.CopyNodeID.Valid {
			ids = append(ids, row.CopyNodeID.Int64)
		}
		// A scan may have recorded the file before the commit did.
		live, err := q.GetLiveNodeByPath(ctx, row.Path)
		if err == nil {
			ids = append(ids, live.ID)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("get live node: %w", err)
		}
		for _, id := range slices.Compact(ids) {
			copyNode, err := q.GetMediaNodeByID(ctx, id)
			if err != nil {
				return fmt.Errorf("get copy node: %w", err)
			}
			if copyNode.LifecycleState != "TRASHED" && copyNode.LifecycleState != "ARCHIVED" {
				if err := q.ArchiveMediaNode(ctx, copyNode.ID); err != nil {
					return fmt.Errorf("archive copy node: %w", err)
				}
			}
			if err := q.DeleteRemoteSyncStateForNode(ctx, copyNode.ID); err != nil {
				return fmt.Errorf("delete remote sync state: %w", err)
			}
		}
		return q.SetPublishedCopyState(ctx, sqlcgen.SetPublishedCopyStateParams{ID: row.ID, State: StateRemoved})
	})
	if err != nil {
		return fmt.Errorf("finish removal of %s: %w", row.Path, err)
	}
	return nil
}

func (w *Worker) interrupted(name string) error {
	if err := w.step(name); err != nil {
		return fmt.Errorf("%w after %s: %w", errInterrupted, name, err)
	}
	return nil
}

func (w *Worker) setState(ctx context.Context, id int64, state, msg string, retries, next int64) error {
	return w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.SetPublishedCopyState(ctx, sqlcgen.SetPublishedCopyStateParams{
			ID: id, State: state, Error: msg, RetryCount: retries, NextRetryUnix: next,
		})
	})
}

// foreign reports whether a file at the row's path cannot be the copy:
// nothing is there after a removal, or one was already found to be another's.
func foreign(row sqlcgen.PublishedCopy) bool {
	return row.State == StateRemoved || (row.State == StateConflict && row.SourceHash == "")
}

func (w *Worker) foreignConflict(ctx context.Context, row sqlcgen.PublishedCopy) error {
	if row.State == StateConflict && row.SourceHash == "" {
		return nil
	}
	w.log.Warn("publish: conflict, leaving the file alone", "path", row.Path, "reason", msgForeign)
	w.changed = true
	return w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.SetPublishedCopyForeign(ctx, sqlcgen.SetPublishedCopyForeignParams{ID: row.ID, Error: msgForeign})
	})
}

// conflict leaves the file alone and shows why.
func (w *Worker) conflict(ctx context.Context, row sqlcgen.PublishedCopy, msg string) error {
	if row.State == StateConflict && row.Error == msg {
		return nil
	}
	w.log.Warn("publish: conflict, leaving the file alone", "path", row.Path, "reason", msg)
	w.changed = true
	return w.setState(ctx, row.ID, StateConflict, msg, 0, 0)
}

// fail records an error on row, to be retried with backoff. A published,
// conflicting or removed row keeps its state, so what is known about the path
// stays.
func (w *Worker) fail(ctx context.Context, row sqlcgen.PublishedCopy, cause error) error {
	w.log.Warn("publish: copy failed", "path", row.Path, "err", cause)
	retries := row.RetryCount + 1
	state := StateFailed
	if row.State == StatePublished || row.State == StateConflict || row.State == StateRemoved {
		state = row.State
	}
	return w.setState(ctx, row.ID, state, cause.Error(), retries, nextRetry(retries))
}

func nextRetry(retries int64) int64 {
	delay := retryMax
	if retries < 10 {
		delay = min(retryBase<<(retries-1), retryMax)
	}
	return clock.Now().Add(delay).Unix()
}

// commit records a file that is in place: the row becomes PUBLISHED, and the
// copy's node and FINAL_EXPORT edge are created or re-activated.
func (w *Worker) commit(ctx context.Context, row sqlcgen.PublishedCopy, node sqlcgen.MediaNode, method string, src fileID) error {
	info, err := lstatFile(row.Path)
	if err == nil && info == nil {
		err = fs.ErrNotExist
	}
	if err != nil {
		return w.fail(ctx, row, err)
	}
	fast, err := w.fastHash(row.Path)
	if err != nil {
		return w.fail(ctx, row, err)
	}
	// Resolved here: no filesystem call runs inside the transaction.
	loc, err := w.guard.Resolve(row.Path)
	if err != nil {
		return w.fail(ctx, row, err)
	}
	if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		copyID, err := w.copyNodeTx(ctx, q, row, node, loc.ID, info, fast)
		if err != nil {
			return err
		}
		if err := linkCopyTx(ctx, q, node.ID, copyID); err != nil {
			return err
		}
		return q.SetPublishedCopyPublished(ctx, sqlcgen.SetPublishedCopyPublishedParams{
			ID: row.ID, Method: method, CopyNodeID: sql.NullInt64{Int64: copyID, Valid: true},
			SourceHash: src.hash, SizeBytes: src.size, MtimeUnix: src.mtime,
		})
	}); err != nil {
		return fmt.Errorf("record published copy %s: %w", row.Path, err)
	}
	w.changed = true
	return nil
}
