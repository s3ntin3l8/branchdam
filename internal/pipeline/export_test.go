package pipeline

import (
	"context"
	"log/slog"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// TrashAsset is TrashAssetQueueRemovals without queueing device removals.
func TrashAsset(ctx context.Context, database *db.DB, guard *storage.Guard, log *slog.Logger, nodeID int64, keepExports bool) (sqlcgen.MediaNode, error) {
	return TrashAssetQueueRemovals(ctx, database, guard, log, nodeID, keepExports, false)
}

// TrashCopyGone is trashCopyGone with the production root-presence check.
func TrashCopyGone(guard *storage.Guard, filePath, nodeUUID string) bool {
	return trashCopyGone(guard, filePath, nodeUUID, rootPresent)
}

// moveToTrash is moveToTrashLogged without a move log.
func moveToTrash(guard *storage.Guard, rootPath, filePath, nodeUUID string, log *slog.Logger) error {
	return moveToTrashLogged(guard, rootPath, filePath, nodeUUID, log, nil)
}

// SetWatchFn substitutes the filesystem watch the supervisor drives.
func SetWatchFn(w *WatcherSupervisor, fn indexer.WatchFunc) { w.watchFn = fn }
