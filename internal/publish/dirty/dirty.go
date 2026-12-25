// Package dirty marks the files whose publish decision a write may have
// changed (docs/curation.md 3.5). It is a leaf package so that every writer
// can call it, including the ones internal/publish imports.
package dirty

import (
	"context"
	"fmt"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// MarkTx adds nodeIDs to publish_dirty in the caller's writer transaction, so
// a rollback leaves no mark. The reconciler expands a node to its group, so a
// caller passes only the nodes it changed (both ends of an edge). A write
// that changes nothing must not call it. While publishing is off the worker
// drops the marks, and it makes a full pass once publishing is on.
//
// Signals that are deliberately NOT marked, although a rule may filter on
// them: faces and people, places and location suggestions, transcripts, and
// with them OCR text, summaries, smart search vectors, quality scores,
// capture time and camera corrections, and other probed metadata. The
// reconciler's daily full pass covers them.
func MarkTx(ctx context.Context, q *sqlcgen.Queries, nodeIDs ...int64) error {
	for _, id := range nodeIDs {
		if err := q.MarkPublishDirty(ctx, id); err != nil {
			return fmt.Errorf("mark publish group of node %d dirty: %w", id, err)
		}
	}
	return nil
}
