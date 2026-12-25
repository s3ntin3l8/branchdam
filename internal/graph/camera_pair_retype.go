package graph

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
)

const (
	cameraPairRetypeKey       = "graph_camera_pair_retype"
	cameraPairRetypeVersion   = "2"
	cameraPairRetypeBatchSize = 256
)

// RetypeCameraPairEdges is a one-off, idempotent startup pass that rewrites
// active machine-written edges between the two originals of an in-camera
// RAW+JPEG shot to CAMERA_PAIR, then recomputes graph_status on both
// endpoints: filename_stem FINAL_EXPORT or DERIVED_FROM edges that satisfy
// IsCameraPair, and every android_camera_pair DERIVED_FROM edge. Human
// CONFIRMED/REJECTED edges keep their type (Key Invariant 6). When a
// CAMERA_PAIR row for the pair already exists, the old edge is deactivated
// instead, because UNIQUE (source, target, type) forbids a rewrite in place.
// An edge running still -> RAW has its source and target swapped in place (id
// and review state kept), so CAMERA_PAIR always runs RAW -> still. When that
// reorientation would close a cycle, the edge is left as it is.
// Rows are never deleted. Reads run outside the writer and writes are
// committed in batches.
func RetypeCameraPairEdges(ctx context.Context, database *db.DB) (int64, error) {
	fp, err := database.Reader.GetWorkerFingerprint(ctx, cameraPairRetypeKey)
	if err == nil && fp == cameraPairRetypeVersion {
		return 0, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("check camera pair retype marker: %w", err)
	}

	var afterID, retyped int64
	for {
		rows, err := database.Reader.ListActiveCameraPairCandidateEdges(ctx, sqlcgen.ListActiveCameraPairCandidateEdgesParams{
			AfterID:   afterID,
			BatchSize: cameraPairRetypeBatchSize,
		})
		if err != nil {
			return retyped, fmt.Errorf("list camera pair candidate edges after %d: %w", afterID, err)
		}
		if len(rows) == 0 {
			break
		}
		afterID = rows[len(rows)-1].ID

		var toRetype []cameraPairWork
		for _, e := range rows {
			ok, swap, err := qualifiesAsCameraPair(ctx, database, e)
			if err != nil {
				return retyped, err
			}
			if ok {
				toRetype = append(toRetype, cameraPairWork{edge: e, swap: swap})
			}
		}
		if len(toRetype) == 0 {
			continue
		}

		n, err := database.InTxResult(ctx, func(q *sqlcgen.Queries) (int64, error) {
			var batch int64
			touched := make(map[int64]struct{}, len(toRetype)*2)
			for _, w := range toRetype {
				e := w.edge
				changed, err := retypeOneEdge(ctx, q, e, w.swap)
				if err != nil {
					return 0, err
				}
				if !changed {
					continue
				}
				touched[e.SourceNodeID] = struct{}{}
				touched[e.TargetNodeID] = struct{}{}
				batch++
			}
			for _, nodeID := range slices.Sorted(maps.Keys(touched)) {
				if err := RecomputeStatusFromPersistedEdges(ctx, q, nodeID); err != nil {
					return 0, fmt.Errorf("recompute graph_status for node %d: %w", nodeID, err)
				}
			}
			return batch, nil
		})
		if err != nil {
			return retyped, err
		}
		retyped += n
	}

	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.UpsertWorkerFingerprint(ctx, sqlcgen.UpsertWorkerFingerprintParams{
			Worker:      cameraPairRetypeKey,
			Fingerprint: cameraPairRetypeVersion,
		})
	}); err != nil {
		return retyped, fmt.Errorf("record camera pair retype marker: %w", err)
	}
	return retyped, nil
}

// qualifiesAsCameraPair reports whether the edge's two nodes are an in-camera
// pair. The phone's own android_camera_pair edge is trusted as sent.
func qualifiesAsCameraPair(ctx context.Context, database *db.DB, e sqlcgen.ListActiveCameraPairCandidateEdgesRow) (ok, swap bool, err error) {
	if e.Resolver == AndroidCameraPairResolver {
		return true, false, nil
	}
	src, err := database.Reader.GetMediaNodeByID(ctx, e.SourceNodeID)
	if err != nil {
		return false, false, fmt.Errorf("load node %d: %w", e.SourceNodeID, err)
	}
	tgt, err := database.Reader.GetMediaNodeByID(ctx, e.TargetNodeID)
	if err != nil {
		return false, false, fmt.Errorf("load node %d: %w", e.TargetNodeID, err)
	}
	a, b := ToNode(src), ToNode(tgt)
	// The edge may run still -> RAW (a still resolved first); either way the
	// pair qualifies, and retypeOneEdge reorients it RAW -> still.
	parent, child := a, b
	if mediatype.IsRaw(b.FileExt) && !mediatype.IsRaw(a.FileExt) {
		parent, child, swap = b, a, true
	}
	if !mediatype.IsRaw(parent.FileExt) || !mediatype.IsImage(child.FileExt) {
		return false, false, nil
	}
	loadEditorTags(ctx, database.Reader, &child)
	return IsCameraPair(child, parent), swap, nil
}

// cameraPairWork is a qualifying edge; swap marks one stored still -> RAW.
type cameraPairWork struct {
	edge sqlcgen.ListActiveCameraPairCandidateEdgesRow
	swap bool
}

// retypeOneEdge rewrites e to CAMERA_PAIR, or retires it when the pair already
// has a CAMERA_PAIR row. It reports whether the edge changed. q must be the
// writer transaction, so the cycle check and the write cannot be split.
func retypeOneEdge(ctx context.Context, q *sqlcgen.Queries, e sqlcgen.ListActiveCameraPairCandidateEdgesRow, swap bool) (bool, error) {
	src, tgt := e.SourceNodeID, e.TargetNodeID
	if swap {
		src, tgt = tgt, src
	}
	existing, err := q.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
		SourceNodeID: src, TargetNodeID: tgt, RelationshipType: "CAMERA_PAIR",
	})
	missing := errors.Is(err, sql.ErrNoRows)
	if err != nil && !missing {
		return false, fmt.Errorf("look up CAMERA_PAIR row for edge %d: %w", e.ID, err)
	}
	// Only a swap adds a direction the graph did not already have, either by
	// rewriting e or by reviving the reversed row.
	revivable := !missing && existing.IsActive == 0 &&
		(existing.ReviewState == "NEEDS_REVIEW" || existing.ReviewState == "AUTO_ACCEPTED")
	if swap && (missing || revivable) {
		cycle, err := q.CameraPairSwapWouldCreateCycle(ctx, sqlcgen.CameraPairSwapWouldCreateCycleParams{
			ParentNodeID: src, ChildNodeID: tgt,
		})
		if err != nil {
			return false, fmt.Errorf("cycle check for edge %d: %w", e.ID, err)
		}
		if cycle {
			slog.Warn("graph: reorienting camera pair edge would close a cycle, leaving it", "edge", e.ID)
			return false, nil
		}
	}
	if missing {
		var n int64
		var err error
		if swap {
			n, err = q.RetypeEdgeToCameraPairSwapped(ctx, e.ID)
		} else {
			n, err = q.RetypeEdgeToCameraPair(ctx, e.ID)
		}
		if err != nil {
			return false, fmt.Errorf("retype edge %d to CAMERA_PAIR: %w", e.ID, err)
		}
		if n > 0 {
			if err := dirty.MarkTx(ctx, q, src, tgt); err != nil {
				return false, err
			}
		}
		return n > 0, nil
	}
	n, err := q.DeactivateSupersededCameraPairSource(ctx, e.ID)
	if err != nil {
		return false, fmt.Errorf("deactivate edge %d: %w", e.ID, err)
	}
	if n == 0 {
		return false, nil
	}
	if existing.IsActive == 0 {
		if _, err := q.ReviveCameraPairEdge(ctx, sqlcgen.ReviveCameraPairEdgeParams{
			ReviewState: e.ReviewState, Confidence: e.Confidence, ID: existing.ID,
		}); err != nil {
			return false, fmt.Errorf("revive CAMERA_PAIR edge %d: %w", existing.ID, err)
		}
	}
	if err := dirty.MarkTx(ctx, q, src, tgt); err != nil {
		return false, err
	}
	return true, nil
}
