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
	for {
		ids, err := w.db.Reader.ListOcrFrameSetLeftovers(ctx, sqlcgen.ListOcrFrameSetLeftoversParams{
			AfterID: after, Lim: int64(w.batchSize),
		})
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
				if err := q.DeleteOcrLines(ctx, id); err != nil {
					return err
				}
				if err := q.DeleteOcrScan(ctx, id); err != nil {
					return err
				}
				// No lines: removes the Scene/Take proposal.
				return w.proposeSlate(ctx, q, id, nil)
			}); err != nil {
				return err
			}
			changed = true
		}
		if len(ids) < w.batchSize {
			return nil
		}
		after = ids[len(ids)-1]
	}
}
