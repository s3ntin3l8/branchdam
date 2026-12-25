package graph

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

const (
	xmpStemRetireKey       = "graph_xmp_stem_retire"
	xmpStemRetireVersion   = "1"
	xmpStemRetireBatchSize = 256
)

// RetireXMPStemEdges deactivates obsolete automatic XMP stem edges once at
// startup. Each batch recomputes both endpoints' statuses before committing.
func RetireXMPStemEdges(ctx context.Context, database *db.DB) (int64, error) {
	fp, err := database.Reader.GetWorkerFingerprint(ctx, xmpStemRetireKey)
	if err == nil && fp == xmpStemRetireVersion {
		return 0, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("check XMP stem retire marker: %w", err)
	}

	var afterID, retired int64
	for {
		n, err := database.InTxResult(ctx, func(q *sqlcgen.Queries) (int64, error) {
			rows, err := q.DeactivateXMPStemEdgeBatch(ctx, sqlcgen.DeactivateXMPStemEdgeBatchParams{
				AfterID:   afterID,
				BatchSize: xmpStemRetireBatchSize,
			})
			if err != nil {
				return 0, fmt.Errorf("deactivate XMP stem edges after %d: %w", afterID, err)
			}
			touched := make(map[int64]struct{}, len(rows)*2)
			for _, e := range rows {
				// SQLite makes no ordering guarantee for RETURNING rows.
				afterID = max(afterID, e.ID)
				touched[e.SourceNodeID] = struct{}{}
				touched[e.TargetNodeID] = struct{}{}
			}
			if err := dirty.MarkTx(ctx, q, slices.Sorted(maps.Keys(touched))...); err != nil {
				return 0, err
			}
			for _, nodeID := range slices.Sorted(maps.Keys(touched)) {
				if err := RecomputeStatusFromPersistedEdges(ctx, q, nodeID); err != nil {
					return 0, fmt.Errorf("recompute graph_status for node %d: %w", nodeID, err)
				}
			}
			return int64(len(rows)), nil
		})
		if err != nil {
			return retired, err
		}
		retired += n
		if n < xmpStemRetireBatchSize {
			break
		}
	}

	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.UpsertWorkerFingerprint(ctx, sqlcgen.UpsertWorkerFingerprintParams{
			Worker:      xmpStemRetireKey,
			Fingerprint: xmpStemRetireVersion,
		})
	}); err != nil {
		return retired, fmt.Errorf("record XMP stem retire marker: %w", err)
	}
	return retired, nil
}
