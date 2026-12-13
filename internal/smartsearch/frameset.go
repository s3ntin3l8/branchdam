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
	for {
		ids, err := w.db.Reader.ListClipFrameSetLeftovers(ctx, sqlcgen.ListClipFrameSetLeftoversParams{
			AfterID: after, Lim: int64(w.batchSize),
		})
		if err != nil {
			return fmt.Errorf("list frame set leftovers: %w", err)
		}
		for _, id := range ids {
			if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
				return removeNodeScanTx(ctx, q, id)
			}); err != nil {
				return fmt.Errorf("node %d: remove frame set vectors: %w", id, err)
			}
			if w.idx != nil {
				if err := w.idx.Set(model, id, nil); err != nil {
					return fmt.Errorf("node %d: drop from index: %w", id, err)
				}
			}
			changed = true
		}
		if len(ids) < w.batchSize {
			return nil
		}
		after = ids[len(ids)-1]
	}
}

// removeNodeScanTx removes everything a scan of node stored.
func removeNodeScanTx(ctx context.Context, q *sqlcgen.Queries, node int64) error {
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
	_, err := tags.SetAutoTx(ctx, q, []int64{node}, nil)
	return err
}
