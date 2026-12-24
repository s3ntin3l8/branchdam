package pairing

import (
	"context"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// withTx runs fn inside the writer pool's single transaction, for tests that
// need to insert rows with constraints the public API doesn't cover (e.g.
// deliberately creating a duplicate agent_id to verify the UNIQUE constraint).
func (s *Service) withTx(ctx context.Context, fn func(*sqlcgen.Queries) error) error {
	return s.db.InTx(ctx, fn)
}
