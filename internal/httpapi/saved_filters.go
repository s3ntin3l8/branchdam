package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

const (
	savedFilterNameMaxRunes  = 80
	savedFilterQueryMaxBytes = 2048
)

// savedFilterDTO is one saved filter belonging to the signed-in user.
type savedFilterDTO struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Query     string `json:"query"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
}

func toSavedFilterDTO(r sqlcgen.SavedAssetFilter) savedFilterDTO {
	return savedFilterDTO{
		ID:        r.ID,
		Name:      r.Name,
		Query:     r.Query,
		CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt,
	}
}

func isSavedFiltersAPI(path string) bool {
	return path == "/api/v1/saved-filters" || strings.HasPrefix(path, "/api/v1/saved-filters/")
}

func (s *Server) savedFilterOwner(ctx context.Context) (int64, error) {
	actor, err := s.enrichmentActor(ctx)
	if err != nil {
		return 0, err
	}
	if actor.Source != "user" {
		return 0, huma.Error403Forbidden("saved filters belong to a user")
	}
	return actor.UserID, nil
}

func normalizeSavedFilterName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || utf8.RuneCountInString(name) > savedFilterNameMaxRunes {
		return "", huma.Error422UnprocessableEntity("name must be 1 to 80 characters")
	}
	return name, nil
}

// --- GET /api/v1/saved-filters ---

type ListSavedFiltersOutput struct {
	Body struct {
		Filters []savedFilterDTO `json:"filters"`
	}
}

func (s *Server) handleListSavedFilters(ctx context.Context, _ *struct{}) (*ListSavedFiltersOutput, error) {
	userID, err := s.savedFilterOwner(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Reader.ListSavedAssetFilters(ctx, userID)
	if err != nil {
		return nil, huma.Error500InternalServerError("list saved filters", err)
	}
	out := &ListSavedFiltersOutput{}
	out.Body.Filters = make([]savedFilterDTO, len(rows))
	for i, r := range rows {
		out.Body.Filters[i] = toSavedFilterDTO(r)
	}
	return out, nil
}

// --- POST /api/v1/saved-filters ---

type CreateSavedFilterInput struct {
	Body struct {
		Name  string `json:"name" minLength:"1" maxLength:"80"`
		Query string `json:"query" maxLength:"2048"`
	}
}

type SavedFilterOutput struct {
	Body savedFilterDTO
}

func (s *Server) handleCreateSavedFilter(ctx context.Context, in *CreateSavedFilterInput) (*SavedFilterOutput, error) {
	name, err := normalizeSavedFilterName(in.Body.Name)
	if err != nil {
		return nil, err
	}
	if len(in.Body.Query) > savedFilterQueryMaxBytes {
		return nil, huma.Error422UnprocessableEntity("query must be at most 2048 bytes")
	}
	userID, err := s.savedFilterOwner(ctx)
	if err != nil {
		return nil, err
	}
	var row sqlcgen.SavedAssetFilter
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
		row, err = q.CreateSavedAssetFilter(ctx, sqlcgen.CreateSavedAssetFilterParams{
			UserID: userID,
			Name:   name,
			Query:  in.Body.Query,
		})
		return err
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("create saved filter", err)
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return &SavedFilterOutput{Body: toSavedFilterDTO(row)}, nil
}

// --- PATCH /api/v1/saved-filters/{id} ---

type RenameSavedFilterInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Name string `json:"name" minLength:"1" maxLength:"80"`
	}
}

func (s *Server) handleRenameSavedFilter(ctx context.Context, in *RenameSavedFilterInput) (*SavedFilterOutput, error) {
	name, err := normalizeSavedFilterName(in.Body.Name)
	if err != nil {
		return nil, err
	}
	userID, err := s.savedFilterOwner(ctx)
	if err != nil {
		return nil, err
	}
	var row sqlcgen.SavedAssetFilter
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
		row, err = q.RenameSavedAssetFilter(ctx, sqlcgen.RenameSavedAssetFilterParams{
			ID:     in.ID,
			UserID: userID,
			Name:   name,
		})
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("saved filter not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("rename saved filter", err)
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return &SavedFilterOutput{Body: toSavedFilterDTO(row)}, nil
}

// --- DELETE /api/v1/saved-filters/{id} ---

type SavedFilterPathInput struct {
	ID int64 `path:"id"`
}

func (s *Server) handleDeleteSavedFilter(ctx context.Context, in *SavedFilterPathInput) (*OKOutput, error) {
	userID, err := s.savedFilterOwner(ctx)
	if err != nil {
		return nil, err
	}
	var deleted int64
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
		deleted, err = q.DeleteSavedAssetFilter(ctx, sqlcgen.DeleteSavedAssetFilterParams{
			ID:     in.ID,
			UserID: userID,
		})
		return err
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("delete saved filter", err)
	}
	if deleted == 0 {
		return nil, huma.Error404NotFound("saved filter not found")
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return okOutput(), nil
}
