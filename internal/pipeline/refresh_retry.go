package pipeline

import (
	"context"
	"log/slog"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// RetryPostWriteRefresh is the fallback after ErrPostWriteRefreshFailed: the
// file on disk was rewritten but the node still describes the old bytes. It
// runs RefreshNodeAfterInPlaceWrite once more. If that fails too, it logs at
// ERROR and clears the node's probe_fingerprint, marking it for a re-read.
//
// The mark does not repair the row by itself: internal/reprobe leaves a file
// whose size or mtime differ from its node's to the scan, whose Commit
// refreshes the row in place (see unrefreshedWrite).
func RetryPostWriteRefresh(ctx context.Context, database *db.DB, guard *storage.Guard, log *slog.Logger, nodeID int64) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	ctx = context.WithoutCancel(ctx)
	node, err := database.Reader.GetMediaNodeByID(ctx, nodeID)
	if err == nil {
		err = RefreshNodeAfterInPlaceWrite(ctx, database, guard, node)
	}
	if err == nil {
		return
	}
	log.Error("pipeline: post-write fallback refresh failed; node row is stale, marking for re-probe", "nodeID", nodeID, "err", err)

	qctx, cancel := context.WithTimeout(ctx, InheritWriteTimeout)
	defer cancel()
	if err := database.InTx(qctx, func(q *sqlcgen.Queries) error {
		return q.UpdateMediaNodeProbeFingerprint(qctx, sqlcgen.UpdateMediaNodeProbeFingerprintParams{ID: nodeID})
	}); err != nil {
		log.Error("pipeline: could not mark node for re-probe", "nodeID", nodeID, "err", err)
	}
}
