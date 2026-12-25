package inbox

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"
)

// "Move to archive" (docs/curation.md 5.4): a render that is only in exports
// is filed in the archive as a final or an edit and published from there. The
// exports file stays; archive_moves records it, and the publish worker removes
// it once the new copy is published.

var (
	// ErrNodeNotFound means there is no such asset.
	ErrNodeNotFound = errors.New("asset not found")
	// ErrNotMovable says why a file cannot be moved to the archive.
	ErrNotMovable = errors.New("this file cannot be moved to the archive")
	// ErrMovePending means the file was filed already and waits to be removed.
	ErrMovePending = fmt.Errorf("%w: it was moved already and is removed once the new copy is published", ErrNotMovable)
)

func notMovable(why string) error { return fmt.Errorf("%w: %s", ErrNotMovable, why) }

// Movable returns the node of a file in exports that publishing does not
// manage, or why it is not one.
func (p *Poller) Movable(ctx context.Context, nodeID int64) (sqlcgen.MediaNode, error) {
	node, err := p.db.Reader.GetMediaNodeByID(ctx, nodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return node, ErrNodeNotFound
	}
	if err != nil {
		return node, err
	}
	if (node.LifecycleState != "ACTIVE" && node.LifecycleState != "HIDDEN") || node.SupersededBy.Valid {
		return node, notMovable("it is not a live file")
	}
	loc, err := p.guard.Resolve(node.FilePath)
	if err != nil || loc.ID != node.StorageLocationID || loc.Tier != "TIER2_EXPORTS" || loc.IsVirtual || loc.Inbox {
		return node, notMovable("it is not in an exports location")
	}
	if loc.ReadOnly || p.guard.IsReserved(node.FilePath) {
		return node, notMovable("its exports location does not allow removing it")
	}
	if ext := filepath.Ext(node.FileName); !mediatype.IsImage(ext) && (!mediatype.IsVideo(ext) || strings.EqualFold(ext, ".lrf")) {
		return node, notMovable("only a photo or video can be moved")
	} else if mediatype.IsRaw(ext) {
		// Publishing shows a RAW as a JPEG preview, so the new copy could
		// never be compared with the filed bytes and the move would not end.
		return node, notMovable("a RAW file is not a render")
	}
	managed, err := p.db.Reader.IsPublishedCopyNode(ctx, sql.NullInt64{Int64: nodeID, Valid: true})
	if err != nil {
		return node, err
	}
	reserved, err := p.db.Reader.PublishPathReserved(ctx, node.FilePath)
	if err != nil {
		return node, err
	}
	if managed != 0 || reserved != 0 {
		return node, notMovable("publishing manages this copy")
	}
	if _, err := p.db.Reader.GetPublishedCopyBySource(ctx, nodeID); !errors.Is(err, sql.ErrNoRows) {
		if err != nil {
			return node, err
		}
		return node, notMovable("publishing already copies from this file")
	}
	pending, err := p.pendingMove(ctx, nodeID)
	if err != nil {
		return node, err
	}
	if pending {
		return node, ErrMovePending
	}
	return node, nil
}

// pendingMove reports whether nodeID is filed already. A move whose archive
// copy has since been trashed or lost is over: the exports file may be moved
// again.
func (p *Poller) pendingMove(ctx context.Context, nodeID int64) (bool, error) {
	move, err := p.db.Reader.GetLatestArchiveMove(ctx, nodeID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && move.State != "PENDING") {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	id, seen := move.ArchiveNodeID, map[int64]bool{}
	for !seen[id] {
		seen[id] = true
		copy, err := p.db.Reader.GetMediaNodeByID(ctx, id)
		if err != nil {
			return false, err
		}
		if !copy.SupersededBy.Valid {
			return copy.LifecycleState == "ACTIVE" || copy.LifecycleState == "HIDDEN", nil
		}
		id = copy.SupersededBy.Int64
	}
	return false, nil
}

// MoveRequest is one "move to archive".
type MoveRequest struct {
	NodeID int64
	// OriginalID files the render as an edit of that file; 0 files it as a
	// final.
	OriginalID int64
	// UserID is who asked, ReviewedBy their name on the lineage edge.
	UserID     int64
	ReviewedBy string
}

// MoveToArchive files the render and returns the node of the archive copy. It
// publishes that copy by a manual choice, carries over what people and apps
// recorded about the render, and leaves the exports file for the publish
// worker. On an error nothing is filed.
func (p *Poller) MoveToArchive(ctx context.Context, req MoveRequest) (int64, error) {
	ctx, done, ok := p.join(ctx)
	if !ok {
		return 0, ErrUnavailable
	}
	defer done()
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.canFile() {
		return 0, ErrUnavailable
	}
	node, err := p.Movable(ctx, req.NodeID)
	if err != nil {
		return 0, err
	}
	if req.OriginalID == 0 && !mediatype.IsVideo(filepath.Ext(node.FileName)) {
		return 0, ErrNotVideo
	}
	info, err := os.Lstat(node.FilePath)
	if err != nil || !info.Mode().IsRegular() {
		return 0, ErrFileChanged
	}
	hash, opened, err := hashOpen(ctx, p.guard, node.FilePath)
	if err != nil {
		return 0, err
	}
	if !os.SameFile(opened, info) || !unchanged(node.FilePath, info) {
		return 0, ErrFileChanged
	}
	if err := p.checkNotArchived(ctx, node.ID, hash, info, req.OriginalID == 0); err != nil {
		return 0, err
	}

	src := &moveSource{p: p, userID: req.UserID, node: node, info: info, hash: hash}
	manifest, err := p.exportsManifest(ctx, src)
	if err != nil {
		return 0, err
	}
	in := filing{
		item: sqlcgen.InboxItem{
			ID: node.ID, Path: node.FilePath, FileName: node.FileName,
			SizeBytes: info.Size(), MtimeNs: info.ModTime().UnixNano(),
		},
		info: info, hash: hash, stageName: fmt.Sprintf(".move-%d.part", node.ID), from: src,
	}
	if req.OriginalID == 0 {
		err = p.fileFinal(ctx, in, manifest)
	} else {
		o, ok, oerr := p.toOriginal(ctx, req.OriginalID)
		if oerr != nil {
			return 0, oerr
		}
		if !ok || !isMedia(o.FileExt) {
			return 0, ErrBadOriginal
		}
		// A video filed under a still is its motion half, which follows the
		// still and might never be published.
		if !sameClass(filepath.Ext(node.FileName), o.FileExt) {
			return 0, fmt.Errorf("%w of the same kind, a photo for a photo and a video for a video", ErrBadOriginal)
		}
		err = p.fileEdit(ctx, in, o, matchManual, review{by: req.ReviewedBy, source: "human"}, manifest)
	}
	if err != nil {
		return 0, err
	}
	p.notify()
	return src.archived, nil
}

// checkNotArchived refuses bytes the archive provably holds already, and for a
// final, which keeps them unchanged, bytes another live node records.
func (p *Poller) checkNotArchived(ctx context.Context, nodeID int64, hash string, info fs.FileInfo, final bool) error {
	nodes, err := p.db.Reader.ListArchiveNodesByContentHash(ctx, &hash)
	if err != nil {
		return err
	}
	for _, n := range nodes {
		_, proven := ProveArchived(ctx, p.guard, n, hash, info)
		if err := ctx.Err(); err != nil {
			return err
		}
		if proven {
			return fmt.Errorf("%w: %w (%s)", ErrNotMovable, ErrDuplicate, n.FilePath)
		}
	}
	if !final {
		return nil
	}
	others, err := p.db.Reader.CountOtherLiveNodesByFullHash(ctx, sqlcgen.CountOtherLiveNodesByFullHashParams{
		FullHash: &hash, NodeID: nodeID,
	})
	if err != nil {
		return err
	}
	if others > 0 {
		return notMovable("another file with the same content is recorded")
	}
	return nil
}

// moveSource is a render in exports. It is not removed here.
type moveSource struct {
	p      *Poller
	userID int64
	node   sqlcgen.MediaNode
	info   fs.FileInfo
	hash   string

	manifest     *renderManifest
	manifestNode int64
	archived     int64
}

// exportsManifest reads the manifest beside the render; the zero value is
// none.
func (p *Poller) exportsManifest(ctx context.Context, src *moveSource) (renderManifest, error) {
	path := manifestPath(src.node.FilePath)
	if path == "" {
		return renderManifest{}, nil
	}
	info, err := os.Lstat(path)
	if err != nil {
		return renderManifest{}, err
	}
	m, err := p.parseManifest(ctx, path)
	if err != nil {
		return renderManifest{}, notMovable("its render manifest cannot be read: " + err.Error())
	}
	if !unchanged(path, info) {
		return renderManifest{}, ErrFileChanged
	}
	node, err := p.db.Reader.GetLiveNodeByPath(ctx, path)
	switch {
	case err == nil:
		src.manifestNode = node.ID
	case !errors.Is(err, sql.ErrNoRows):
		return renderManifest{}, err
	}
	m.info = info
	m.stageName = fmt.Sprintf(".move-manifest-%d.part", src.node.ID)
	m.item = sqlcgen.InboxItem{
		ID: src.manifestNode, Path: path, FileName: filepath.Base(path),
		SizeBytes: info.Size(), MtimeNs: info.ModTime().UnixNano(),
	}
	src.manifest = &m
	return m, nil
}

func (s *moveSource) release(ctx context.Context, q *sqlcgen.Queries) error {
	now, err := q.GetMediaNodeByID(ctx, s.node.ID)
	if err != nil {
		return err
	}
	if now.FilePath != s.node.FilePath || now.SupersededBy.Valid ||
		(now.LifecycleState != "ACTIVE" && now.LifecycleState != "HIDDEN") {
		return ErrFileChanged
	}
	copied, err := q.PublishPathReserved(ctx, s.node.FilePath)
	if err != nil {
		return err
	}
	if _, err := q.GetPublishedCopyBySource(ctx, s.node.ID); copied != 0 || !errors.Is(err, sql.ErrNoRows) {
		return errors.Join(notMovable("publishing manages this file"), err)
	}
	for _, id := range []int64{s.node.ID, s.manifestNode} {
		if id == 0 {
			continue
		}
		if err := q.ReleaseExportFullHash(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// setOrigin copies the origin of the exports file: moving it does not change
// where it came from.
func (s *moveSource) setOrigin(ctx context.Context, q *sqlcgen.Queries, item sqlcgen.InboxItem, nodeID int64) error {
	if item.ID == 0 {
		return nil
	}
	return q.CopyNodeOrigin(ctx, sqlcgen.CopyNodeOriginParams{FromNodeID: item.ID, ToNodeID: nodeID})
}

func (s *moveSource) record(ctx context.Context, q *sqlcgen.Queries, video placedFile, manifest *placedFile,
	_ string,
) error {
	s.archived = video.nodeID
	if err := carryOver(ctx, q, s.node.ID, video.nodeID); err != nil {
		return fmt.Errorf("carry over: %w", err)
	}
	if err := q.SetPublishAction(ctx, sqlcgen.SetPublishActionParams{
		NodeID: video.nodeID, Choice: sql.NullString{String: "PUBLISH", Valid: true}, UserID: s.userID,
	}); err != nil {
		return err
	}
	// A move that ended without removing the file is replaced by this one.
	if old, err := q.GetLatestArchiveMove(ctx, s.node.ID); err == nil {
		if _, err := q.SetArchiveMoveState(ctx, sqlcgen.SetArchiveMoveStateParams{
			ID: old.ID, State: "KEPT", Note: "moved again",
		}); err != nil {
			return err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	row := sqlcgen.InsertArchiveMoveParams{
		SourceNodeID: s.node.ID, ArchiveNodeID: video.nodeID, Path: s.node.FilePath,
		SizeBytes: s.info.Size(), MtimeNs: s.info.ModTime().UnixNano(),
		FullHash: s.hash, ArchiveHash: video.hash,
	}
	if manifest != nil {
		m := s.manifest
		row.ManifestNodeID = sql.NullInt64{Int64: s.manifestNode, Valid: s.manifestNode != 0}
		row.ManifestPath, row.ManifestSizeBytes, row.ManifestMtimeNs = m.item.Path, m.item.SizeBytes, m.item.MtimeNs
		row.ManifestHash, row.ManifestCopyPath = m.hash, manifest.path
	}
	if err := q.InsertArchiveMove(ctx, row); err != nil {
		return err
	}
	return dirty.MarkTx(ctx, q, s.node.ID, video.nodeID)
}

// finish never fails: the file is filed by now, and saying otherwise would be
// wrong.
func (s *moveSource) finish(ctx context.Context, video placedFile, _ *placedFile) error {
	err := s.p.db.InTx(context.WithoutCancel(ctx), func(q *sqlcgen.Queries) error {
		if err := q.DeactivateEdgesBetween(ctx, sqlcgen.DeactivateEdgesBetweenParams{
			A: s.node.ID, B: video.nodeID,
		}); err != nil {
			return err
		}
		return graph.RecomputeStatusFromPersistedEdges(ctx, q, video.nodeID)
	})
	if err != nil {
		s.p.log.Warn("inbox: drop edges between a moved file and its copy", "node", video.nodeID, "err", err)
	}
	return nil
}

// carryOver copies what was recorded about one file to another: tags, texts,
// fields, people and collection membership.
func carryOver(ctx context.Context, q *sqlcgen.Queries, from, to int64) error {
	steps := []func() error{
		func() error {
			return q.CopyAssetTags(ctx, sqlcgen.CopyAssetTagsParams{FromID: from, ToID: to})
		},
		func() error {
			return q.CopyHiddenAssetTags(ctx, sqlcgen.CopyHiddenAssetTagsParams{FromID: from, ToID: to})
		},
		func() error {
			return q.CopyAssetAnnotations(ctx, sqlcgen.CopyAssetAnnotationsParams{FromID: from, ToID: to})
		},
		func() error {
			return q.CopyAssetFields(ctx, sqlcgen.CopyAssetFieldsParams{FromID: from, ToID: to})
		},
		func() error {
			return q.CopyCatalogAnnotations(ctx, sqlcgen.CopyCatalogAnnotationsParams{FromID: from, ToID: to})
		},
		func() error {
			return q.CopyNodePeople(ctx, sqlcgen.CopyNodePeopleParams{FromID: from, ToID: to})
		},
		func() error {
			return q.CopyHiddenNodePeople(ctx, sqlcgen.CopyHiddenNodePeopleParams{FromID: from, ToID: to})
		},
		func() error {
			return q.CopySavedSearchItems(ctx, sqlcgen.CopySavedSearchItemsParams{SupersededID: from, SuccessorID: to})
		},
		func() error {
			return q.CopyPublishOverride(ctx, sqlcgen.CopyPublishOverrideParams{SupersededID: from, SuccessorID: to})
		},
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}
