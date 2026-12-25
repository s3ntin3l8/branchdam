package publish

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/captureoffset"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/naming"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

const (
	exportTier    = "TIER2_EXPORTS"
	maxNameSuffix = 10000
	copyResolver  = "immich_export"
)

// freePath renders <exportPath>/yyyy/yyyy-mm-dd/<fileName> from the corrected
// capture time in UTC, with _2, _3 and so on while the path is reserved by
// another copy, has a live node, or exists on disk.
func (w *Worker) freePath(ctx context.Context, node sqlcgen.MediaNode, fileName string) (string, error) {
	root := strings.TrimRight(w.exportPath(), "/")
	if root == "" {
		root = defaultExportPath
	}
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("publish: export path %q is not absolute", root)
	}
	unix := node.MtimeUnix
	if node.CapturedAtCorrectedUnix.Valid {
		unix = node.CapturedAtCorrectedUnix.Int64
	}
	day := time.Unix(unix, 0).UTC()
	dir := filepath.Join(root, day.Format("2006"), day.Format("2006-01-02"))

	name := filepath.Base(fileName)
	if name == "." || name == ".." || name == string(filepath.Separator) {
		return "", fmt.Errorf("publish: node %d has no usable file name", node.ID)
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for n := 1; n <= maxNameSuffix; n++ {
		if n > 1 {
			name = fmt.Sprintf("%s_%d%s", stem, n, ext)
		}
		path := filepath.Join(dir, name)
		if err := w.checkExportPath(path); err != nil {
			return "", err
		}
		reserved, err := w.db.Reader.PublishPathReserved(ctx, path)
		if err != nil {
			return "", fmt.Errorf("check stored paths: %w", err)
		}
		if reserved != 0 {
			continue
		}
		if _, err := w.db.Reader.GetLiveNodeByPath(ctx, path); err == nil {
			continue
		} else if !errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("check live node at %s: %w", path, err)
		}
		info, err := lstatFile(path)
		if err != nil {
			return "", err
		}
		if info == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("publish: no free name for %s in %s", node.FileName, dir)
}

// checkExportPath refuses anything that does not resolve, symlinks included,
// into a writable Tier-2 export location.
func (w *Worker) checkExportPath(path string) error {
	loc, err := w.guard.Resolve(path)
	if err != nil {
		return err
	}
	if loc.ReadOnly || loc.IsVirtual || loc.Inbox || loc.Tier != exportTier {
		return fmt.Errorf("publish: %s is not in a writable export location (%s, tier %s)", path, loc.Name, loc.Tier)
	}
	if storage.HasTrashSegment(strings.TrimPrefix(path, loc.RootPath+string(filepath.Separator))) {
		return fmt.Errorf("publish: %s is in a reserved directory", path)
	}
	return nil
}

// lstatFile returns nil, nil when nothing is at path.
func lstatFile(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return info, err
}

func sameStat(info os.FileInfo, row sqlcgen.PublishedCopy) bool {
	return info.Mode().IsRegular() && info.Size() == row.SizeBytes && info.ModTime().Unix() == row.MtimeUnix
}

// matchesRecord reports whether the file at the row's path has the recorded
// size, mtime and hash.
func (w *Worker) matchesRecord(row sqlcgen.PublishedCopy, info os.FileInfo) (bool, error) {
	if row.SourceHash == "" || !sameStat(info, row) {
		return false, nil
	}
	hash, err := w.fullHash(row.Path)
	if err != nil {
		return false, err
	}
	return hash == row.SourceHash, nil
}

func (w *Worker) fullHash(path string) (string, error) {
	f, err := w.guard.OpenRead(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	return hashing.FullHash(f)
}

func (w *Worker) fastHash(path string) (string, error) {
	f, err := w.guard.OpenRead(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	return hashing.FastHash(f, info.Size())
}

// readSource hashes the source file, refusing one that changes while read.
func (w *Worker) readSource(node sqlcgen.MediaNode) (fileID, error) {
	before, err := lstatFile(node.FilePath)
	if err == nil && before == nil {
		err = fs.ErrNotExist
	}
	if err != nil {
		return fileID{}, fmt.Errorf("source %s: %w", node.FilePath, err)
	}
	if !before.Mode().IsRegular() {
		return fileID{}, fmt.Errorf("source %s is not a regular file", node.FilePath)
	}
	hash, err := w.fullHash(node.FilePath)
	if err != nil {
		return fileID{}, fmt.Errorf("read source %s: %w", node.FilePath, err)
	}
	after, err := os.Lstat(node.FilePath)
	if err != nil {
		return fileID{}, fmt.Errorf("source %s: %w", node.FilePath, err)
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return fileID{}, fmt.Errorf("source %s changed while being read", node.FilePath)
	}
	return fileID{hash: hash, size: before.Size(), mtime: before.ModTime().Unix()}, nil
}

// partPath is the staging file of a row's copy. Its name comes from the row,
// so a later pass can remove one a crash left.
func partPath(row sqlcgen.PublishedCopy) string {
	return filepath.Join(filepath.Dir(row.Path), fmt.Sprintf(".publish-%d.part", row.ID))
}

func (w *Worker) removePart(row sqlcgen.PublishedCopy) error {
	part := partPath(row)
	// exiftool's own temporary file, left by a crash while tagging a preview.
	if err := w.removeStaged(part + "_exiftool_tmp"); err != nil {
		return err
	}
	return w.removeStaged(part)
}

func (w *Worker) removeStaged(part string) error {
	info, err := lstatFile(part)
	if err != nil || info == nil {
		return err
	}
	if err := w.checkExportPath(part); err != nil {
		return err
	}
	return w.guard.Remove(part)
}

// place puts the source's content at the row's path, as a hardlink or, across
// filesystems, as a staged copy. Nothing is ever overwritten.
func (w *Worker) place(ctx context.Context, row sqlcgen.PublishedCopy, node sqlcgen.MediaNode, src fileID) error {
	if err := w.checkExportPath(row.Path); err != nil {
		return w.fail(ctx, row, err)
	}
	if err := w.guard.MkdirAll(filepath.Dir(row.Path), 0o755); err != nil {
		return w.fail(ctx, row, err)
	}
	method := methodLink
	err := w.link(node.FilePath, row.Path)
	if errors.Is(err, syscall.EXDEV) || storage.IsLinkUnsupported(err) {
		w.log.Info("publish: cannot hardlink, copying", "path", row.Path, "nodeID", node.ID, "err", err)
		method = methodCopy
		src.mtime, err = w.stagedCopy(ctx, row, node.FilePath, src)
		row.MtimeUnix = src.mtime
	}
	switch {
	case errors.Is(err, errInterrupted):
		return err
	case errors.Is(err, os.ErrExist):
		return w.conflict(ctx, row, msgForeign)
	case err != nil:
		return w.fail(ctx, row, err)
	}
	info, err := lstatFile(row.Path)
	if err == nil && (info == nil || !sameStat(info, row)) {
		// The source changed between reading and linking it. A link is
		// only a second name, so dropping it loses nothing.
		if info != nil && method == methodLink {
			if err := w.guard.Remove(row.Path); err != nil {
				return w.fail(ctx, row, err)
			}
		}
		err = fmt.Errorf("source %s changed while being published", node.FilePath)
	}
	if err != nil {
		return w.fail(ctx, row, err)
	}
	w.changed = true
	if err := w.interrupted("placed"); err != nil {
		return err
	}
	return w.commit(ctx, row, node, method, src)
}

// stagedCopy copies source beside the row's path, checks the bytes, gives the
// copy the source's mtime and moves it into place without overwriting.
//
// It returns the mtime the copy really has, which a filesystem with a coarse
// clock rounds, and records it before the copy takes its final name.
func (w *Worker) stagedCopy(ctx context.Context, row sqlcgen.PublishedCopy, source string, src fileID) (mtimeUnix int64, err error) {
	mtimeUnix = src.mtime
	in, err := w.guard.OpenRead(source)
	if err != nil {
		return mtimeUnix, err
	}
	defer func() { _ = in.Close() }()

	part := partPath(row)
	out, err := w.guard.CreateExcl(part, 0o644)
	if err != nil {
		return mtimeUnix, fmt.Errorf("create staged copy: %w", err)
	}
	defer func() {
		// An interrupted step leaves the file, as a crash would.
		if err != nil && !errors.Is(err, errInterrupted) {
			_ = w.guard.Remove(part)
		}
	}()
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return mtimeUnix, fmt.Errorf("copy %s: %w", source, err)
	}
	hash, err := w.fullHash(part)
	if err != nil {
		return mtimeUnix, err
	}
	if hash != src.hash {
		return mtimeUnix, fmt.Errorf("source %s changed while being copied", source)
	}
	mtime := time.Unix(src.mtime, 0)
	if err := w.guard.Chtimes(part, mtime, mtime); err != nil {
		return mtimeUnix, err
	}
	info, err := os.Lstat(part)
	if err != nil {
		return mtimeUnix, err
	}
	if actual := info.ModTime().Unix(); actual != mtimeUnix {
		mtimeUnix = actual
		if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			return q.SetPublishedCopyPending(ctx, sqlcgen.SetPublishedCopyPendingParams{
				ID: row.ID, SourceHash: src.hash, SizeBytes: src.size, MtimeUnix: actual,
			})
		}); err != nil {
			return mtimeUnix, err
		}
	}
	if err := w.interrupted("staged"); err != nil {
		return mtimeUnix, err
	}
	return mtimeUnix, w.moveIntoPlace(part, row.Path)
}

// moveIntoPlace gives a staged file its final name without overwriting.
func (w *Worker) moveIntoPlace(part, path string) error {
	err := w.guard.RenameNoReplace(part, path)
	if storage.IsRenameNoReplaceUnsupported(err) {
		if err = w.guard.Link(part, path); err == nil {
			return w.guard.Remove(part)
		}
	}
	return err
}

// copyNodeTx returns the node of the file at the row's path: the one already
// there (a scan may have found the file first), the row's archived node, or a
// new one.
func (w *Worker) copyNodeTx(ctx context.Context, q *sqlcgen.Queries, row sqlcgen.PublishedCopy, source sqlcgen.MediaNode, locationID int64, info os.FileInfo, fast string) (int64, error) {
	var id int64
	live, err := q.GetLiveNodeByPath(ctx, row.Path)
	switch {
	case err == nil:
		id = live.ID
	case !errors.Is(err, sql.ErrNoRows):
		return 0, fmt.Errorf("get live node at %s: %w", row.Path, err)
	case row.CopyNodeID.Valid:
		old, err := q.GetMediaNodeByID(ctx, row.CopyNodeID.Int64)
		if err != nil {
			return 0, fmt.Errorf("get copy node: %w", err)
		}
		if old.LifecycleState == "ARCHIVED" && !old.SupersededBy.Valid && old.FilePath == row.Path {
			id = old.ID
		}
	}
	if id != 0 {
		return id, adoptNodeTx(ctx, q, id, info, fast)
	}

	uuid, err := clock.NewV7()
	if err != nil {
		return 0, err
	}
	name := filepath.Base(row.Path)
	stem := naming.Stem(name)
	// No node_origins row and no full_hash, like any copy the server writes
	// into exports.
	node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
		NodeUuid: uuid.String(), StorageLocationID: locationID, FilePath: row.Path, FileName: name,
		FileExt: copyExt(row, source), SizeBytes: info.Size(), MtimeUnix: info.ModTime().Unix(), FastHash: &fast,
		IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		FilenameStem:   sql.NullString{String: stem, Valid: stem != ""},
		CapturedAtUnix: source.CapturedAtUnix, CameraMake: source.CameraMake,
		CameraModel: source.CameraModel, CameraSerial: source.CameraSerial,
		UploadedByUserID: source.UploadedByUserID,
	})
	if err != nil {
		return 0, fmt.Errorf("insert copy node: %w", err)
	}
	if err := captureoffset.Enqueue(ctx, q, node.ID); err != nil {
		return 0, fmt.Errorf("queue copy capture offset: %w", err)
	}
	return node.ID, nil
}

// adoptNodeTx makes an existing node describe the file just written at its
// path. The bytes may differ from those the node was last read from, and a
// sampled hash cannot rule that out, so what was derived from them is redone.
func adoptNodeTx(ctx context.Context, q *sqlcgen.Queries, id int64, info os.FileInfo, fast string) error {
	if err := q.AdoptPublishedNode(ctx, sqlcgen.AdoptPublishedNodeParams{
		ID: id, SizeBytes: info.Size(), MtimeUnix: info.ModTime().Unix(), FastHash: &fast,
	}); err != nil {
		return fmt.Errorf("adopt copy node: %w", err)
	}
	// An "unavailable" marker would keep the new bytes from ever getting a
	// perceptual hash.
	if err := q.DeleteNodeMetadataKey(ctx, sqlcgen.DeleteNodeMetadataKeyParams{
		NodeID: id, Source: "internal", Key: probe.PHashSourceMetadataKey,
	}); err != nil {
		return fmt.Errorf("clear copy phash source: %w", err)
	}
	if err := q.InvalidateThumbnail(ctx, id); err != nil {
		return fmt.Errorf("invalidate copy thumbnail: %w", err)
	}
	return nil
}

// linkCopyTx adds the FINAL_EXPORT edge from a source to its copy. An edge a
// person reviewed stays as it is.
func linkCopyTx(ctx context.Context, q *sqlcgen.Queries, source, copyID int64) error {
	cycle, err := q.WouldCreateCycle(ctx, sqlcgen.WouldCreateCycleParams{ParentNodeID: source, ChildNodeID: copyID})
	if err != nil {
		return fmt.Errorf("cycle check %d->%d: %w", source, copyID, err)
	}
	if cycle {
		return fmt.Errorf("publish: edge %d->%d would create a cycle", source, copyID)
	}
	_, err = q.UpsertMediaEdge(ctx, sqlcgen.UpsertMediaEdgeParams{
		SourceNodeID: source, TargetNodeID: copyID, RelationshipType: "FINAL_EXPORT",
		Confidence: 1, Tier: 1, Resolver: copyResolver,
		EvidenceJson: `{"reason":"published_copy"}`, ReviewState: "AUTO_ACCEPTED",
	})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("add export edge: %w", err)
	}
	// An adopted node may still be UNLINKED from the scan that found it.
	return graph.RecomputeStatusFromPersistedEdges(ctx, q, copyID)
}
