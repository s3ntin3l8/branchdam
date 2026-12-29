package smartsearch

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/tags"
)

// A camera's RAW+JPEG shot is embedded once: the RAW is no candidate and is
// searched through its JPEG's vectors (v_clip_inheritance). syncCameraPairs
// drops what a RAW got before that, once the still is embedded, and gives the
// RAW the still's quality rows so sorting, filtering and the detail page keep
// working. Both
// run in one short writer transaction per batch and can be stopped and run
// again at any point. The index must already hold model.
func (w *Worker) syncCameraPairs(ctx context.Context, model string) error {
	removed, err := w.removePairedRawVectors(ctx, model)
	if err != nil {
		return fmt.Errorf("remove paired RAW vectors: %w", err)
	}
	copied, err := w.copyPairQuality(ctx)
	if err != nil {
		return fmt.Errorf("copy paired quality: %w", err)
	}
	if removed || copied {
		// Tag rules reach a paired RAW through its still (pairRuleTags).
		w.ruleGen.Add(1)
		w.notify()
	}
	return nil
}

func (w *Worker) removePairedRawVectors(ctx context.Context, model string) (bool, error) {
	var after int64
	var changed bool
	list := func(q *sqlcgen.Queries) ([]int64, error) {
		return q.ListClipPairLeftovers(ctx, sqlcgen.ListClipPairLeftoversParams{
			AfterID: after, Model: model, Version: EmbedVersion, Lim: int64(w.batchSize),
		})
	}
	for {
		if err := ctx.Err(); err != nil {
			return changed, err
		}
		// A look on the reader first: a settled library takes no writer.
		peek, err := list(w.db.Reader)
		if err != nil || len(peek) == 0 {
			return changed, err
		}
		var ids []int64
		// Listed again on the writer, so a pair rejected meanwhile is not
		// touched.
		if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
			if ids, err = list(q); err != nil {
				return err
			}
			for _, id := range ids {
				if err := removeNodeVectorsTx(ctx, q, id); err != nil {
					return fmt.Errorf("node %d: %w", id, err)
				}
			}
			return nil
		}); err != nil {
			return changed, err
		}
		for _, id := range ids {
			if w.idx != nil {
				if err := w.idx.Set(model, id, nil); err != nil {
					return changed, fmt.Errorf("node %d: drop from index: %w", id, err)
				}
			}
		}
		changed = changed || len(ids) > 0
		if len(peek) < w.batchSize {
			return changed, nil
		}
		after = peek[len(peek)-1]
	}
}

func (w *Worker) copyPairQuality(ctx context.Context) (bool, error) {
	var after int64
	var changed bool
	list := func(q *sqlcgen.Queries) ([]sqlcgen.VClipRawStill, error) {
		return q.ListClipPairQualityStale(ctx, sqlcgen.ListClipPairQualityStaleParams{
			AfterID: after, Lim: int64(w.batchSize),
		})
	}
	for {
		if err := ctx.Err(); err != nil {
			return changed, err
		}
		peek, err := list(w.db.Reader)
		if err != nil || len(peek) == 0 {
			return changed, err
		}
		var copied int
		if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			rows, err := list(q)
			if err != nil {
				return err
			}
			copied = len(rows)
			for _, r := range rows {
				if err := q.DeleteClipPairQuality(ctx, r.RawID); err != nil {
					return err
				}
				if err := q.CopyClipPairQuality(ctx, sqlcgen.CopyClipPairQualityParams(r)); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return changed, err
		}
		changed = changed || copied > 0
		if len(peek) < w.batchSize {
			return changed, nil
		}
		after = peek[len(peek)-1].RawID
	}
}

// finishPass lets stills embedded in this pass cover their RAWs, and the
// tag rules follow them there.
func (w *Worker) finishPass(ctx context.Context, enc Encoder, model string) error {
	if err := w.syncCameraPairs(ctx, model); err != nil {
		return err
	}
	return w.maybeSweep(ctx, enc, model)
}

// pairRuleTags gives each paired RAW without vectors of its own the tags the
// rules assign its still, adding it to want and returning the ids it added.
// stills is the set of nodes want was scored for.
func (w *Worker) pairRuleTags(ctx context.Context, want map[int64]map[string]tags.AutoTag, stills []int64) ([]int64, error) {
	pairs, err := w.db.Reader.ListClipRawStills(ctx)
	if err != nil {
		return nil, fmt.Errorf("list camera pairs: %w", err)
	}
	var raws []int64
	for _, p := range pairs {
		if _, ok := slices.BinarySearch(stills, p.StillID); !ok || w.idx.Has(p.RawID) {
			continue
		}
		if t := want[p.StillID]; t != nil {
			want[p.RawID] = maps.Clone(t)
		}
		raws = append(raws, p.RawID)
	}
	return raws, nil
}
