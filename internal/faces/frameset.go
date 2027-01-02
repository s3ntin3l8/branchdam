package faces

import (
	"context"
	"database/sql"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// humanDecided returns the ids of a node's faces a person decided on: named,
// confirmed or moved to a person, or said to be "not" someone.
func humanDecided(ctx context.Context, q *sqlcgen.Queries, nodeID int64) (map[int64]bool, []sqlcgen.ListFaceAppearanceOwnershipForNodeRow, error) {
	rows, err := q.ListFaceAppearanceOwnershipForNode(ctx, nodeID)
	if err != nil {
		return nil, nil, err
	}
	rejections, err := q.ListFaceRejectionsForNode(ctx, nodeID)
	if err != nil {
		return nil, nil, err
	}
	decided := map[int64]bool{}
	for _, r := range rejections {
		decided[r.AppearanceID] = true
	}
	for _, r := range rows {
		if r.MovedByHand != 0 || r.AssignedBy == (sql.NullString{String: "user", Valid: true}) {
			decided[r.ID] = true
		}
	}
	return decided, rows, nil
}

// removeFrameSetFaces drops what earlier scans stored for members of a
// timelapse or panorama set: a frame can be scanned before its set exists.
// Faces a person decided on are kept.
func (w *Worker) removeFrameSetFaces(ctx context.Context) error {
	var after int64
	var changed bool
	defer func() {
		if changed {
			w.notify()
		}
	}()
	list := func(q *sqlcgen.Queries) ([]int64, error) {
		return q.ListFaceFrameSetLeftovers(ctx, sqlcgen.ListFaceFrameSetLeftoversParams{
			AfterID: after, Lim: int64(w.batchSize),
		})
	}
	for {
		// A look on the reader first: a settled library takes no writer.
		peek, err := list(w.db.Reader)
		if err != nil || len(peek) == 0 {
			return err
		}
		var ids, removed []int64
		kept := map[int64]int{}
		// Listed again on the writer, so a node that left its set meanwhile
		// is not touched.
		if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
			if ids, err = list(q); err != nil {
				return err
			}
			for _, id := range ids {
				gone, n, err := removeAutoAppearancesTx(ctx, q, id)
				if err != nil {
					return err
				}
				removed = append(removed, gone...)
				if n > 0 {
					kept[id] = n
				}
			}
			return nil
		}); err != nil {
			return err
		}
		changed = changed || len(ids) > 0
		if w.crops != nil {
			if err := w.crops.Delete(removed...); err != nil {
				w.log.Warn("faces: delete crops", "err", err)
			}
		}
		for _, id := range ids {
			if kept[id] > 0 {
				w.log.Info("faces: kept faces a person decided on, on a frame set member", "node", id, "kept", kept[id])
			}
		}
		if len(ids) < w.batchSize {
			return nil
		}
		after = ids[len(ids)-1]
	}
}

// removeAutoAppearancesTx removes a node's scan state and every face no
// person decided on, and returns the removed ids and how many faces stay.
// Removing the scan state makes the node a candidate again if it leaves
// its set.
func removeAutoAppearancesTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64) (removed []int64, kept int, err error) {
	bumpClusterGen()
	decided, rows, err := humanDecided(ctx, q, nodeID)
	if err != nil {
		return nil, 0, err
	}
	for _, r := range rows {
		if decided[r.ID] {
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

// rescanKeepingDecidedTx is RescanTx for a node that has been in a frame
// set: leaving the set rescans it, which must not replace the faces that
// were kept while it was in. Each kept face absorbs its best matching track.
// added stays index-aligned with tracks; an absorbed track holds the id of the kept face that took it.
func rescanKeepingDecidedTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64, tracks []Track, model string, autoAssign float64) (removed, added []int64, err error) {
	bumpClusterGen()
	decided, rows, err := humanDecided(ctx, q, nodeID)
	if err != nil {
		return nil, nil, err
	}
	absorbed := map[int]bool{}
	kept := map[int64]int{}
	for _, r := range rows {
		if !decided[r.ID] {
			continue
		}
		emb, err := Decode(r.Embedding)
		if err != nil {
			return nil, nil, err
		}
		best, bestSim := -1, TrackSimilarity
		for i := range tracks {
			if sim := emb.Dot(tracks[i].Embedding()); !absorbed[i] && sim >= bestSim {
				best, bestSim = i, sim
			}
		}
		if best >= 0 {
			absorbed[best] = true
			kept[r.ID] = best
		}
	}
	// A kept face takes the sightings of the track it absorbed, so seenMs and
	// the recorded sample step describe the same scan.
	for id, i := range kept {
		t := tracks[i]
		if err := q.DeleteFaceAppearanceFrames(ctx, id); err != nil {
			return nil, nil, err
		}
		for _, sg := range t.Sightings {
			if err := q.InsertFaceAppearanceFrame(ctx, sqlcgen.InsertFaceAppearanceFrameParams{
				AppearanceID: id, FrameMs: sg.Ms,
				X1: sg.Box.X1, Y1: sg.Box.Y1, X2: sg.Box.X2, Y2: sg.Box.Y2, Score: sg.Score,
			}); err != nil {
				return nil, nil, err
			}
		}
		if err := q.UpdateFaceAppearanceSpan(ctx, sqlcgen.UpdateFaceAppearanceSpanParams{
			ID: id, FirstMs: t.FirstMs, LastMs: t.LastMs, Frames: int64(t.Frames),
			BestFrameMs: t.BestMs, BestScore: t.BestScore,
			X1: t.BestBox.X1, Y1: t.BestBox.Y1, X2: t.BestBox.X2, Y2: t.BestBox.Y2,
		}); err != nil {
			return nil, nil, err
		}
	}
	// A kept face that found no track keeps its old span, but its sightings
	// were sampled at the previous spacing while sample_step_ms moves to the
	// new one: drop them so seenMs is omitted rather than misreported.
	for _, r := range rows {
		if _, ok := kept[r.ID]; ok || !decided[r.ID] {
			continue
		}
		if err := q.DeleteFaceAppearanceFrames(ctx, r.ID); err != nil {
			return nil, nil, err
		}
	}
	var fresh []Track
	var at []int
	for i := range tracks {
		if !absorbed[i] {
			fresh, at = append(fresh, tracks[i]), append(at, i)
		}
	}
	clusters, err := loadClustersForRescan(ctx, q, nodeID)
	if err != nil {
		return nil, nil, err
	}
	rejected, err := carriedRejections(ctx, q, nodeID, fresh)
	if err != nil {
		return nil, nil, err
	}
	for _, r := range rows {
		if decided[r.ID] {
			continue
		}
		if err := removeAppearanceTx(ctx, q, r.ID, r.ClusterID, r.Embedding, r.State); err != nil {
			return nil, nil, err
		}
		removed = append(removed, r.ID)
	}
	ids, _, err := saveTracksDetailTx(ctx, q, nodeID, fresh, model, autoAssign, clusters, rejected, nil, true)
	if err != nil {
		return nil, nil, err
	}
	added = make([]int64, len(tracks))
	for k, id := range ids {
		added[at[k]] = id
	}
	// An absorbed track reports the kept face it refreshed, so the caller
	// rewrites that face's crop from the new best frame.
	for id, i := range kept {
		added[i] = id
	}
	return removed, added, nil
}
