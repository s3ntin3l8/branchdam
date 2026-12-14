package graph

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

const (
	crossSetStemRetireKey     = "graph_cross_set_stem_retire"
	crossSetStemRetireVersion = "1"
)

// RetireCrossSetStemEdges is a one-off, idempotent startup pass that
// deactivates active resolver-written filename_stem edges whose endpoints are
// both camera frame-set members from different sets, then recomputes
// graph_status on both endpoints. Human CONFIRMED/REJECTED edges are never
// touched and rows are never deleted.
func RetireCrossSetStemEdges(ctx context.Context, database *db.DB) (int64, error) {
	fp, err := database.Reader.GetWorkerFingerprint(ctx, crossSetStemRetireKey)
	if err == nil && fp == crossSetStemRetireVersion {
		return 0, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("check cross-set stem retire marker: %w", err)
	}

	return database.InTxResult(ctx, func(q *sqlcgen.Queries) (int64, error) {
		fp, err := q.GetWorkerFingerprint(ctx, crossSetStemRetireKey)
		if err == nil && fp == crossSetStemRetireVersion {
			return 0, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, fmt.Errorf("check cross-set stem retire marker: %w", err)
		}

		edges, err := q.ListActiveFilenameStemEdgesForSetRetire(ctx)
		if err != nil {
			return 0, fmt.Errorf("list active filename_stem edges: %w", err)
		}

		var retired int64
		touched := make(map[int64]struct{})
		for _, e := range edges {
			if !isCrossSetFramePair(e.SourceFilePath, e.SourceFileName, e.TargetFilePath, e.TargetFileName) {
				continue
			}
			if err := q.DeactivateCrossSetStemEdge(ctx, e.ID); err != nil {
				return 0, fmt.Errorf("deactivate cross-set stem edge %d: %w", e.ID, err)
			}
			touched[e.SourceNodeID] = struct{}{}
			touched[e.TargetNodeID] = struct{}{}
			retired++
		}

		for _, nodeID := range slices.Sorted(maps.Keys(touched)) {
			if err := RecomputeStatusFromPersistedEdges(ctx, q, nodeID); err != nil {
				return 0, fmt.Errorf("recompute graph_status for node %d: %w", nodeID, err)
			}
		}

		if err := q.UpsertWorkerFingerprint(ctx, sqlcgen.UpsertWorkerFingerprintParams{
			Worker:      crossSetStemRetireKey,
			Fingerprint: crossSetStemRetireVersion,
		}); err != nil {
			return 0, fmt.Errorf("record cross-set stem retire marker: %w", err)
		}
		return retired, nil
	})
}
