package pipeline

import (
	"context"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db"
)

// assertPathHistory fails unless node nodeID has exactly one path history row
// with this origin and verified flag.
func assertPathHistory(t *testing.T, database *db.DB, nodeID int64, origin db.PathOrigin, verified int) {
	t.Helper()
	res, err := database.ExecInTx(context.Background(),
		`UPDATE node_path_history SET id = id WHERE node_id = ? AND origin = ? AND verified = ?`,
		nodeID, string(origin), verified)
	if err != nil {
		t.Fatalf("query path history: %v", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		t.Errorf("path history rows of node %d with origin=%s verified=%d: %d (%v), want 1", nodeID, origin, verified, n, err)
	}
}
