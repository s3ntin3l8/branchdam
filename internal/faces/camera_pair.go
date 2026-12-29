package faces

import (
	"context"
	"database/sql"
	"errors"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// A camera's RAW+JPEG shot is analysed once: ListFaceScanCandidates leaves
// out a RAW with an accepted CAMERA_PAIR edge, and it shows its JPEG's people
// (v_face_inheritance). retirePairedRawFaces drops what a RAW was given before
// that, so a person is not counted twice per shot. It waits until the still's
// own scan is done, keeps every face a person decided on, never takes the last
// face of a group a person named or hid, and works in one short writer
// transaction per batch, so it can be stopped and run again at any point.
func (w *Worker) retirePairedRawFaces(ctx context.Context, model string) error {
	var after int64
	var changed bool
	defer func() {
		if changed {
			w.notify()
		}
	}()
	list := func(q *sqlcgen.Queries) ([]sqlcgen.VFaceRawStill, error) {
		return q.ListFacePairLeftovers(ctx, sqlcgen.ListFacePairLeftoversParams{
			AfterID: after, Model: model, Lim: int64(w.batchSize),
		})
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		// A look on the reader first: a settled library takes no writer. A
		// RAW left with only faces that stay is listed again every pass.
		peek, err := list(w.db.Reader)
		if err != nil || len(peek) == 0 {
			return err
		}
		todo := false
		for _, p := range peek {
			if todo, err = hasRetirable(ctx, w.db.Reader, p.RawID); err != nil {
				return err
			}
			if todo {
				break
			}
		}
		next := peek[len(peek)-1].RawID
		if todo {
			var removed []int64
			kept := map[int64]int{}
			// Listed again on the writer, so a pair rejected meanwhile is
			// not touched.
			if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
				rows, err := list(q)
				if err != nil {
					return err
				}
				for _, p := range rows {
					gone, n, err := retireRawFacesTx(ctx, q, p.RawID)
					if err != nil {
						return err
					}
					removed = append(removed, gone...)
					if n > 0 {
						kept[p.RawID] = n
					}
				}
				if len(removed) > 0 {
					bumpClusterGen()
					if _, err := reapEmptyClusters(ctx, q); err != nil {
						return err
					}
				}
				for _, p := range rows {
					if err := refreshPairPeopleTx(ctx, q, p.RawID, p.StillID); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				return err
			}
			changed = true
			if w.crops != nil {
				if err := w.crops.Delete(removed...); err != nil {
					w.log.Warn("faces: delete crops", "err", err)
				}
			}
			if len(removed) > 0 {
				w.log.Info("faces: retired faces on RAWs their JPEG covers", "faces", len(removed))
			}
			for id, n := range kept {
				w.log.Debug("faces: kept faces on a paired RAW", "node", id, "kept", n)
			}
		}
		if len(peek) < w.batchSize {
			return nil
		}
		after = next
	}
}

// keptRawFaces returns the faces of a node a person decided on: named,
// confirmed, moved, rejected, or answered a suggested name for.
func keptRawFaces(ctx context.Context, q *sqlcgen.Queries, nodeID int64) (map[int64]bool, []sqlcgen.ListFaceAppearanceOwnershipForNodeRow, error) {
	decided, rows, err := humanDecided(ctx, q, nodeID)
	if err != nil {
		return nil, nil, err
	}
	reviewed, err := q.ListFaceAppearancesWithReviewedSuggestion(ctx, nodeID)
	if err != nil {
		return nil, nil, err
	}
	for _, id := range reviewed {
		decided[id] = true
	}
	return decided, rows, nil
}

// orphans reports whether removing face r of node would leave a group a
// person named or hid without any face.
func orphans(ctx context.Context, q *sqlcgen.Queries, node int64, r sqlcgen.ListFaceAppearanceOwnershipForNodeRow) (bool, error) {
	if !r.ClusterID.Valid || !counted(r.State) {
		return false, nil
	}
	held, err := q.IsFaceClusterHeldOnlyByNode(ctx, sqlcgen.IsFaceClusterHeldOnlyByNodeParams{
		ClusterID: r.ClusterID.Int64, NodeID: node,
	})
	return held == 1, err
}

// hasRetirable reports whether retireRawFacesTx would change anything.
func hasRetirable(ctx context.Context, q *sqlcgen.Queries, nodeID int64) (bool, error) {
	if _, err := q.GetFaceScanState(ctx, nodeID); err == nil {
		return true, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	decided, rows, err := keptRawFaces(ctx, q, nodeID)
	if err != nil {
		return false, err
	}
	for _, r := range rows {
		if decided[r.ID] {
			continue
		}
		keep, err := orphans(ctx, q, nodeID, r)
		if err != nil || !keep {
			return !keep, err
		}
	}
	return false, nil
}

// retireRawFacesTx removes a paired RAW's automatic faces and its scan state
// (so it is scanned again if the pair ends), and returns the removed ids and
// how many faces stay.
func retireRawFacesTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64) (removed []int64, kept int, err error) {
	decided, rows, err := keptRawFaces(ctx, q, nodeID)
	if err != nil {
		return nil, 0, err
	}
	for _, r := range rows {
		keep := decided[r.ID]
		if !keep {
			// Asked after the earlier removals, so the last face stays.
			if keep, err = orphans(ctx, q, nodeID, r); err != nil {
				return nil, 0, err
			}
		}
		if keep {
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
	return removed, kept, nil
}

// refreshPairPeopleTx brings node_people in line for one RAW and what its
// still hands on to it and its proxies.
func refreshPairPeopleTx(ctx context.Context, q *sqlcgen.Queries, rawID, stillID int64) error {
	if _, err := q.DeleteStaleFacePeopleForNode(ctx, rawID); err != nil {
		return err
	}
	if _, err := q.InsertMissingFacePeopleForNode(ctx, rawID); err != nil {
		return err
	}
	for _, master := range []int64{rawID, stillID} {
		if _, err := q.DeleteStaleFacesProxyPeopleForMaster(ctx, sql.NullInt64{Int64: master, Valid: true}); err != nil {
			return err
		}
		if _, err := q.InsertMissingFacesProxyPeopleForMaster(ctx, master); err != nil {
			return err
		}
	}
	return nil
}
