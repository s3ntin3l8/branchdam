package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// InsertNodeTx records a file the server has just placed, inside the caller's
// writer transaction, so the node and whatever the caller writes about it
// land together. A node a scan already made for the same bytes at that path
// is returned as it is.
func InsertNodeTx(ctx context.Context, q *sqlcgen.Queries, locationID int64, r Result, uploadedByUserID int64, log *slog.Logger) (sqlcgen.MediaNode, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	existing, err := q.GetLiveNodeByPath(ctx, r.Path)
	switch {
	case err == nil:
		if existing.FullHash == nil || *existing.FullHash != r.FullHash {
			return sqlcgen.MediaNode{}, fmt.Errorf("another file is already recorded at %q", r.Path)
		}
		return existing, nil
	case !errors.Is(err, sql.ErrNoRows):
		return sqlcgen.MediaNode{}, fmt.Errorf("get live node by path: %w", err)
	}
	return insertNewNode(ctx, q, locationID, r, uploadedByUserID, 0, log)
}
