package db

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/naming"
)

const filenameStemBatchSize = 256

// BackfillFilenameStems recomputes stored stems in ID order. Reads and
// normalization run outside the writer transaction. Each committed batch
// survives cancellation and a later run skips the rows it already corrected.
func (d *DB) BackfillFilenameStems(ctx context.Context) (int64, error) {
	var afterID, updated int64
	for {
		rows, err := d.Reader.ListFilenameStemsForBackfill(ctx, sqlcgen.ListFilenameStemsForBackfillParams{
			AfterID:   afterID,
			BatchSize: filenameStemBatchSize,
		})
		if err != nil {
			return updated, fmt.Errorf("list filename stems after node %d: %w", afterID, err)
		}
		if len(rows) == 0 {
			return updated, nil
		}
		afterID = rows[len(rows)-1].ID

		var changes []sqlcgen.UpdateBackfilledFilenameStemParams
		for _, row := range rows {
			if stem := naming.Stem(row.FileName); stem != row.FilenameStem.String {
				changes = append(changes, sqlcgen.UpdateBackfilledFilenameStemParams{
					ID:       row.ID,
					FileName: row.FileName,
					OldStem:  row.FilenameStem,
					NewStem:  sql.NullString{String: stem, Valid: true},
				})
			}
		}
		if len(changes) == 0 {
			continue
		}

		n, err := d.InTxResult(ctx, func(q *sqlcgen.Queries) (int64, error) {
			var written int64
			for _, change := range changes {
				n, err := q.UpdateBackfilledFilenameStem(ctx, change)
				if err != nil {
					return 0, fmt.Errorf("update filename stem for node %d: %w", change.ID, err)
				}
				written += n
			}
			return written, nil
		})
		if err != nil {
			return updated, err
		}
		updated += n
	}
}
