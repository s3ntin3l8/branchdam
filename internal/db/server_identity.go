package db

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// ensureServerID gives a database its serverId on first open and leaves an
// existing one alone. It runs from Open rather than from the migration so
// that databases seeded from the test template still get distinct ids.
func (d *DB) ensureServerID(ctx context.Context) error {
	id, err := uuid.NewRandom()
	if err != nil {
		return fmt.Errorf("mint server id: %w", err)
	}
	if err := d.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.EnsureServerID(ctx, id.String())
	}); err != nil {
		return fmt.Errorf("store server id: %w", err)
	}
	return nil
}
