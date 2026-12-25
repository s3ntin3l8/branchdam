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
	crossSetStemRetireKey       = "graph_cross_set_stem_retire"
	crossSetStemRetireVersion   = "1"
	crossSetStemRetireBatchSize = 256
)

// RetireCrossSetStemEdges is a one-off, idempotent startup pass that
// deactivates active resolver-written filename_stem edges whose endpoints are
// both camera frame-set members from different sets, then recomputes
// graph_status on both endpoints. Human CONFIRMED/REJECTED edges are never
// touched and rows are never deleted. Reads run outside the writer and
// writes are committed in batches so a large library does not hold one
// transaction open over the whole edge table.
func RetireCrossSetStemEdges(ctx context.Context, database *db.DB) (int64, error) {
	fp, err := database.Reader.GetWorkerFingerprint(ctx, crossSetStemRetireKey)
	if err == nil && fp == crossSetStemRetireVersion {
		return 0, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("check cross-set stem retire marker: %w", err)
	}

	var afterID, retired int64
	for {
		rows, err := database.Reader.ListActiveFilenameStemEdgesForSetRetire(ctx, sqlcgen.ListActiveFilenameStemEdgesForSetRetireParams{
			AfterID:   afterID,
			BatchSize: crossSetStemRetireBatchSize,
		})
		if err != nil {
			return retired, fmt.Errorf("list active filename_stem edges after %d: %w", afterID, err)
		}
		if len(rows) == 0 {
			break
		}
		afterID = rows[len(rows)-1].ID

		var toRetire []sqlcgen.ListActiveFilenameStemEdgesForSetRetireRow
		for _, e := range rows {
			if isCrossSetFramePair(e.SourceRootPath, e.SourceFilePath, e.SourceFileName, e.TargetRootPath, e.TargetFilePath, e.TargetFileName) {
				toRetire = append(toRetire, e)
			}
		}
		if len(toRetire) == 0 {
			continue
		}

		n, err := database.InTxResult(ctx, func(q *sqlcgen.Queries) (int64, error) {
			var batchRetired int64
			touched := make(map[int64]struct{}, len(toRetire)*2)
			for _, e := range toRetire {
				if err := q.DeactivateCrossSetStemEdge(ctx, e.ID); err != nil {
					return 0, fmt.Errorf("deactivate cross-set stem edge %d: %w", e.ID, err)
				}
				touched[e.SourceNodeID] = struct{}{}
				touched[e.TargetNodeID] = struct{}{}
				batchRetired++
			}
			if err := dirty.MarkTx(ctx, q, slices.Sorted(maps.Keys(touched))...); err != nil {
				return 0, err
			}
			for _, nodeID := range slices.Sorted(maps.Keys(touched)) {
				if err := RecomputeStatusFromPersistedEdges(ctx, q, nodeID); err != nil {
					return 0, fmt.Errorf("recompute graph_status for node %d: %w", nodeID, err)
				}
			}
			return batchRetired, nil
		})
		if err != nil {
			return retired, err
		}
		retired += n
	}

	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.UpsertWorkerFingerprint(ctx, sqlcgen.UpsertWorkerFingerprintParams{
			Worker:      crossSetStemRetireKey,
			Fingerprint: crossSetStemRetireVersion,
		})
	}); err != nil {
		return retired, fmt.Errorf("record cross-set stem retire marker: %w", err)
	}
	return retired, nil
}
