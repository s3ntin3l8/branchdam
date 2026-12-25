package graph

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
)

// spatialTemporalCandidateCap bounds each reverse spatial-temporal lookup.
// The window is a few seconds of one camera, so only a pathological library
// (identical capture times) reaches it.
const spatialTemporalCandidateCap = 200

// spatialTemporalWindow is how far apart, on the corrected capture clock, the
// resolver pairs two files.
const spatialTemporalWindow = 2 * time.Second

// spatialTemporalDependents returns the nodes that
// HeuristicSpatialTemporalResolver could give parent as their parent: a video
// or export committed before the file it was shot with shares no name or
// document id with it, so only camera and capture time find it again. It
// mirrors the resolver's pairing rules to narrow the set; the resolver still
// decides.
func (e *Engine) spatialTemporalDependents(ctx context.Context, parent Node) []sqlcgen.MediaNode {
	if parent.CapturedAt == nil || isXMPFile(parent.FileName, parent.FileExt) {
		return nil
	}
	videoParent := mediatype.IsCameraRawVideo(parent.FileExt)
	editorParent := mediatype.IsImage(parent.FileExt) && parent.PHash != nil && parent.CameraModel != ""
	if editorParent {
		// An editor export is never a parent on the editor path, and the
		// caller's node has no editor tags loaded.
		tagged := parent
		loadEditorTags(ctx, e.db.Reader, &tagged)
		editorParent = editorOf(tagged) == ""
	}
	if !mediatype.IsRaw(parent.FileExt) && !videoParent && !editorParent {
		return nil
	}

	from := sql.NullInt64{Int64: parent.CapturedAt.Add(-spatialTemporalWindow).Unix(), Valid: true}
	to := sql.NullInt64{Int64: parent.CapturedAt.Add(spatialTemporalWindow).Unix(), Valid: true}
	var rows []sqlcgen.MediaNode
	collect := func(by string, found []sqlcgen.MediaNode, err error) {
		if err != nil {
			e.log.Warn("graph: reverse spatial-temporal lookup failed", "node_id", parent.ID, "by", by, "err", err)
			return
		}
		if len(found) == spatialTemporalCandidateCap {
			e.log.Warn("graph: reverse spatial-temporal lookup hit candidate cap",
				"node_id", parent.ID, "by", by, "cap", spatialTemporalCandidateCap)
		}
		rows = append(rows, found...)
	}
	if parent.CameraSerial != "" {
		found, err := e.db.Reader.ListTier3ReverseCandidatesBySerial(ctx, sqlcgen.ListTier3ReverseCandidatesBySerialParams{
			Serial:    sql.NullString{String: parent.CameraSerial, Valid: true},
			FromUnix:  from,
			ToUnix:    to,
			ExcludeID: parent.ID,
			Limit:     spatialTemporalCandidateCap,
		})
		collect("serial", found, err)
	}
	// Only a camera-original video or an editor export's original can match
	// on the model alone.
	if parent.CameraModel != "" && (videoParent || editorParent) {
		hasSerial := int64(0)
		if parent.CameraSerial != "" {
			hasSerial = 1
		}
		found, err := e.db.Reader.ListTier3ReverseCandidatesByModel(ctx, sqlcgen.ListTier3ReverseCandidatesByModelParams{
			Model:           sql.NullString{String: parent.CameraModel, Valid: true},
			FromUnix:        from,
			ToUnix:          to,
			ParentHasSerial: hasSerial,
			ExcludeID:       parent.ID,
			Limit:           spatialTemporalCandidateCap,
		})
		collect("model", found, err)
	}

	// Editor exports are told apart by their own tags, which the row lacks.
	var stills []*Node
	if editorParent {
		for _, r := range rows {
			if editorStillExts[strings.ToLower(strings.TrimPrefix(r.FileExt, "."))] {
				n := ToNode(r)
				stills = append(stills, &n)
			}
		}
		loadEditorTags(ctx, e.db.Reader, stills...)
	}
	edited := make(map[int64]bool, len(stills))
	for _, n := range stills {
		edited[n.ID] = editorOf(*n) != ""
	}

	out := rows[:0]
	for _, r := range rows {
		if tier3FilePair(parent.FileExt, r.FileExt) || edited[r.ID] {
			out = append(out, r)
		}
	}
	return out
}
