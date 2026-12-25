package publish

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
)

// The exports file of a "move to archive" (docs/curation.md 5.4) is removed
// here, and only when the archive holds a verified copy, publishing has put
// that copy into exports, and the file is still the one that was copied. It
// may be the only copy of a finished film: anything unsure keeps it.

// The states of an archive_moves row.
const (
	moveRemoved = "REMOVED"
	moveKept    = "KEPT"
)

const (
	noteMoveChanged = "the file in exports changed after it was copied; it is left there"
	noteMoveAliased = "the file in exports is the same file as its copy; it is left there"
)

func (w *Worker) pendingMoveSource(ctx context.Context, nodeID int64) (bool, error) {
	move, err := w.db.Reader.GetLatestArchiveMove(ctx, nodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && move.State == "PENDING", err
}

// finishMoves removes the exports files whose move is complete. One failure
// is logged and retried on the next pass.
func (w *Worker) finishMoves(ctx context.Context) error {
	moves, err := w.db.Reader.ListPendingArchiveMoves(ctx)
	if err != nil {
		return fmt.Errorf("list archive moves: %w", err)
	}
	for _, m := range moves {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := w.finishMove(ctx, m); err != nil {
			if errors.Is(err, errInterrupted) {
				return err
			}
			w.log.Warn("publish: keeping a moved file in exports", "path", m.Path, "err", err)
		}
	}
	return nil
}

func (w *Worker) finishMove(ctx context.Context, m sqlcgen.ArchiveMove) error {
	node, err := w.currentVersion(ctx, m.ArchiveNodeID)
	if err != nil {
		return err
	}
	if node.LifecycleState != "ACTIVE" && node.LifecycleState != "HIDDEN" {
		return nil
	}
	row, err := w.db.Reader.GetPublishedCopyBySource(ctx, node.ID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.State != StatePublished) {
		return nil
	}
	if err != nil {
		return err
	}

	info, err := lstatFile(m.Path)
	if err != nil {
		return err
	}
	if info == nil {
		// Removed before a crash, or by someone else. An unmounted share
		// has no directory either: wait for it.
		if dir, err := lstatFile(filepath.Dir(m.Path)); err != nil || dir == nil {
			return err
		}
	} else {
		same, err := w.sameAsCopied(m.Path, info, m.SizeBytes, m.MtimeNs, m.FullHash)
		if err != nil {
			return err
		}
		if !same {
			return w.keepMoved(ctx, m, noteMoveChanged)
		}
	}
	// The verified copies: the archive file, and the published one.
	archived, published, err := w.verifyMoveCopies(m, node, row)
	if err != nil {
		return err
	}
	if info != nil {
		if m.Path == row.Path || os.SameFile(info, archived) || os.SameFile(info, published) {
			return w.keepMoved(ctx, m, noteMoveAliased)
		}
		if err := w.removeMoved(m.Path, info); err != nil {
			return err
		}
		if err := w.interrupted("move removed"); err != nil {
			return err
		}
	}
	removedManifest, err := w.removeMovedManifest(m)
	if err != nil {
		w.log.Warn("publish: keeping a moved manifest in exports", "path", m.ManifestPath, "err", err)
	}

	ids := []int64{m.SourceNodeID}
	if removedManifest && m.ManifestNodeID.Valid {
		ids = append(ids, m.ManifestNodeID.Int64)
	}
	w.changed = true
	return w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, id := range ids {
			old, err := q.GetMediaNodeByID(ctx, id)
			if err != nil {
				return err
			}
			// A node a person trashed stays trashed.
			if old.LifecycleState != "TRASHED" && old.LifecycleState != "ARCHIVED" {
				if err := q.ArchiveMediaNode(ctx, id); err != nil {
					return err
				}
			}
			if err := q.DeleteRemoteSyncStateForNode(ctx, id); err != nil {
				return err
			}
		}
		_, err := q.SetArchiveMoveState(ctx, sqlcgen.SetArchiveMoveStateParams{ID: m.ID, State: moveRemoved})
		return err
	})
}

// currentVersion follows a node to the version that replaced it.
func (w *Worker) currentVersion(ctx context.Context, id int64) (sqlcgen.MediaNode, error) {
	seen := map[int64]bool{}
	for {
		seen[id] = true
		node, err := w.db.Reader.GetMediaNodeByID(ctx, id)
		if err != nil || !node.SupersededBy.Valid || seen[node.SupersededBy.Int64] {
			return node, err
		}
		id = node.SupersededBy.Int64
	}
}

// sameAsCopied reports whether the file at path, described by info, still has
// the size, mtime and bytes it had when it was copied.
func (w *Worker) sameAsCopied(path string, info os.FileInfo, size, mtimeNs int64, hash string) (bool, error) {
	if !info.Mode().IsRegular() || info.Size() != size || info.ModTime().UnixNano() != mtimeNs {
		return false, nil
	}
	now, err := w.fullHash(path)
	if err != nil {
		return false, err
	}
	return now == hash, nil
}

// verifyMoveCopies reads both copies in full. The archive file must hold the
// bytes that were filed, or those the server has since recorded for it, and
// the published file the same bytes.
func (w *Worker) verifyMoveCopies(m sqlcgen.ArchiveMove, node sqlcgen.MediaNode, row sqlcgen.PublishedCopy) (archived, published os.FileInfo, err error) {
	loc, err := w.guard.Resolve(node.FilePath)
	if err != nil {
		return nil, nil, err
	}
	if loc.Tier != "TIER3_MASTER_ARCHIVE" {
		return nil, nil, fmt.Errorf("the archive copy %s is no longer in the archive", node.FilePath)
	}
	if err := w.checkExportPath(row.Path); err != nil {
		return nil, nil, err
	}
	read := func(path string) (os.FileInfo, string, error) {
		info, err := lstatFile(path)
		if err == nil && (info == nil || !info.Mode().IsRegular()) {
			err = fmt.Errorf("%s: %w", path, fs.ErrNotExist)
		}
		if err != nil {
			return nil, "", err
		}
		hash, err := w.fullHash(path)
		return info, hash, err
	}
	archived, archiveHash, err := read(node.FilePath)
	if err != nil {
		return nil, nil, err
	}
	if archiveHash != m.ArchiveHash && (node.FullHash == nil || *node.FullHash != archiveHash) {
		return nil, nil, fmt.Errorf("the archive copy %s does not hold the bytes that were filed", node.FilePath)
	}
	published, publishedHash, err := read(row.Path)
	if err != nil {
		return nil, nil, err
	}
	if publishedHash != archiveHash {
		return nil, nil, fmt.Errorf("the published copy %s does not hold the bytes of the archive file", row.Path)
	}
	return archived, published, nil
}

// removeMoved removes the file at path if it is still the one info describes.
func (w *Worker) removeMoved(path string, info os.FileInfo) error {
	if !w.enabled() {
		return errors.New("publishing is off")
	}
	if err := w.checkExportPath(path); err != nil {
		return err
	}
	now, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(now, info) || now.Size() != info.Size() || !now.ModTime().Equal(info.ModTime()) {
		return errors.New(noteMoveChanged)
	}
	return w.guard.Remove(path)
}

// removeMovedManifest removes the render manifest beside a moved file, once
// its archive copy is verified, unless it changed or another video shares it.
func (w *Worker) removeMovedManifest(m sqlcgen.ArchiveMove) (bool, error) {
	if m.ManifestPath == "" {
		return false, nil
	}
	info, err := lstatFile(m.ManifestPath)
	if err != nil || info == nil {
		return err == nil, err
	}
	same, err := w.sameAsCopied(m.ManifestPath, info, m.ManifestSizeBytes, m.ManifestMtimeNs, m.ManifestHash)
	if err != nil || !same {
		return false, err
	}
	if shared, err := sharedManifest(m.ManifestPath, m.Path); err != nil || shared {
		return false, err
	}
	copied, err := w.fullHash(m.ManifestCopyPath)
	if err != nil {
		return false, err
	}
	if copied != m.ManifestHash {
		return false, fmt.Errorf("the archive copy %s differs", m.ManifestCopyPath)
	}
	if err := w.removeMoved(m.ManifestPath, info); err != nil {
		return false, err
	}
	return true, nil
}

// sharedManifest reports whether another video beside moved goes by the
// manifest too: trip.dam.json describes trip.mp4 and trip.mov alike.
func sharedManifest(manifest, moved string) (bool, error) {
	entries, err := os.ReadDir(filepath.Dir(manifest))
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		name := e.Name()
		ext := filepath.Ext(name)
		if name != filepath.Base(moved) && mediatype.IsVideo(ext) &&
			filepath.Base(manifest) == name[:len(name)-len(ext)]+".dam.json" {
			return true, nil
		}
	}
	return false, nil
}

func (w *Worker) keepMoved(ctx context.Context, m sqlcgen.ArchiveMove, note string) error {
	w.log.Warn("publish: keeping a moved file in exports", "path", m.Path, "reason", note)
	w.changed = true
	return w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.SetArchiveMoveState(ctx, sqlcgen.SetArchiveMoveStateParams{ID: m.ID, State: moveKept, Note: note})
		return err
	})
}
