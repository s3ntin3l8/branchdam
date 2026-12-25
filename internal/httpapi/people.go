package httpapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
	immichsync "github.com/s3ntin3l8/branchdam/internal/sync"
)

type peopleSyncer interface {
	TriggerPeopleSync() bool
	PeopleSyncStatus() immichsync.PeopleStatus
}

type personDTO struct {
	Name           string  `json:"name"`
	Source         string  `json:"source"`
	ImmichPersonID *string `json:"immichPersonId,omitempty"`
	SourceNodeID   *int64  `json:"sourceNodeId,omitempty"`
	CreatedAt      int64   `json:"createdAt"`
}

type AssetPeopleOutput struct {
	Body struct {
		People []personDTO `json:"people"`
	}
}
type personCountDTO struct {
	Name  string `json:"name"`
	Count int64  `json:"count"`
}
type PeopleOutput struct {
	Body struct {
		People []personCountDTO `json:"people"`
	}
}

func isPeopleReadAPI(method, path string) bool {
	if method != http.MethodGet && method != http.MethodHead {
		return false
	}
	if path == "/api/v1/people" {
		return true
	}
	rest, ok := strings.CutPrefix(path, "/api/v1/assets/")
	parts := strings.Split(rest, "/")
	return ok && len(parts) == 2 && parts[0] != "" && parts[1] == "people"
}

func isPeopleWriteAPI(path string) bool {
	rest, ok := strings.CutPrefix(path, "/api/v1/assets/")
	id, name, found := strings.Cut(rest, "/people/")
	return ok && found && id != "" && !strings.Contains(id, "/") && name != ""
}

func (s *Server) handleGetAssetPeople(ctx context.Context, in *AssetPathInput) (*AssetPeopleOutput, error) {
	if err := s.enrichmentNode(ctx, in.ID); err != nil {
		return nil, err
	}
	rows, err := s.db.Reader.ListNodePeople(ctx, in.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("get people", err)
	}
	out := &AssetPeopleOutput{}
	out.Body.People = make([]personDTO, len(rows))
	for i, p := range rows {
		dto := personDTO{Name: p.PersonName, Source: p.Source, CreatedAt: p.CreatedAt}
		if p.ImmichPersonID.Valid {
			id := p.ImmichPersonID.String
			dto.ImmichPersonID = &id
		}
		if p.SourceNodeID.Valid {
			id := p.SourceNodeID.Int64
			dto.SourceNodeID = &id
		}
		out.Body.People[i] = dto
	}
	return out, nil
}

func (s *Server) handleListPeople(ctx context.Context, _ *struct{}) (*PeopleOutput, error) {
	rows, err := s.db.Reader.ListPeople(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list people", err)
	}
	out := &PeopleOutput{}
	out.Body.People = make([]personCountDTO, len(rows))
	for i, p := range rows {
		out.Body.People[i] = personCountDTO{Name: p.PersonName, Count: p.Count}
	}
	return out, nil
}

type DeleteAssetPersonInput struct {
	ID   int64  `path:"id"`
	Name string `path:"name" minLength:"1" maxLength:"128"`
}

func (s *Server) handleDeleteAssetPerson(ctx context.Context, in *DeleteAssetPersonInput) (*OKOutput, error) {
	if err := s.enrichmentNode(ctx, in.ID); err != nil {
		return nil, err
	}
	// Reuse the human-only enrichment policy; assistants and devices cannot hide people.
	if _, err := s.locationEditor(ctx); err != nil {
		return nil, err
	}
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.HideNodePerson(ctx, sqlcgen.HideNodePersonParams{NodeID: in.ID, PersonName: in.Name}); err != nil {
			return err
		}
		if err := q.DeleteNodePerson(ctx, sqlcgen.DeleteNodePersonParams{NodeID: in.ID, PersonName: in.Name}); err != nil {
			return err
		}
		// Proxies inherit a master's recognised faces: drop theirs too.
		_, err := faces.RefreshPeopleTx(ctx, q)
		return err
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("hide person", err)
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return okOutput(), nil
}

func (s *Server) handleSyncPeople(ctx context.Context, _ *struct{}) (*OKOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	if s.immichPeople == nil || !s.immichPeople.TriggerPeopleSync() {
		return nil, huma.Error503ServiceUnavailable("Immich people sync is not configured or is shutting down")
	}
	return okOutput(), nil
}
