package db

import (
	"context"
	"database/sql"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// PathOrigin is who changed a node's path (node_path_history.origin).
type PathOrigin string

// The values the node_path_history.origin CHECK accepts.
const (
	PathOriginRepath  PathOrigin = "repath"
	PathOriginRefile  PathOrigin = "refile"
	PathOriginWatcher PathOrigin = "watcher"
	PathOriginScan    PathOrigin = "scan"
	PathOriginAgent   PathOrigin = "agent"
)

// RecordNodePathHistory records oldPath as a previous path of nodeID in the
// caller's writer transaction. origin is who moved it, and verified whether
// the server verified the bytes at newPath: it moved them itself, or matched
// the move by full hash. It skips the insert when oldPath is empty or equals
// newPath. A repeated move from the same old path replaces that row's origin,
// verified and timestamp, so they always describe the latest move.
func RecordNodePathHistory(ctx context.Context, q *sqlcgen.Queries, nodeID int64, oldPath, newPath string, origin PathOrigin, verified bool) error {
	if oldPath == "" || oldPath == newPath {
		return nil
	}
	var v int64
	if verified {
		v = 1
	}
	return q.RecordNodePathHistory(ctx, sqlcgen.RecordNodePathHistoryParams{
		NodeID:     nodeID,
		FilePath:   oldPath,
		ReplacedAt: clock.Now().Unix(),
		Origin:     sql.NullString{String: string(origin), Valid: true},
		Verified:   sql.NullInt64{Int64: v, Valid: true},
	})
}
