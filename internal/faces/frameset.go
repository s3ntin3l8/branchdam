package faces

import (
	"context"
	"database/sql"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// assignedByUser marks a face a person named, confirmed or moved.
const assignedByUser = "user"

// removeFrameSetFaces drops what earlier scans stored for members of a
// timelapse or panorama set: a frame can be scanned before its set exists.
// Faces a person named or confirmed are kept.
func (w *Worker) removeFrameSetFaces(ctx context.Context) error {
	var after int64
	var changed bool
	defer func() {
		if changed {
			w.notify()
		}
	}()
	for {
		ids, err := w.db.Reader.ListFaceFrameSetLeftovers(ctx, sqlcgen.ListFaceFrameSetLeftoversParams{
			AfterID: after, Lim: int64(w.batchSize),
		})
		if err != nil {
			return err
		}
		for _, id := range ids {
			var removed []int64
			var kept int
			if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
				removed, kept, err = removeAutoAppearancesTx(ctx, q, id)
				return err
			}); err != nil {
				return err
			}
			changed = true
			if w.crops != nil {
				if err := w.crops.Delete(removed...); err != nil {
					w.log.Warn("faces: delete crops", "err", err)
				}
			}
			if kept > 0 {
				w.log.Info("faces: kept named or confirmed faces on a frame set member", "node", id, "kept", kept)
			}
		}
		if len(ids) < w.batchSize {
			return nil
		}
		after = ids[len(ids)-1]
	}
}

// removeAutoAppearancesTx removes a node's scan state and every face no
// person assigned, and returns the removed ids and how many faces stay.
// Removing the scan state makes the node a candidate again if it leaves
// its set.
func removeAutoAppearancesTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64) (removed []int64, kept int, err error) {
	bumpClusterGen()
	rows, err := q.ListFaceAppearanceOwnershipForNode(ctx, nodeID)
	if err != nil {
		return nil, 0, err
	}
	for _, r := range rows {
		if r.AssignedBy == (sql.NullString{String: assignedByUser, Valid: true}) {
			kept++
			continue
		}
		if err := removeAppearanceTx(ctx, q, r.ID, r.ClusterID, r.Embedding, r.State); err != nil {
			return nil, 0, err
		}
		removed = append(removed, r.ID)
	}
	if _, err := q.DeleteFaceScanState(ctx, nodeID); err != nil {
		return nil, 0, err
	}
	return removed, kept, RefreshNodePeopleTx(ctx, q, nodeID)
}
