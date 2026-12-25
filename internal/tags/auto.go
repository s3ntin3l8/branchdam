package tags

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// AutoTag is one machine tag a node should hold (source auto).
type AutoTag struct {
	Confidence float64
	Model      string
}

// SetAutoTx makes the auto rows of nodeIDs exactly want (node -> tag ->
// AutoTag; a node missing from want loses all its auto rows), then
// re-derives the lineage rows of every changed node and the nodes below
// it, so an auto tag reaches proxies in the same transaction. A tag held
// by a higher source (user, assistant, catalog, embedded) is left alone, a hidden
// tag is never written (UpsertAutoTag), and an unchanged row costs no
// write. It reports whether any row changed.
func SetAutoTx(ctx context.Context, q *sqlcgen.Queries, nodeIDs []int64, want map[int64]map[string]AutoTag) (bool, error) {
	if len(nodeIDs) == 0 {
		return false, nil
	}
	ids, err := json.Marshal(nodeIDs)
	if err != nil {
		return false, err
	}
	sources, err := q.ListNodeTagSources(ctx, string(ids))
	if err != nil {
		return false, err
	}
	autos, err := q.ListAutoTagsIn(ctx, string(ids))
	if err != nil {
		return false, err
	}
	higher := make(map[lineageKey]bool, len(sources))
	for _, row := range sources {
		switch row.Source {
		case "user", "assistant", "catalog", "embedded":
			higher[lineageKey{row.NodeID, row.Tag}] = true
		}
	}
	have := make(map[lineageKey]AutoTag, len(autos))
	var changed []int64
	for _, row := range autos {
		key := lineageKey{row.NodeID, row.Tag}
		if _, ok := want[row.NodeID][row.Tag]; ok {
			have[key] = AutoTag{Confidence: row.Confidence.Float64, Model: row.Model.String}
			continue
		}
		if err := q.DeleteAutoTag(ctx, sqlcgen.DeleteAutoTagParams{NodeID: row.NodeID, Tag: row.Tag}); err != nil {
			return false, err
		}
		if err := dirty.MarkTx(ctx, q, row.NodeID); err != nil {
			return false, err
		}
		changed = append(changed, row.NodeID)
	}
	var system int64
	for _, id := range nodeIDs {
		tagNames := make([]string, 0, len(want[id]))
		for tag := range want[id] {
			tagNames = append(tagNames, tag)
		}
		slices.Sort(tagNames) // deterministic insert order, so ids are too
		for _, tag := range tagNames {
			key := lineageKey{id, tag}
			if higher[key] {
				continue
			}
			at := want[id][tag]
			if cur, ok := have[key]; ok && cur == at {
				continue
			}
			if system == 0 {
				if system, err = systemUserID(ctx, q); err != nil {
					return false, err
				}
			}
			n, err := q.UpsertAutoTag(ctx, sqlcgen.UpsertAutoTagParams{
				NodeID: id, Tag: tag, CreatedByUserID: system, Confidence: at.Confidence, Model: at.Model,
			})
			if err != nil {
				return false, err
			}
			// 0 when the tag is hidden on the node.
			if n > 0 {
				if err := dirty.MarkTx(ctx, q, id); err != nil {
					return false, err
				}
				changed = append(changed, id)
			}
		}
	}
	if len(changed) == 0 {
		return false, nil
	}
	slices.Sort(changed)
	if _, err := refreshLineageBelowTx(ctx, q, slices.Compact(changed)); err != nil {
		return false, err
	}
	return true, nil
}
