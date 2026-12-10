package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
	"github.com/s3ntin3l8/branchdam/internal/mcp"
)

func (b mcpBackend) SuggestFaceName(ctx context.Context, in mcp.SuggestFaceNameInput) error {
	if in.FaceIndex != nil && in.AppearanceID != nil {
		return errors.New("pass either faceIndex or appearanceId")
	}
	name, err := faces.NormalizeName(in.Name)
	if err != nil {
		return err
	}
	if utf8.RuneCountInString(in.Rationale) > 500 || strings.ContainsRune(in.Rationale, 0) {
		return errors.New("rationale must be at most 500 characters and contain no NUL")
	}
	actor, err := b.s.enrichmentActor(ctx)
	if err != nil {
		return err
	}
	err = b.s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		id, err := resolveSuggestedAppearance(ctx, q, in)
		if err != nil {
			return err
		}
		clusterID, err := q.GetFaceNameSuggestionTarget(ctx, sqlcgen.GetFaceNameSuggestionTargetParams{
			AppearanceID: id, NodeID: in.AssetID,
		})
		if err != nil {
			return err
		}
		return q.InsertFaceNameSuggestion(ctx, sqlcgen.InsertFaceNameSuggestionParams{
			AppearanceID: id, ClusterID: clusterID, Name: name, Rationale: strings.TrimSpace(in.Rationale),
			SourceUserID: actor.UserID, SourcePatID: actor.PatID,
		})
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return errors.New("no eligible face for this suggestion")
	case err != nil:
		return errors.New("could not record face name suggestion")
	}
	if b.s.hub != nil {
		b.s.hub.Broadcast()
	}
	return nil
}

func resolveSuggestedAppearance(ctx context.Context, q *sqlcgen.Queries, in mcp.SuggestFaceNameInput) (int64, error) {
	if in.AppearanceID != nil {
		return *in.AppearanceID, nil
	}
	ids, err := q.ListNodeFaceAppearanceIDs(ctx, in.AssetID)
	if err != nil {
		return 0, err
	}
	if in.FaceIndex != nil && *in.FaceIndex >= 0 && *in.FaceIndex < int64(len(ids)) {
		return ids[*in.FaceIndex], nil
	}
	if in.FaceIndex == nil && len(ids) == 1 {
		return ids[0], nil
	}
	return 0, sql.ErrNoRows
}

type faceNameSuggestionDTO struct {
	ID           int64  `json:"id"`
	AppearanceID int64  `json:"appearanceId"`
	AssetID      int64  `json:"assetId"`
	FileName     string `json:"fileName"`
	Name         string `json:"name"`
	Rationale    string `json:"rationale"`
}

type FaceNameSuggestionsOutput struct {
	Body struct {
		Items   []faceNameSuggestionDTO `json:"items"`
		HasMore bool                    `json:"hasMore"`
	}
}

func (s *Server) handleListFaceNameSuggestions(ctx context.Context, in *FaceReviewInput) (*FaceNameSuggestionsOutput, error) {
	if err := requireFacePerson(ctx); err != nil {
		return nil, err
	}
	rows, err := s.db.Reader.ListPendingFaceNameSuggestions(ctx, sqlcgen.ListPendingFaceNameSuggestionsParams{
		Limit: in.Limit + 1, Offset: in.Offset,
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("list face name suggestions", err)
	}
	out := &FaceNameSuggestionsOutput{}
	out.Body.HasMore = int64(len(rows)) > in.Limit
	if out.Body.HasMore {
		rows = rows[:in.Limit]
	}
	out.Body.Items = make([]faceNameSuggestionDTO, len(rows))
	for i, r := range rows {
		out.Body.Items[i] = faceNameSuggestionDTO{
			ID: r.ID, AppearanceID: r.AppearanceID, AssetID: r.NodeID, FileName: r.FileName,
			Name: r.Name, Rationale: r.Rationale,
		}
	}
	return out, nil
}

type FaceNameSuggestionPathInput struct {
	ID int64 `path:"id"`
}

func (s *Server) handleAcceptFaceNameSuggestion(ctx context.Context, in *FaceNameSuggestionPathInput) (*OKOutput, error) {
	return s.reviewFaceNameSuggestion(ctx, in.ID, true)
}

func (s *Server) handleDismissFaceNameSuggestion(ctx context.Context, in *FaceNameSuggestionPathInput) (*OKOutput, error) {
	return s.reviewFaceNameSuggestion(ctx, in.ID, false)
}

func (s *Server) reviewFaceNameSuggestion(ctx context.Context, id int64, accept bool) (*OKOutput, error) {
	if err := requireFacePerson(ctx); err != nil {
		return nil, err
	}
	var entry sqlcgen.InsertActorAuditParams
	if s.audit != nil {
		var err error
		entry, err = s.audit.PrepareActorAudit(ctx, principalFromCtx(ctx), audit.EventFaceNameSuggestionDismissed,
			"face", "", nil)
		if err != nil {
			return nil, huma.Error500InternalServerError("prepare face name suggestion audit", err)
		}
	}
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		suggestion, err := q.GetPendingFaceNameSuggestion(ctx, id)
		if err != nil {
			return notFoundIfNoRows(err)
		}
		state := "DISMISSED"
		details := map[string]any{"name": suggestion.Name, "appearanceId": suggestion.AppearanceID}
		if accept {
			state = "ACCEPTED"
			kept, err := faces.NameClusterTx(ctx, q, suggestion.ClusterID, suggestion.Name)
			if err != nil {
				return err
			}
			rematch, err := faces.RematchTx(ctx, q, []int64{kept}, s.faceAutoAssign())
			if err != nil {
				return err
			}
			entry.Event, details = faceNamingAudit(suggestion.ClusterID, kept, suggestion.Name)
			details["rematch"] = rematch
		}
		if err := q.ReviewFaceNameSuggestion(ctx, sqlcgen.ReviewFaceNameSuggestionParams{ID: id, State: state}); err != nil {
			return err
		}
		if s.audit != nil {
			raw, err := json.Marshal(details)
			if err != nil {
				return err
			}
			entry.ResourceID = sql.NullString{String: strconv.FormatInt(suggestion.ClusterID, 10), Valid: true}
			entry.DetailsJson = string(raw)
			return q.InsertActorAudit(ctx, entry)
		}
		return nil
	})
	if err != nil {
		return nil, faceError(err, "face name suggestion")
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return okOutput(), nil
}
