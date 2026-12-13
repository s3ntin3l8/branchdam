package ocr

import (
	"context"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// removeFrameSetText drops the lines, scan state and slate proposal stored
// for members of a timelapse or panorama set: a frame can be read before its
// set exists. Without a scan state the node is a candidate again if it
// leaves its set.
func (w *Worker) removeFrameSetText(ctx context.Context) error {
	var after int64
	var changed bool
	defer func() {
		if changed {
			w.notify()
		}
	}()
	list := func(q *sqlcgen.Queries) ([]int64, error) {
		return q.ListOcrFrameSetLeftovers(ctx, sqlcgen.ListOcrFrameSetLeftoversParams{
			AfterID: after, Lim: int64(w.batchSize),
		})
	}
	for {
		// A look on the reader first: a settled library takes no writer.
		peek, err := list(w.db.Reader)
		if err != nil || len(peek) == 0 {
			return err
		}
		var ids []int64
		// Listed again on the writer, so a node that left its set meanwhile
		// is not touched.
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
				// No lines: removes the Scene/Take proposal.
				if err := w.proposeSlate(ctx, q, id, nil); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		changed = changed || len(ids) > 0
		if len(ids) < w.batchSize {
			return nil
		}
		after = ids[len(ids)-1]
	}
}
