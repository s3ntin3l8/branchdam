package settings

import (
	"context"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// ApplyStorageLocationOverride runs ApplyStorageLocationOverrideTx in its own
// transaction.
func ApplyStorageLocationOverride(ctx context.Context, database *db.DB, rootPath string, set map[string]any, unset []string, actor string) error {
	return database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return ApplyStorageLocationOverrideTx(ctx, q, rootPath, set, unset, actor)
	})
}
