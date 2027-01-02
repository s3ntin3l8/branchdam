package faces

import (
	"context"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// RemoveNodeAppearancesTx deletes every appearance of a node and returns their
// ids.
func RemoveNodeAppearancesTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64) ([]int64, error) {
	bumpClusterGen()
	ids, _, err := removeNodeAppearancesTx(ctx, q, nodeID)
	return ids, err
}

// RescanTx is Worker.RescanTx on a new worker. It bumps clusterGen, so a
// worker the test already has reloads its snapshot.
func RescanTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64, tracks []Track, model string, autoAssign float64) (removed, added []int64, err error) {
	bumpClusterGen()
	return new(Worker).RescanTx(ctx, q, nodeID, tracks, model, autoAssign)
}

func saveTracksTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64, tracks []Track, model string, autoAssign float64, clusters []Cluster, rejected []map[int64]bool) ([]int64, error) {
	ids, _, err := saveTracksDetailTx(ctx, q, nodeID, tracks, model, autoAssign, clusters, rejected, nil, true)
	return ids, err
}
