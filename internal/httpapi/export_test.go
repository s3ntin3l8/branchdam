package httpapi

import (
	"context"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/settings"
)

// applyStorageLocationOverride writes a storage-location override in its own
// transaction.
func applyStorageLocationOverride(ctx context.Context, database *db.DB, rootPath string, set map[string]any, unset []string, actor string) error {
	return database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return settings.ApplyStorageLocationOverrideTx(ctx, q, rootPath, set, unset, actor)
	})
}
