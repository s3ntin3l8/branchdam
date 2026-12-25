package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
)

// What a review-list trash does to the files (docs/curation.md 6.5), for the
// confirmation before it and the results after it.

const (
	retireNoteReadOnly = "on a read-only location: the file stays on disk and no space is freed"
	retireNoteHeld     = "the only verified copy of a file pruned from local scratch: it is not deleted"
)

type retireTrashDTO struct {
	// Files and Bytes count what moves into .trash/ and is later deleted.
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
	// DeleteAfter is when the retention purge may delete them; omitted when
	// the automatic purge is off.
	DeleteAfter int64 `json:"deleteAfter,omitempty"`
}

func newRetireTrashDTO(retentionDays int) *retireTrashDTO {
	dto := &retireTrashDTO{}
	if retentionDays > 0 {
		dto.DeleteAfter = clock.Unix() + int64(retentionDays)*24*60*60
	}
	return dto
}

// retireTook is what one successful item flipped to TRASHED.
type retireTook struct {
	result  int // its index in the results
	nodeIDs []int64
}

type retireNode struct {
	path string
	size int64
	held bool
}

// retireNodesTx reads what the totals need. It does no file I/O.
func retireNodesTx(ctx context.Context, q *sqlcgen.Queries, took []retireTook) ([][]retireNode, error) {
	out := make([][]retireNode, len(took))
	for i, t := range took {
		for _, id := range t.nodeIDs {
			node, err := q.GetMediaNodeByID(ctx, id)
			if err != nil {
				return nil, fmt.Errorf("load trashed node %d: %w", id, err)
			}
			held, err := q.ListPrunedNodesHeldByCopy(ctx, id)
			if err != nil {
				return nil, fmt.Errorf("check pruned copies of node %d: %w", id, err)
			}
			out[i] = append(out[i], retireNode{path: node.FilePath, size: node.SizeBytes, held: len(held) > 0})
		}
	}
	return out, nil
}

// addRetireFiles sorts the trashed nodes by what happens to their bytes, into
// the totals and the item notes. It resolves paths, so call it outside a
// transaction.
func (s *Server) addRetireFiles(took []retireTook, nodes [][]retireNode, out *RetireActionsOutput) {
	if s.guard == nil {
		return
	}
	for i, t := range took {
		var readOnly, held bool
		for _, n := range nodes[i] {
			loc, err := s.guard.Resolve(n.path)
			switch {
			case err != nil || loc.IsVirtual: // the trash did not touch it
			case loc.ReadOnly:
				readOnly = true
			case n.held:
				held = true
			default:
				out.Body.Trash.Files++
				out.Body.Trash.Bytes += n.size
			}
		}
		out.Body.Results[t.result].Note = retireNote(readOnly, held)
	}
}

func retireNote(readOnly, held bool) string {
	switch {
	case readOnly && held:
		return retireNoteReadOnly + "; " + retireNoteHeld
	case readOnly:
		return retireNoteReadOnly
	case held:
		return retireNoteHeld
	}
	return ""
}

func (s *Server) reportRetireFiles(ctx context.Context, took []retireTook, out *RetireActionsOutput) error {
	var nodes [][]retireNode
	if err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		nodes, err = retireNodesTx(ctx, q, took)
		return err
	}); err != nil {
		return err
	}
	s.addRetireFiles(took, nodes, out)
	return nil
}

var (
	errRetirePreview = errors.New("retire: preview, rolled back")
	errRetireRestart = errors.New("retire: preview, restart without a refused item")
)

// previewRetireTrash runs the whole batch in one transaction without moving a
// file, then rolls it back, so the totals come from the same rules and in the
// same order as the trash itself. An item refused after its trash has already
// written rows, which the real run rolls back: the preview starts over and
// leaves that item out.
func (s *Server) previewRetireTrash(ctx context.Context, ids []int64, userID int64, out *RetireActionsOutput) error {
	refused := map[int64]retireResultDTO{}
	for {
		moveCtx, moves := pipeline.WithMoveLog(ctx)
		moves.DryRun()
		var results []retireResultDTO
		var took []retireTook
		var nodes [][]retireNode
		err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			results, took = []retireResultDTO{}, nil
			for _, id := range ids {
				if r, ok := refused[id]; ok {
					results = append(results, r)
					continue
				}
				result := retireResultDTO{ID: id}
				from := len(moves.Trashed())
				c, err := q.GetRetireCandidate(ctx, id)
				switch {
				case errors.Is(err, sql.ErrNoRows):
					err = retireRefusal{msg: "candidate not found"}
				case err == nil:
					result.NodeID = c.NodeID
					// removeFromDevices is off: nothing is queued for a preview.
					err = s.applyRetireActionTx(moveCtx, q, c, retireActionTrash, userID, false, moves)
				}
				var refusal retireRefusal
				switch {
				case err == nil:
					result.OK = true
					took = append(took, retireTook{len(results), moves.Trashed()[from:]})
				case errors.As(err, &refusal):
					result.Error = refusal.msg
					if len(moves.Trashed()) > from {
						refused[id] = result
						return errRetireRestart
					}
				default:
					return fmt.Errorf("candidate %d: %w", id, err)
				}
				results = append(results, result)
			}
			var err error
			if nodes, err = retireNodesTx(ctx, q, took); err != nil {
				return err
			}
			return errRetirePreview
		})
		switch {
		case errors.Is(err, errRetireRestart):
			continue
		case !errors.Is(err, errRetirePreview):
			return err
		}
		out.Body.Results = results
		out.Body.Succeeded, out.Body.Failed = len(took), len(results)-len(took)
		s.addRetireFiles(took, nodes, out)
		return nil
	}
}
