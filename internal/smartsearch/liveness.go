package smartsearch

import (
	"context"
	"encoding/json"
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
	// them existed before the liveness queries run.
	ids, err := json.Marshal(w.idx.NodeIDs())
	if err != nil {
		return fmt.Errorf("encode indexed node ids: %w", err)
	}
	gone, err := w.db.Reader.ListNonLiveClipNodeIDs(ctx, string(ids))
	if err != nil {
		return fmt.Errorf("list indexed nodes no longer live: %w", err)
	}
	for _, id := range gone {
		if err := w.idx.Set(model, id, nil); err != nil {
			return fmt.Errorf("node %d: drop from index: %w", id, err)
		}
	}
	restored := 0
	// A rule may have changed while a restored node was out of the index.
	// Deferred: a later page's read error must not lose the sweep.
	defer func() {
		if restored > 0 {
			w.ruleGen.Add(1)
		}
	}()
	var after int64
	for {
		rows, err := w.db.Reader.ListMissingClipFramesPage(ctx, sqlcgen.ListMissingClipFramesPageParams{
			Model: model, AfterNodeID: after, Indexed: string(ids), Lim: int64(w.loadNodes),
		})
		if err != nil {
			return fmt.Errorf("load stored vectors: %w", err)
		}
		if len(rows) == 0 {
			return nil
		}
		page := make([]sqlcgen.ListClipFramesPageRow, len(rows))
		for i, r := range rows {
			page[i] = sqlcgen.ListClipFramesPageRow(r)
		}
		w.stage(w.idx, model, page)
		for i, r := range page {
			if (i == 0 || page[i-1].NodeID != r.NodeID) && w.idx.Has(r.NodeID) {
				restored++
			}
		}
		after = rows[len(rows)-1].NodeID
	}
}
