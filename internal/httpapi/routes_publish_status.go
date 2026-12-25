package httpapi

import (
	"context"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/publish"
)

// publishProblemLimit caps the conflicts and errors one status lists.
const publishProblemLimit = 100

type publishCountsDTO struct {
	Pending   int64 `json:"pending"`
	Published int64 `json:"published"`
	Removing  int64 `json:"removing"`
	Removed   int64 `json:"removed"`
	Conflict  int64 `json:"conflict"`
	Failed    int64 `json:"failed"`
}

type publishProblemDTO struct {
	NodeID int64  `json:"nodeId"`
	Path   string `json:"path"`
	State  string `json:"state" enum:"PENDING,PUBLISHED,REMOVING,REMOVED,CONFLICT,FAILED"`
	Error  string `json:"error"`
}

type publishStatusDTO struct {
	Enabled bool             `json:"enabled"`
	Counts  publishCountsDTO `json:"counts"`
	// PendingWork is the groups waiting to be evaluated plus the copies not
	// yet written or removed.
	PendingWork int64 `json:"pendingWork"`
	// Problems holds the newest conflicts and errors.
	Problems []publishProblemDTO `json:"problems"`
}

type PublishStatusOutput struct {
	Body publishStatusDTO
}

func (s *Server) registerPublishStatusRoute(api huma.API) {
	huma.Get(api, "/api/v1/publish/status", s.handlePublishStatus)
}

func (s *Server) handlePublishStatus(ctx context.Context, _ *struct{}) (*PublishStatusOutput, error) {
	if _, err := s.requirePublishAdmin(ctx); err != nil {
		return nil, err
	}
	dto := publishStatusDTO{Problems: []publishProblemDTO{}}
	if cfg := s.cfg(); cfg != nil {
		dto.Enabled = cfg.Publish.Enabled
	}
	err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		counts, err := q.CountPublishedCopiesByState(ctx)
		if err != nil {
			return err
		}
		for _, c := range counts {
			switch c.State {
			case publish.StatePending:
				dto.Counts.Pending = c.Total
			case publish.StatePublished:
				dto.Counts.Published = c.Total
			case publish.StateRemoving:
				dto.Counts.Removing = c.Total
			case publish.StateRemoved:
				dto.Counts.Removed = c.Total
			case publish.StateConflict:
				dto.Counts.Conflict = c.Total
			case publish.StateFailed:
				dto.Counts.Failed = c.Total
			}
		}
		dirty, err := q.CountPublishDirty(ctx)
		if err != nil {
			return err
		}
		dto.PendingWork = dirty + dto.Counts.Pending + dto.Counts.Removing + dto.Counts.Failed
		problems, err := q.ListPublishProblems(ctx, publishProblemLimit)
		if err != nil {
			return err
		}
		for _, p := range problems {
			dto.Problems = append(dto.Problems, publishProblemDTO{
				NodeID: p.SourceNodeID, Path: strings.ToValidUTF8(p.Path, "?"), State: p.State, Error: p.Error,
			})
		}
		return nil
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("read publish status", err)
	}
	return &PublishStatusOutput{Body: dto}, nil
}
