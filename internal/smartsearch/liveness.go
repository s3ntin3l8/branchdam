package smartsearch

import (
	"context"
	"fmt"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// syncLiveIndex drops the index entries of nodes that are no longer live
// (trashed, missing, archived or superseded) and loads the stored vectors of
// live nodes the index lacks (a restored node). The stored rows are never
// touched. The index must already hold model.
func (w *Worker) syncLiveIndex(ctx context.Context, model string) error {
	if w.idx == nil {
		return nil
	}
	// Indexed ids first: only the worker adds to the index, so every one of
	// them existed before the live list is read.
	indexed := w.idx.NodeIDs()
	liveIDs, err := w.db.Reader.ListLiveClipNodeIDs(ctx)
	if err != nil {
		return fmt.Errorf("list live nodes: %w", err)
	}
	live := make(map[int64]bool, len(liveIDs))
	for _, id := range liveIDs {
		live[id] = true
	}
	for _, id := range indexed {
		if live[id] {
			continue
		}
		if err := w.idx.Set(model, id, nil); err != nil {
			return fmt.Errorf("node %d: drop from index: %w", id, err)
		}
	}
	stored, err := w.db.Reader.ListLiveClipFrameNodeIDs(ctx, model)
	if err != nil {
		return fmt.Errorf("list nodes with stored vectors: %w", err)
	}
	restored := 0
	// A rule may have changed while a restored node was out of the index.
	// Deferred: a later node's read error must not lose the sweep.
	defer func() {
		if restored > 0 {
			w.ruleGen.Add(1)
		}
	}()
	for _, id := range stored {
		if w.idx.Has(id) {
			continue
		}
		rows, err := w.db.Reader.ListClipFramesForNode(ctx, sqlcgen.ListClipFramesForNodeParams{NodeID: id, Model: model})
		if err != nil {
			return fmt.Errorf("node %d: load stored vectors: %w", id, err)
		}
		page := make([]sqlcgen.ListClipFramesPageRow, len(rows))
		for i, r := range rows {
			page[i] = sqlcgen.ListClipFramesPageRow(r)
		}
		w.stage(w.idx, model, page)
		if w.idx.Has(id) {
			restored++
		}
	}
	return nil
}
