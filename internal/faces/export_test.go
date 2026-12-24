package faces

import (
	"context"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// RemoveNodeAppearancesTx deletes every appearance of a node and returns their
// ids.
func RemoveNodeAppearancesTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64) ([]int64, error) {
	bumpClusterGen()
	return removeNodeAppearancesTx(ctx, q, nodeID)
}
