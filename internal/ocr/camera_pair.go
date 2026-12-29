package ocr

import (
	"context"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// removePairedRawText drops the lines and scan state a RAW got before its
// JPEG covered it (views of migration 00147), once the still's own scan is
// done. Without a scan state the RAW is a candidate again if the pair ends.
// A Scene/Take proposal read from the RAW stays: it is the same picture.
func (w *Worker) removePairedRawText(ctx context.Context) error {
	var after int64
	var changed bool
	defer func() {
		if changed {
			w.notify()
		}
	}()
	list := func(q *sqlcgen.Queries) ([]int64, error) {
		return q.ListOcrPairLeftovers(ctx, sqlcgen.ListOcrPairLeftoversParams{
			AfterID: after, Lim: int64(w.batchSize),
		})
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		// A look on the reader first: a settled library takes no writer.
		peek, err := list(w.db.Reader)
		if err != nil || len(peek) == 0 {
			return err
		}
		var ids []int64
		// Listed again on the writer, so a pair rejected meanwhile is not
		// touched.
		if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
			if ids, err = list(q); err != nil {
				return err
			}
			for _, id := range ids {
				if err := q.DeleteOcrLines(ctx, id); err != nil {
					return err
				}
				if err := q.DeleteOcrScan(ctx, id); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		changed = changed || len(ids) > 0
		if len(peek) < w.batchSize {
			return nil
		}
		after = peek[len(peek)-1]
	}
}
