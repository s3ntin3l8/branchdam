package inbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
)

// MatchEdit applies the edit_inbox matching rules to a file saved straight
// into the archive (docs/curation.md 5.3); it is the edit sweep's
// pipeline.EditLinker. It must be called before the file is recorded, so the
// file cannot be its own candidate. It returns nil unless there is exactly one
// original and the file can be an edit of it. Nothing is moved or written.
//
// A camera original is never an edit: a RAW, and the camera JPEG beside its
// RAW, which the graph engine types CAMERA_PAIR. Neither is a proxy.
func (p *Poller) MatchEdit(ctx context.Context, r pipeline.Result) (pipeline.EditLink, error) {
	ext := filepath.Ext(r.FileName)
	if !p.canFile() || !isMedia(ext) || mediatype.IsRaw(ext) || (mediatype.IsVideo(ext) && manifestPath(r.Path) != "") {
		return nil, nil
	}
	found, how, _, err := p.findOriginals(ctx, r.FileName, r.Path,
		func() (*pipeline.Result, error) { return &r, nil })
	if err != nil || len(found) != 1 {
		return nil, err
	}
	o := found[0]
	if graph.IsProxyName(r.FileName, r.FileExt, o.FileExt) {
		return nil, nil
	}
	// Equal stems written in the same second: nothing says which is the
	// original. The sweep holds such a pair back within one pass; this covers
	// a pair it recorded in different passes. RAWs are originals by kind.
	if how == matchStem && !mediatype.IsRaw(o.FileExt) && stemOf(o.FileName) == stemOf(r.FileName) &&
		o.MtimeUnix == r.ModTime.Unix() {
		return nil, nil
	}
	if mediatype.IsRaw(o.FileExt) {
		raw, err := p.db.Reader.GetMediaNodeByID(ctx, o.ID)
		if err != nil {
			return nil, err
		}
		parent := graph.ToNode(raw)
		child := graph.Node{
			FilePath: r.Path, FileName: r.FileName, FileExt: r.FileExt, CameraModel: r.CameraModel,
			CapturedAt: r.CapturedAt, Software: r.ExifRaw["EXIF:Software"], CreatorTool: r.ExifRaw["XMP:CreatorTool"],
		}
		if raw.CapturedAtUnix.Valid {
			taken := time.Unix(raw.CapturedAtUnix.Int64, 0).UTC()
			parent.CapturedAt = &taken
		}
		if graph.IsCameraPair(child, parent) {
			return nil, nil
		}
	}
	evidence, err := json.Marshal(map[string]any{"matched": how, "export_name": r.FileName})
	if err != nil {
		return nil, err
	}
	confidence := 1.0
	if how == matchStem {
		confidence = 0.95
	}
	return func(ctx context.Context, q *sqlcgen.Queries, nodeID int64) (bool, error) {
		now, err := q.GetEditOriginal(ctx, o.ID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && now.FilePath != o.FilePath) {
			return false, nil // the original went away: an ordinary new file
		}
		if err != nil {
			return false, err
		}
		// A node that replaced an edit at this path already has its row.
		if _, err := q.GetEditVersion(ctx, nodeID); !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		highest, err := q.MaxEditSequence(ctx, o.ID)
		if err != nil {
			return false, err
		}
		if err := q.InsertEditVersion(ctx, sqlcgen.InsertEditVersionParams{
			NodeID: nodeID, OriginalNodeID: o.ID, ExportName: strings.ToLower(r.FileName), Sequence: highest + 1,
		}); err != nil {
			return false, err
		}
		return true, linkEdit(ctx, q, sqlcgen.SetEditInboxEdgeParams{
			SourceNodeID: o.ID, TargetNodeID: nodeID, Confidence: confidence,
			EvidenceJson: string(evidence), ReviewState: "AUTO_ACCEPTED",
		})
	}, nil
}

// hasManifest reports whether anything sits under a render manifest name of
// the video at path. Unlike manifestPath it also counts a manifest that cannot
// be read, so a doubtful file is never linked as an edit.
func hasManifest(path string) bool {
	for _, m := range manifestNames(path) {
		if _, err := os.Lstat(m); !errors.Is(err, fs.ErrNotExist) {
			return true
		}
	}
	return false
}
