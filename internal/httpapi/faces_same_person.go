package httpapi

import (
	"context"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
)

// Unnamed groups that are probably one person (docs/people.md). Person-only,
// unlike the other face reads (isFacesReadAPI).

type samePersonPairDTO struct {
	First      faceClusterDTO `json:"first"`
	Second     faceClusterDTO `json:"second"`
	Similarity float64        `json:"similarity"`
}

type ListSamePersonInput struct {
	Limit  int64 `query:"limit" minimum:"1" maximum:"200" default:"50"`
	Offset int64 `query:"offset" minimum:"0" default:"0"`
}

type ListSamePersonOutput struct {
	Body struct {
		Pairs []samePersonPairDTO `json:"pairs"`
		Total int64               `json:"total"`
	}
}

func (s *Server) handleListSamePerson(ctx context.Context, in *ListSamePersonInput) (*ListSamePersonOutput, error) {
	if err := requireFacePerson(ctx); err != nil {
		return nil, err
	}
	out := &ListSamePersonOutput{}
	out.Body.Pairs = []samePersonPairDTO{}
	// One read transaction, so every listed group still exists and its counts
	// are the ones the pair was chosen by.
	err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		pairs, err := faces.SamePersonPairs(ctx, q)
		if err != nil {
			return err
		}
		total := int64(len(pairs))
		out.Body.Total = total
		start := min(in.Offset, total)
		for _, p := range pairs[start:min(start+in.Limit, total)] {
			first, err := samePersonSide(ctx, q, p.A)
			if err != nil {
				return err
			}
			second, err := samePersonSide(ctx, q, p.B)
			if err != nil {
				return err
			}
			out.Body.Pairs = append(out.Body.Pairs, samePersonPairDTO{First: first, Second: second, Similarity: p.Similarity})
		}
		return nil
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("list same person", err)
	}
	return out, nil
}

// samePersonSide is a group as GET /api/v1/faces/clusters lists it. Pairs are
// of unnamed groups, so there is no name to carry.
func samePersonSide(ctx context.Context, q *sqlcgen.Queries, id int64) (faceClusterDTO, error) {
	c, err := q.GetFaceClusterSummary(ctx, id)
	if err != nil {
		return faceClusterDTO{}, err
	}
	return faceClusterDTO{ID: c.ID, Hidden: c.Hidden == 1, Count: c.Count, Review: c.Review, CoverID: c.CoverID}, nil
}

type DismissSamePersonInput struct {
	Body struct {
		ClusterID      int64 `json:"clusterId"`
		OtherClusterID int64 `json:"otherClusterId"`
	}
}

func (s *Server) handleDismissSamePerson(ctx context.Context, in *DismissSamePersonInput) (*OKOutput, error) {
	if err := requireFacePerson(ctx); err != nil {
		return nil, err
	}
	a, b := min(in.Body.ClusterID, in.Body.OtherClusterID), max(in.Body.ClusterID, in.Body.OtherClusterID)
	err := s.faceWrite(ctx, audit.EventFaceNotSamePerson, strconv.FormatInt(a, 10), map[string]any{"other": b},
		func(q *sqlcgen.Queries) ([]int64, error) { return nil, faces.DismissSamePersonTx(ctx, q, a, b) })
	if err != nil {
		return nil, faceError(err, "person")
	}
	return okOutput(), nil
}
