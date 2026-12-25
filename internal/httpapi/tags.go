package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/danielgtaylor/huma/v2"
	"github.com/mattn/go-sqlite3"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/fields"
	"github.com/s3ntin3l8/branchdam/internal/tags"
)

const (
	descriptionMaxRunes = 4000
	modelMaxRunes       = 128
)

// enrichmentPATScope reports the PAT route group for tag and annotation
// routes. GET is tags-read (mcp:read or mcp:enrich). Other methods are
// tags-write (mcp:enrich). Admin and "*" still pass those groups.
func enrichmentPATScope(method, path string) (string, bool) {
	if isLocationReadAPI(method, path) || (isFieldsAPI(path) && (method == http.MethodGet || method == http.MethodHead)) || isPeopleReadAPI(method, path) || isFacesReadAPI(method, path) || isTranscriptReadAPI(method, path) || isOcrReadAPI(method, path) || isCollectionsReadAPI(method, path) {
		return "tags-read", true
	}
	if !isEnrichmentAPI(path) {
		return "", false
	}
	if method == http.MethodGet || method == http.MethodHead {
		return "tags-read", true
	}
	return "tags-write", true
}

func isEnrichmentAPI(path string) bool {
	if path == "/api/v1/tags" || path == "/api/v1/tags/revert" {
		return true
	}
	rest, ok := strings.CutPrefix(path, "/api/v1/assets/")
	if !ok {
		return false
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[0] == "" {
		return false
	}
	switch parts[1] {
	case "tags":
		return len(parts) == 2 || len(parts) == 3
	case "annotations":
		return len(parts) == 2 || (len(parts) == 3 && parts[2] == "description")
	default:
		return false
	}
}

// tagDTO is one asset_tags row. Source is user, assistant, catalog (a pick
// or reject flag from a desktop photo catalog), embedded (a keyword in the
// file), lineage (copied from sourceNodeId) or auto (a
// machine tag with confidence and model).
type tagDTO struct {
	ID              int64    `json:"id"`
	NodeID          int64    `json:"nodeId"`
	Tag             string   `json:"tag"`
	Source          string   `json:"source"`
	CreatedByUserID int64    `json:"createdByUserId"`
	PatID           *int64   `json:"patId,omitempty"`
	CreatedAt       int64    `json:"createdAt"`
	Confidence      *float64 `json:"confidence,omitempty"`
	Model           string   `json:"model,omitempty"`
	SourceNodeID    *int64   `json:"sourceNodeId,omitempty"`
}

type annotationDTO struct {
	ID              int64  `json:"id"`
	NodeID          int64  `json:"nodeId"`
	Kind            string `json:"kind"`
	Text            string `json:"text"`
	Source          string `json:"source"`
	Model           string `json:"model,omitempty"`
	CreatedByUserID int64  `json:"createdByUserId"`
	PatID           *int64 `json:"patId,omitempty"`
	CreatedAt       int64  `json:"createdAt"`
	UpdatedAt       int64  `json:"updatedAt"`
}

func toTagDTO(row sqlcgen.AssetTag) tagDTO {
	dto := tagDTO{
		ID: row.ID, NodeID: row.NodeID, Tag: row.Tag, Source: row.Source,
		CreatedByUserID: row.CreatedByUserID, CreatedAt: row.CreatedAt,
	}
	if row.PatID.Valid {
		v := row.PatID.Int64
		dto.PatID = &v
	}
	if row.Confidence.Valid {
		v := row.Confidence.Float64
		dto.Confidence = &v
	}
	if row.Model.Valid {
		dto.Model = row.Model.String
	}
	if row.SourceNodeID.Valid {
		v := row.SourceNodeID.Int64
		dto.SourceNodeID = &v
	}
	return dto
}

func toAnnotationDTO(row sqlcgen.AssetAnnotation) annotationDTO {
	dto := annotationDTO{
		ID: row.ID, NodeID: row.NodeID, Kind: row.Kind, Text: row.Text, Source: row.Source,
		CreatedByUserID: row.CreatedByUserID, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
	if row.Model.Valid {
		dto.Model = row.Model.String
	}
	if row.PatID.Valid {
		v := row.PatID.Int64
		dto.PatID = &v
	}
	return dto
}

type enrichmentActor struct {
	Source string
	UserID int64
	PatID  sql.NullInt64
}

func (s *Server) enrichmentActor(ctx context.Context) (enrichmentActor, error) {
	p, ok := auth.From(ctx)
	if !ok || !p.Authenticated || p.Kind != auth.KindUser {
		return enrichmentActor{}, huma.Error401Unauthorized("authentication required")
	}
	uid := p.UserID
	if uid == 0 {
		if s.attribution == nil {
			return enrichmentActor{}, huma.Error500InternalServerError("attribution is not configured", nil)
		}
		row, err := s.attribution.ResolveOrCreate(ctx, p)
		if err != nil || row.ID == 0 {
			return enrichmentActor{}, huma.Error401Unauthorized("authentication required")
		}
		uid = row.ID
	}
	var patID sql.NullInt64
	if p.PATID != 0 {
		patID = sql.NullInt64{Int64: p.PATID, Valid: true}
	}
	source := "user"
	if p.AuthProvider == auth.AuthProviderOAuth || mcpOnlyToken(ctx) {
		source = "assistant"
	}
	return enrichmentActor{Source: source, UserID: uid, PatID: patID}, nil
}

func mcpOnlyToken(ctx context.Context) bool {
	scopes, ok := auth.PATScopesFrom(ctx)
	if !ok || len(scopes) == 0 {
		return false
	}
	for _, scope := range scopes {
		if !strings.HasPrefix(scope, "mcp:") {
			return false
		}
	}
	return true
}

func (s *Server) enrichmentNode(ctx context.Context, id int64) error {
	node, err := s.db.Reader.GetMediaNodeByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return huma.Error404NotFound("asset not found")
	}
	if err != nil {
		return huma.Error500InternalServerError("get asset", err)
	}
	if node.LifecycleState == "ARCHIVED" {
		return huma.Error404NotFound("asset not found")
	}
	return nil
}

func normalizeTag(raw string) (string, error) {
	tag, err := tags.Normalize(raw)
	if err != nil {
		return "", huma.Error400BadRequest(err.Error())
	}
	return tag, nil
}

func tagQueryParam(raw string) (sql.NullString, error) {
	if strings.TrimSpace(raw) == "" {
		return sql.NullString{}, nil
	}
	tag, err := normalizeTag(raw)
	if err != nil {
		return sql.NullString{}, err
	}
	return sql.NullString{String: tag, Valid: true}, nil
}

func normalizeDescription(raw string) (string, error) {
	text := strings.TrimSpace(raw)
	if text == "" || utf8.RuneCountInString(text) > descriptionMaxRunes {
		return "", huma.Error400BadRequest("description must be 1 to 4000 characters")
	}
	return text, nil
}

type ListAssetTagsOutput struct {
	Body struct {
		Tags []tagDTO `json:"tags"`
	}
}

func (s *Server) handleListAssetTags(ctx context.Context, in *AssetPathInput) (*ListAssetTagsOutput, error) {
	if err := s.enrichmentNode(ctx, in.ID); err != nil {
		return nil, err
	}
	rows, err := s.db.Reader.ListAssetTags(ctx, in.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("list tags", err)
	}
	out := &ListAssetTagsOutput{}
	out.Body.Tags = make([]tagDTO, len(rows))
	for i, row := range rows {
		out.Body.Tags[i] = toTagDTO(row)
	}
	return out, nil
}

type AddAssetTagInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Tag string `json:"tag"`
		// Source is accepted and ignored. The server derives user vs assistant.
		Source string `json:"source,omitempty"`
	}
}

type AddAssetTagOutput struct {
	Body tagDTO
}

func (s *Server) handleAddAssetTag(ctx context.Context, in *AddAssetTagInput) (*AddAssetTagOutput, error) {
	tag, err := normalizeTag(in.Body.Tag)
	if err != nil {
		return nil, err
	}
	if err := s.enrichmentNode(ctx, in.ID); err != nil {
		return nil, err
	}
	results, err := s.addAssetTags(ctx, []tagPair{{NodeID: in.ID, Tag: tag}})
	if err != nil {
		return nil, err
	}
	if results[0].Action == "hidden" {
		return nil, huma.Error409Conflict("a person removed this tag from this asset; only a person can add it back")
	}
	return &AddAssetTagOutput{Body: toTagDTO(results[0].Row)}, nil
}

// tagPair is one (asset, normalised tag) a write names.
type tagPair struct {
	NodeID int64
	Tag    string
}

// tagAddResult is what addAssetTags did with one pair: Action is "insert",
// "claim", "" (an existing row was kept) or "hidden" (an assistant adding a
// tag a person removed: nothing written, Row is empty).
type tagAddResult struct {
	Row    sqlcgen.AssetTag
	Action string
}

// addAssetTags writes every pair for the caller in one writer transaction
// (an MCP tag_assets batch is one transaction, not one per pair), then
// refreshes the projected rows of the written nodes and their descendants
// once, in that transaction. A batch that wrote nothing skips the refresh.
// Pairs must be normalised and their nodes checked by the caller. Audits
// and the SSE nudge follow the commit, one per written pair.
func (s *Server) addAssetTags(ctx context.Context, pairs []tagPair) ([]tagAddResult, error) {
	actor, err := s.enrichmentActor(ctx)
	if err != nil {
		return nil, err
	}
	results := make([]tagAddResult, len(pairs))
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var written []int64
		for i, pair := range pairs {
			wrote, err := s.addAssetTagTx(ctx, q, pair.NodeID, pair.Tag, actor, &results[i].Row, &results[i].Action)
			if err != nil {
				return err
			}
			if wrote {
				written = append(written, pair.NodeID)
			}
		}
		if len(written) == 0 {
			return nil
		}
		// A new row can reach descendants as lineage.
		slices.Sort(written)
		if _, err := tags.RefreshTx(ctx, q, slices.Compact(written)); err != nil {
			return err
		}
		// Re-read: a refresh never changes a user or assistant row, but
		// the returned row must be the stored one.
		for i, pair := range pairs {
			if results[i].Action == "hidden" {
				continue
			}
			row, err := q.GetAssetTag(ctx, sqlcgen.GetAssetTagParams{NodeID: pair.NodeID, Tag: pair.Tag})
			if err != nil {
				return err
			}
			results[i].Row = row
		}
		return nil
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("add tag", err)
	}
	for i, pair := range pairs {
		action := results[i].Action
		if action != "insert" && action != "claim" {
			continue
		}
		details := map[string]any{"tag": pair.Tag, "source": results[i].Row.Source}
		if action == "claim" {
			details["promoted"] = true
		}
		if err := s.writeEnrichmentAudit(ctx, audit.EventTagAdded, pair.NodeID, details); err != nil {
			return nil, err
		}
	}
	return results, nil
}

// addAssetTagTx writes tag for actor and reports whether it changed
// anything a refresh depends on. A person re-adding a tag they removed
// clears the hidden row; an assistant never re-adds it (action "hidden"):
// a person's removal outranks an assistant like it outranks a projection.
// A writer takes over a row held by a lower source (ClaimAssetTag: a person
// takes any non-user row, an assistant a projected one); otherwise an
// existing row is left as is.
func (s *Server) addAssetTagTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64, tag string, actor enrichmentActor, row *sqlcgen.AssetTag, action *string) (bool, error) {
	unhid := false
	if actor.Source == "user" {
		n, err := q.UnhideAssetTag(ctx, sqlcgen.UnhideAssetTagParams{NodeID: nodeID, Tag: tag})
		if err != nil {
			return false, err
		}
		unhid = n > 0
	} else {
		hidden, err := q.IsAssetTagHidden(ctx, sqlcgen.IsAssetTagHiddenParams{NodeID: nodeID, Tag: tag})
		if err != nil {
			return false, err
		}
		if hidden {
			*action = "hidden"
			return false, nil
		}
	}
	existing, err := q.GetAssetTag(ctx, sqlcgen.GetAssetTagParams{NodeID: nodeID, Tag: tag})
	if err == nil {
		if existing.Source == "user" || existing.Source == actor.Source {
			*row = existing
			return unhid, nil
		}
		claimed, err := q.ClaimAssetTag(ctx, sqlcgen.ClaimAssetTagParams{
			Source: actor.Source, CreatedByUserID: actor.UserID, PatID: actor.PatID,
			NodeID: nodeID, Tag: tag,
		})
		if errors.Is(err, sql.ErrNoRows) {
			*row = existing
			return unhid, nil
		}
		if err != nil {
			return false, err
		}
		if err := dirty.MarkTx(ctx, q, nodeID); err != nil {
			return false, err
		}
		*row = claimed
		*action = "claim"
		return true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	inserted, err := q.InsertAssetTag(ctx, sqlcgen.InsertAssetTagParams{
		NodeID: nodeID, Tag: tag, Source: actor.Source,
		CreatedByUserID: actor.UserID, PatID: actor.PatID,
	})
	if err != nil {
		if isUniqueViolation(err) {
			*row, err = q.GetAssetTag(ctx, sqlcgen.GetAssetTagParams{NodeID: nodeID, Tag: tag})
			return unhid, err
		}
		return false, err
	}
	if err := dirty.MarkTx(ctx, q, nodeID); err != nil {
		return false, err
	}
	*row = inserted
	*action = "insert"
	return true, nil
}

type DeleteAssetTagInput struct {
	ID  int64  `path:"id"`
	Tag string `path:"tag"`
}

type DeleteAssetTagOutput struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

func (s *Server) handleDeleteAssetTag(ctx context.Context, in *DeleteAssetTagInput) (*DeleteAssetTagOutput, error) {
	removed, _, reason, err := s.removeAssetTag(ctx, in.ID, in.Tag, false)
	if err != nil {
		return nil, err
	}
	if reason == "not_assistant" {
		return nil, huma.Error409Conflict("an assistant can only remove assistant tags")
	}
	if !removed {
		return nil, huma.Error404NotFound("tag not found")
	}
	return &DeleteAssetTagOutput{Body: struct {
		OK bool `json:"ok"`
	}{OK: true}}, nil
}

// removeAssetTag deletes one tag (removeAssetTags). The returned tag is the
// normalised form.
func (s *Server) removeAssetTag(ctx context.Context, id int64, raw string, assistantOnly bool) (bool, string, string, error) {
	tag, err := normalizeTag(raw)
	if err != nil {
		return false, "", "", err
	}
	if err := s.enrichmentNode(ctx, id); err != nil {
		return false, "", "", err
	}
	reasons, err := s.removeAssetTags(ctx, []tagPair{{NodeID: id, Tag: tag}}, assistantOnly)
	if err != nil {
		return false, "", "", err
	}
	return reasons[0] == "", tag, reasons[0], nil
}

// removeAssetTags deletes every pair in one writer transaction and returns
// one reason per pair: "" (removed), "missing", or "not_assistant".
// assistantOnly (always on for an assistant caller: anything else it
// deleted would be re-derived, or is a person's) leaves any non-assistant
// tag in place. A person's delete also hides the tag (asset_tags_hidden),
// so neither the file's keywords nor lineage bring it back; an assistant's
// does not, and the single refresh at the end re-derives a lower source (a
// file keyword, a parent's tag) in the same transaction. A batch that
// removed nothing skips the refresh. Pairs must be normalised and their
// nodes checked by the caller.
func (s *Server) removeAssetTags(ctx context.Context, pairs []tagPair, assistantOnly bool) ([]string, error) {
	actor, err := s.enrichmentActor(ctx)
	if err != nil {
		return nil, err
	}
	reasons := make([]string, len(pairs))
	sources := make([]string, len(pairs))
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var removed []int64
		for i, pair := range pairs {
			reasons[i] = "missing"
			existing, err := q.GetAssetTag(ctx, sqlcgen.GetAssetTagParams{NodeID: pair.NodeID, Tag: pair.Tag})
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if (assistantOnly || actor.Source != "user") && existing.Source != "assistant" {
				reasons[i] = "not_assistant"
				continue
			}
			n, err := q.DeleteAssetTag(ctx, sqlcgen.DeleteAssetTagParams{NodeID: pair.NodeID, Tag: pair.Tag})
			if err != nil {
				return err
			}
			if n == 0 {
				continue
			}
			reasons[i], sources[i] = "", existing.Source
			removed = append(removed, pair.NodeID)
			if err := dirty.MarkTx(ctx, q, pair.NodeID); err != nil {
				return err
			}
			if actor.Source == "user" {
				if err := q.HideAssetTag(ctx, sqlcgen.HideAssetTagParams{NodeID: pair.NodeID, Tag: pair.Tag}); err != nil {
					return err
				}
			}
		}
		if len(removed) == 0 {
			return nil
		}
		slices.Sort(removed)
		_, err := tags.RefreshTx(ctx, q, slices.Compact(removed))
		return err
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("delete tag", err)
	}
	// An assistant's delete hides nothing: a tag an enabled tag rule
	// assigns there comes back as auto with the next rule sweep.
	if actor.Source != "user" && s.tagRules != nil && slices.Contains(reasons, "") {
		s.tagRules.RequestRuleSweep()
	}
	for i, pair := range pairs {
		if reasons[i] != "" {
			continue
		}
		if err := s.writeEnrichmentAudit(ctx, audit.EventTagRemoved, pair.NodeID, map[string]any{"tag": pair.Tag, "source": sources[i]}); err != nil {
			return nil, err
		}
	}
	return reasons, nil
}

type ListAnnotationsOutput struct {
	Body struct {
		Annotations []annotationDTO `json:"annotations"`
	}
}

func (s *Server) handleListAssetAnnotations(ctx context.Context, in *AssetPathInput) (*ListAnnotationsOutput, error) {
	if err := s.enrichmentNode(ctx, in.ID); err != nil {
		return nil, err
	}
	rows, err := s.db.Reader.ListAssetAnnotations(ctx, in.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("list annotations", err)
	}
	out := &ListAnnotationsOutput{}
	out.Body.Annotations = make([]annotationDTO, len(rows))
	for i, row := range rows {
		out.Body.Annotations[i] = toAnnotationDTO(row)
	}
	return out, nil
}

type PutDescriptionInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Text  string `json:"text"`
		Model string `json:"model,omitempty"`
		// Source is accepted and ignored. The server derives user vs assistant.
		Source string `json:"source,omitempty"`
	}
}

type PutDescriptionOutput struct {
	Body annotationDTO
}

func (s *Server) handlePutAssetDescription(ctx context.Context, in *PutDescriptionInput) (*PutDescriptionOutput, error) {
	text, err := normalizeDescription(in.Body.Text)
	if err != nil {
		return nil, err
	}
	model := strings.TrimSpace(in.Body.Model)
	if utf8.RuneCountInString(model) > modelMaxRunes {
		return nil, huma.Error400BadRequest("model must be at most 128 characters")
	}
	if err := s.enrichmentNode(ctx, in.ID); err != nil {
		return nil, err
	}
	actor, err := s.enrichmentActor(ctx)
	if err != nil {
		return nil, err
	}
	var modelArg sql.NullString
	if model != "" {
		modelArg = sql.NullString{String: model, Valid: true}
	}
	var row sqlcgen.AssetAnnotation
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		old, err := q.ListAssetAnnotations(ctx, in.ID)
		if err != nil {
			return err
		}
		row, err = q.UpsertAssetDescription(ctx, sqlcgen.UpsertAssetDescriptionParams{
			NodeID: in.ID, Text: text, Source: actor.Source, Model: modelArg,
			CreatedByUserID: actor.UserID, PatID: actor.PatID,
		})
		if err != nil || hasAnnotation(old, row) {
			return err
		}
		return dirty.MarkTx(ctx, q, in.ID)
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("set description", err)
	}
	if err := s.writeEnrichmentAudit(ctx, audit.EventDescriptionSet, in.ID, map[string]any{
		"source": row.Source,
	}); err != nil {
		return nil, err
	}
	return &PutDescriptionOutput{Body: toAnnotationDTO(row)}, nil
}

// setAssetNote backs the MCP set_note tool; there is no REST route. An
// assistant caller replaces its own earlier note on the node (one per
// node, like a description). A user note is never touched: the update
// only matches source = 'assistant' rows, so a caller whose source is
// user (a PAT that is not MCP-only) adds a note instead.
func (s *Server) setAssetNote(ctx context.Context, nodeID int64, rawText, rawModel string) (annotationDTO, error) {
	text := strings.TrimSpace(rawText)
	if text == "" || utf8.RuneCountInString(text) > descriptionMaxRunes {
		return annotationDTO{}, huma.Error400BadRequest("note must be 1 to 4000 characters")
	}
	model := strings.TrimSpace(rawModel)
	if utf8.RuneCountInString(model) > modelMaxRunes {
		return annotationDTO{}, huma.Error400BadRequest("model must be at most 128 characters")
	}
	if err := s.enrichmentNode(ctx, nodeID); err != nil {
		return annotationDTO{}, err
	}
	actor, err := s.enrichmentActor(ctx)
	if err != nil {
		return annotationDTO{}, err
	}
	var modelArg sql.NullString
	if model != "" {
		modelArg = sql.NullString{String: model, Valid: true}
	}
	var row sqlcgen.AssetAnnotation
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		old, err := q.ListAssetAnnotations(ctx, nodeID)
		if err != nil {
			return err
		}
		// A note's text is searched, so a rule can match on it.
		mark := func() error {
			if err != nil || hasAnnotation(old, row) {
				return err
			}
			return dirty.MarkTx(ctx, q, nodeID)
		}
		if actor.Source == "assistant" {
			row, err = q.UpdateAssistantNote(ctx, sqlcgen.UpdateAssistantNoteParams{
				NodeID: nodeID, Text: text, Model: modelArg,
				CreatedByUserID: actor.UserID, PatID: actor.PatID,
			})
			if !errors.Is(err, sql.ErrNoRows) {
				return mark()
			}
		}
		row, err = q.InsertAssetNote(ctx, sqlcgen.InsertAssetNoteParams{
			NodeID: nodeID, Text: text, Source: actor.Source, Model: modelArg,
			CreatedByUserID: actor.UserID, PatID: actor.PatID,
		})
		return mark()
	})
	if err != nil {
		return annotationDTO{}, huma.Error500InternalServerError("set note", err)
	}
	if err := s.writeEnrichmentAudit(ctx, audit.EventNoteSet, nodeID, map[string]any{
		"source": row.Source,
	}); err != nil {
		return annotationDTO{}, err
	}
	return toAnnotationDTO(row), nil
}

type ListTagsOutput struct {
	Body struct {
		Tags []struct {
			Tag   string `json:"tag"`
			Count int64  `json:"count"`
		} `json:"tags"`
	}
}

func (s *Server) handleListTags(ctx context.Context, _ *struct{}) (*ListTagsOutput, error) {
	rows, err := s.db.Reader.ListTagCounts(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list tags", err)
	}
	out := &ListTagsOutput{}
	out.Body.Tags = make([]struct {
		Tag   string `json:"tag"`
		Count int64  `json:"count"`
	}, len(rows))
	for i, row := range rows {
		out.Body.Tags[i].Tag = row.Tag
		out.Body.Tags[i].Count = row.Count
	}
	return out, nil
}

type RevertAssistantTagsInput struct {
	Body struct {
		Source string `json:"source"`
		PatID  int64  `json:"patId,omitempty"`
		Since  int64  `json:"since,omitempty"`
	}
}

type RevertAssistantTagsOutput struct {
	Body struct {
		TagsRemoved        int64 `json:"tagsRemoved"`
		AnnotationsRemoved int64 `json:"annotationsRemoved"`
	}
}

func (s *Server) handleRevertAssistantTags(ctx context.Context, in *RevertAssistantTagsInput) (*RevertAssistantTagsOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	if in.Body.Source != "assistant" {
		return nil, huma.Error400BadRequest("revert source must be assistant")
	}
	var patID sql.NullInt64
	if in.Body.PatID > 0 {
		patID = sql.NullInt64{Int64: in.Body.PatID, Valid: true}
	}
	var since sql.NullInt64
	if in.Body.Since > 0 {
		since = sql.NullInt64{Int64: in.Body.Since, Valid: true}
	}
	params := sqlcgen.DeleteAssistantTagsParams{PatID: patID, SinceUnix: since}
	var tagsRemoved, notesRemoved int64
	var revertedNodes []int64
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		nodeIDs, err := q.DeleteAssistantTags(ctx, params)
		if err != nil {
			return err
		}
		revertedNodes = slices.Clone(nodeIDs)
		tagsRemoved = int64(len(nodeIDs))
		if err := dirty.MarkTx(ctx, q, nodeIDs...); err != nil {
			return err
		}
		// A reverted tag that is also a file keyword or a parent's tag
		// comes back as that lower source.
		slices.Sort(nodeIDs)
		if _, err := tags.RefreshTx(ctx, q, slices.Compact(nodeIDs)); err != nil {
			return err
		}
		noted, err := q.DeleteAssistantAnnotations(ctx, sqlcgen.DeleteAssistantAnnotationsParams{
			PatID: patID, SinceUnix: since,
		})
		if err != nil {
			return err
		}
		notesRemoved = int64(len(noted))
		slices.Sort(noted)
		return dirty.MarkTx(ctx, q, slices.Compact(noted)...)
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("revert assistant tags", err)
	}
	s.markSidecars(revertedNodes...)
	// A reverted tag an enabled tag rule assigns comes back as auto with
	// the next rule sweep (the refresh above only re-derives catalog, embedded
	// and lineage rows).
	if tagsRemoved > 0 && s.tagRules != nil {
		s.tagRules.RequestRuleSweep()
	}
	if err := s.writeEnrichmentAudit(ctx, audit.EventTagsReverted, 0, map[string]any{
		"patId": in.Body.PatID, "since": in.Body.Since,
		"tagsRemoved": tagsRemoved, "annotationsRemoved": notesRemoved,
	}); err != nil {
		return nil, err
	}
	out := &RevertAssistantTagsOutput{}
	out.Body.TagsRemoved = tagsRemoved
	out.Body.AnnotationsRemoved = notesRemoved
	return out, nil
}

func (s *Server) writeEnrichmentAudit(ctx context.Context, event string, nodeID int64, details map[string]any) error {
	if s.audit != nil {
		resourceID := ""
		if nodeID != 0 {
			resourceID = strconv.FormatInt(nodeID, 10)
		}
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), event, "asset", resourceID, details); err != nil {
			// Logged here because the 500 below does not carry the cause, and
			// some callers have an error of their own to return.
			if s.log != nil {
				s.log.Error("audit write failed", "event", event, "nodeID", nodeID, "err", sanitizeForLog(err.Error()))
			}
			return huma.Error500InternalServerError("write audit", err)
		}
	}
	switch event {
	case audit.EventFieldSet, audit.EventFieldCleared, audit.EventTagAdded, audit.EventTagRemoved:
		// A person changed a value the sidecar write-back carries. pick is
		// not one (nothing writes lc:flag), so it must not cause a rewrite.
		if details["field"] != fields.Pick {
			s.markSidecars(nodeID)
		}
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return nil
}

func isUniqueViolation(err error) bool {
	var se sqlite3.Error
	return errors.As(err, &se) && se.ExtendedCode == sqlite3.ErrConstraintUnique
}

// hasAnnotation reports whether rows already held row's text, so writing it
// changed nothing a filter reads.
func hasAnnotation(rows []sqlcgen.AssetAnnotation, row sqlcgen.AssetAnnotation) bool {
	return slices.ContainsFunc(rows, func(r sqlcgen.AssetAnnotation) bool {
		return r.ID == row.ID && r.Text == row.Text
	})
}
