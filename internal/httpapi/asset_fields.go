package httpapi

import (
	"context"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/fields"
)

// fieldValueDTO is one source's value of a field.
type fieldValueDTO struct {
	Value     string `json:"value"`
	Source    string `json:"source"`
	UserID    *int64 `json:"userId,omitempty"`
	UpdatedAt int64  `json:"updatedAt"`
}

// assetFieldDTO is one field: the effective value (the highest-precedence
// source present, user > catalog > assistant > embedded; null when no source has
// one) and every source's value.
type assetFieldDTO struct {
	Field     string          `json:"field"`
	Effective *fieldValueDTO  `json:"effective"`
	Sources   []fieldValueDTO `json:"sources"`
}

type AssetFieldsOutput struct {
	Body struct {
		Fields []assetFieldDTO `json:"fields"`
	}
}

func toFieldValueDTO(row sqlcgen.AssetField) fieldValueDTO {
	dto := fieldValueDTO{Value: row.Value, Source: row.Source, UpdatedAt: row.UpdatedAt}
	if row.UserID.Valid {
		v := row.UserID.Int64
		dto.UserID = &v
	}
	return dto
}

// assetFieldDTOs groups rows (one node) into one entry per field, in
// fields.Names order, every field present.
func assetFieldDTOs(rows []sqlcgen.AssetField) []assetFieldDTO {
	byField := map[string][]sqlcgen.AssetField{}
	for _, row := range rows {
		byField[row.Field] = append(byField[row.Field], row)
	}
	out := make([]assetFieldDTO, 0, len(fields.Names))
	for _, name := range fields.Names {
		group := byField[name]
		dto := assetFieldDTO{Field: name, Sources: make([]fieldValueDTO, 0, len(group))}
		for _, row := range group {
			dto.Sources = append(dto.Sources, toFieldValueDTO(row))
		}
		// Highest precedence first.
		for i := 1; i < len(dto.Sources); i++ {
			for j := i; j > 0 && fields.Rank(dto.Sources[j].Source) < fields.Rank(dto.Sources[j-1].Source); j-- {
				dto.Sources[j], dto.Sources[j-1] = dto.Sources[j-1], dto.Sources[j]
			}
		}
		if eff, ok := fields.Effective(group); ok {
			v := toFieldValueDTO(eff)
			dto.Effective = &v
		}
		out = append(out, dto)
	}
	return out
}

func (s *Server) handleGetAssetFields(ctx context.Context, in *AssetPathInput) (*AssetFieldsOutput, error) {
	if err := s.enrichmentNode(ctx, in.ID); err != nil {
		return nil, err
	}
	rows, err := s.db.Reader.ListAssetFields(ctx, in.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("list fields", err)
	}
	out := &AssetFieldsOutput{}
	out.Body.Fields = assetFieldDTOs(rows)
	return out, nil
}

type PutAssetFieldInput struct {
	ID    int64  `path:"id"`
	Field string `path:"field" enum:"rating,pick,label,title,caption,creator,copyright"`
	Body  struct {
		// Value is the new user value as a string ("4" for a rating; "pick", "reject"
		// or "none" for pick). An
		// empty value clears the user override, so the next source
		// (catalog, assistant, then the file's embedded value) becomes effective.
		Value string `json:"value"`
	}
}

type PutAssetFieldOutput struct {
	Body assetFieldDTO
}

// handlePutAssetField sets or clears the user value of one field. Only a
// person may: the route sits behind RequireAdmin like the other asset
// writes, and an assistant caller (an OAuth or MCP-only token, whose
// enrichment source derives as assistant) is refused, since the assistant
// write tool is set_description only.
func (s *Server) handlePutAssetField(ctx context.Context, in *PutAssetFieldInput) (*PutAssetFieldOutput, error) {
	value, err := fields.Normalize(in.Field, in.Body.Value)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	if err := s.enrichmentNode(ctx, in.ID); err != nil {
		return nil, err
	}
	actor, err := s.enrichmentActor(ctx)
	if err != nil {
		return nil, err
	}
	if actor.Source != fields.SourceUser {
		return nil, huma.Error403Forbidden("assistants may not set asset fields")
	}
	var rows []sqlcgen.AssetField
	cleared := false
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if value == "" {
			n, err := q.DeleteUserAssetField(ctx, sqlcgen.DeleteUserAssetFieldParams{NodeID: in.ID, Field: in.Field})
			if err != nil {
				return err
			}
			cleared = n > 0
			if cleared {
				if err := dirty.MarkTx(ctx, q, in.ID); err != nil {
					return err
				}
			}
		} else if err := applyBulkFieldTx(ctx, q, in.ID, in.Field, value, actor.UserID); err != nil {
			return err
		}
		var err error
		rows, err = q.ListAssetFields(ctx, in.ID)
		return err
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("set field", err)
	}
	var dto assetFieldDTO
	for _, d := range assetFieldDTOs(rows) {
		if d.Field == in.Field {
			dto = d
		}
	}
	switch {
	case value != "":
		err = s.writeEnrichmentAudit(ctx, audit.EventFieldSet, in.ID, map[string]any{"field": in.Field, "value": value})
	case cleared:
		err = s.writeEnrichmentAudit(ctx, audit.EventFieldCleared, in.ID, map[string]any{"field": in.Field})
	}
	if err != nil {
		return nil, err
	}
	return &PutAssetFieldOutput{Body: dto}, nil
}

// isFieldsAPI reports /api/v1/assets/{id}/fields and
// /api/v1/assets/{id}/fields/{field}. A GET is in the PAT group tags-read
// (like the location reads); a write is not in tags-write, so it falls
// through to the admin group and an mcp:enrich token never reaches it,
// while a non-admin person's session may set fields like their tags
// (isUserEnrichment). handlePutAssetField also refuses assistants.
func isFieldsAPI(path string) bool {
	rest, ok := strings.CutPrefix(path, "/api/v1/assets/")
	if !ok {
		return false
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] != "fields" {
		return false
	}
	return len(parts) == 2 || (len(parts) == 3 && parts[2] != "")
}
