package retire

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
)

// errKeep rolls an automatic trash back: the file stays listed for review.
var errKeep = errors.New("retire: a guard keeps this file for review")

// trashNew trashes the newly listed rejects, one transaction each. A file a
// guard or an error stops stays on the list. It returns what was trashed.
func trashNew(ctx context.Context, database *db.DB, cfg Config, p plan) []int64 {
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	var done []int64
	for _, id := range p.trash {
		if ctx.Err() != nil {
			break
		}
		took, err := trashOne(ctx, database, cfg, log, id, p.listed, done)
		switch {
		case err == nil:
			done = append(done, took...)
		case !errors.Is(err, errKeep):
			log.Warn("retire: automatic trash failed, the file stays listed", "nodeID", id, "err", err)
		}
	}
	return done
}

// trashOne runs the trash flow for one rejected file if its candidate is still
// open and every file the trash takes passes the guards (docs/curation.md
// 6.4). It is the ordinary trash: archive bytes stay where they are. A film in
// done, trashed earlier by this pass, still counts for its clips.
func trashOne(ctx context.Context, database *db.DB, cfg Config, log *slog.Logger, nodeID int64,
	listed map[int64]bool, done []int64,
) ([]int64, error) {
	if cfg.Guard == nil {
		return nil, errors.New("retire: no storage guard")
	}
	moveCtx, moves := pipeline.WithMoveLog(ctx)
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		open, err := q.ListOpenRetireCandidates(ctx)
		if err != nil {
			return fmt.Errorf("list open candidates: %w", err)
		}
		i := slices.IndexFunc(open, func(c sqlcgen.RetireCandidate) bool {
			return c.NodeID == nodeID && c.Trigger == TriggerRejected
		})
		if i < 0 {
			return errKeep
		}
		facts, err := LoadFactsFor(ctx, q, []int64{nodeID})
		if err != nil {
			return err
		}
		if _, ok := facts.Reason(TriggerRejected, nodeID, Evidence{}); !ok || facts.usedInFinalOr(nodeID, done) || facts.kept(nodeID) {
			return errKeep
		}
		if _, err := pipeline.TrashAssetTx(moveCtx, q, cfg.Guard, log, nodeID, false); err != nil {
			return err
		}
		// The trash takes companions (a camera JPEG included) and exports
		// along. Check what it really took; refusing rolls it all back.
		ids := moves.Trashed()
		took, err := LoadFactsFor(ctx, q, ids)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(ids, func(id int64) bool {
			return took.usedInFinalOr(id, slices.Concat(done, ids)) || took.kept(id) || (id != nodeID && listed[id])
		}) {
			return errKeep
		}
		if cfg.RemoveFromDevices {
			if err := pipeline.QueueDeviceRemovalsTx(ctx, q, ids); err != nil {
				return err
			}
		}
		_, err = q.ResolveRetireCandidate(ctx, sqlcgen.ResolveRetireCandidateParams{
			ID: open[i].ID, State: StateTrashed, ResolvedBy: sql.NullInt64{},
		})
		return err
	})
	if err != nil {
		moves.Undo(cfg.Guard, log)
		return nil, err
	}
	return moves.Trashed(), nil
}

// kept reports whether a person marked the file as one to keep: picked, rated,
// pinned or manually published.
func (f *Facts) kept(id int64) bool {
	n := f.nodes[id]
	return n.Picked != 0 || n.Rated != 0 || n.Pinned != 0 || n.Choice == "PUBLISH"
}
