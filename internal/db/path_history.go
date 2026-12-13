package db

import (
	"context"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// RecordNodePathHistory records oldPath as a previous path of nodeID in the
// caller's writer transaction. It skips the insert when oldPath is empty or
// equals newPath, and uses ON CONFLICT DO NOTHING so repeated moves back
// through the same path keep the first timestamp.
func RecordNodePathHistory(ctx context.Context, q *sqlcgen.Queries, nodeID int64, oldPath, newPath string) error {
	if oldPath == "" || oldPath == newPath {
		return nil
	}
	return q.RecordNodePathHistory(ctx, sqlcgen.RecordNodePathHistoryParams{
		NodeID:     nodeID,
		FilePath:   oldPath,
		ReplacedAt: clock.Now().Unix(),
	})
}
