package smartsearch

import (
	"context"
	"fmt"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/tags"
)

// removeFrameSetVectors drops the vectors, scan state, quality scores and
// rule tags stored for the frames (not the first frame) of a timelapse or
// panorama set: a frame can be embedded before its set exists. The index
// must already hold model. Without a scan state the node is a candidate
// again if it leaves its set.
func (w *Worker) removeFrameSetVectors(ctx context.Context, model string) error {
	var after int64
	var changed bool
	defer func() {
		if changed {
			w.notify()
		}
	}()
	list := func(q *sqlcgen.Queries) ([]int64, error) {
		return q.ListClipFrameSetLeftovers(ctx, sqlcgen.ListClipFrameSetLeftoversParams{
			AfterID: after, Lim: int64(w.batchSize),
		})
	}
	for {
		// A look on the reader first: a settled library takes no writer.
		peek, err := list(w.db.Reader)
		if err != nil {
			return fmt.Errorf("list frame set leftovers: %w", err)
		}
		if len(peek) == 0 {
			return nil
		}
		var ids []int64
		// Listed again on the writer, so a node that left its set meanwhile
		// is not touched.
		if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
			if ids, err = list(q); err != nil {
				return err
			}
			for _, id := range ids {
				if err := removeNodeScanTx(ctx, q, id); err != nil {
					return fmt.Errorf("node %d: %w", id, err)
				}
			}
			return nil
		}); err != nil {
			return fmt.Errorf("remove frame set vectors: %w", err)
		}
		for _, id := range ids {
			if w.idx != nil {
				if err := w.idx.Set(model, id, nil); err != nil {
					return fmt.Errorf("node %d: drop from index: %w", id, err)
				}
			}
		}
		changed = changed || len(ids) > 0
		if len(ids) < w.batchSize {
			return nil
		}
		after = ids[len(ids)-1]
	}
}

// removeNodeScanTx removes everything a scan of node stored.
func removeNodeScanTx(ctx context.Context, q *sqlcgen.Queries, node int64) error {
	if err := removeNodeVectorsTx(ctx, q, node); err != nil {
		return err
	}
	_, err := tags.SetAutoTx(ctx, q, []int64{node}, nil)
	return err
}

// removeNodeVectorsTx is removeNodeScanTx keeping the node's rule tags.
func removeNodeVectorsTx(ctx context.Context, q *sqlcgen.Queries, node int64) error {
	if err := q.DeleteClipFramesForNode(ctx, node); err != nil {
		return err
	}
	if err := q.DeleteClipScanState(ctx, node); err != nil {
		return err
	}
	for _, key := range []string{
		keySharpness, keyExposureMean, keyClippedPct, keyFaceScore,
		keyQualityScore, keyQualityAttempts, keyQualityVersion,
	} {
		if err := q.DeleteNodeMetadataKey(ctx, sqlcgen.DeleteNodeMetadataKeyParams{
			NodeID: node, Source: qualitySource, Key: key,
		}); err != nil {
			return err
		}
	}
	return nil
}
