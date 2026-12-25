package db

import (
	"context"
	"database/sql"
	"errors"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// RequeueFailedAgentEventsTx puts FAILED agent events (all of them, or the one
// with id) back to PENDING and returns how many. Superseded events stay FAILED
// (see IsAgentEventSuperseded). q must be a writer transaction (DB.InTx).
func RequeueFailedAgentEventsTx(ctx context.Context, q *sqlcgen.Queries, id sql.NullInt64) (int64, error) {
	ids := []int64{id.Int64}
	if !id.Valid {
		var err error
		if ids, err = q.ListFailedAgentEventIDs(ctx); err != nil {
			return 0, err
		}
	}
	var requeued int64
	for _, id := range ids {
		superseded, err := q.IsAgentEventSuperseded(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if superseded != 0 {
			continue
		}
		n, err := q.RequeueFailedAgentEvent(ctx, id)
		if err != nil {
			return 0, err
		}
		requeued += n
	}
	return requeued, nil
}
