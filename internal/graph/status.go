package graph

import (
	"context"
	"fmt"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// RecomputeStatusFromPersistedEdges re-derives nodeID's graph_status from ALL
// of its current live parent edges (ListEdgesByTarget), not just whichever
// one edge a caller just touched -- a single edge decision says nothing by
// itself about whether the node overall is linked.
//
// Engine.ResolveAndCommit uses this too, right after upserting a pass's
// edges (they are visible in the same tx): deriving status from only the
// edges a single pass emitted let a weak extra candidate downgrade an
// already-LINKED node to NEEDS_REVIEW. It is also called by anything that
// mutates an edge's review_state outside of Engine's own resolve pass --
// httpapi's confirm/reject/manual-edge handlers and internal/agent's
// applyEdgeAttached.
//
// Precedence mirrors Engine.ResolveAndCommit's LINKED/NEEDS_REVIEW rule (an
// AUTO_ACCEPTED or CONFIRMED edge wins outright; a REJECTED edge is never
// enough on its own to justify NEEDS_REVIEW), extended with the
// no-edges-left case when retiring a reverse audio companion edge. If every
// edge is REJECTED or the node has none, its status reverts to UNLINKED.
func RecomputeStatusFromPersistedEdges(ctx context.Context, q *sqlcgen.Queries, nodeID int64) error {
	edges, err := q.ListEdgesByTarget(ctx, nodeID)
	if err != nil {
		return fmt.Errorf("list edges for graph_status recompute: %w", err)
	}
	status := "UNLINKED"
	for _, e := range edges {
		if e.ReviewState == "AUTO_ACCEPTED" || e.ReviewState == "CONFIRMED" {
			status = "LINKED"
			break
		}
		if e.ReviewState != "REJECTED" {
			status = "NEEDS_REVIEW"
		}
	}
	return q.UpdateMediaNodeGraphStatus(ctx, sqlcgen.UpdateMediaNodeGraphStatusParams{ID: nodeID, GraphStatus: status})
}
