package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
	"github.com/s3ntin3l8/branchdam/internal/tags"
)

// Tag rules (docs/smart-search.md "Tag rules"): a CLIP text prompt that
// auto-tags every indexed asset scoring at or above a threshold. The
// smart-search worker applies them; these routes manage and preview them.
// Writes and previews are a person's (tagRuleEditor) and, being outside
// the enrichment allowlist, an admin's (RequireAdmin).

const (
	tagRulePromptMaxRunes = 256
	tagRulePreviewTop     = 20
)

type tagRuleDTO struct {
	ID        int64   `json:"id"`
	Tag       string  `json:"tag"`
	Prompt    string  `json:"prompt"`
	Threshold float64 `json:"threshold"`
	Enabled   bool    `json:"enabled"`
	// CreatedByUserID is the person who created the rule.
	CreatedByUserID int64 `json:"createdByUserId"`
	CreatedAt       int64 `json:"createdAt"`
	UpdatedAt       int64 `json:"updatedAt"`
}

func toTagRuleDTO(r sqlcgen.TagRule) tagRuleDTO {
	return tagRuleDTO{
		ID: r.ID, Tag: r.Tag, Prompt: r.Prompt, Threshold: r.Threshold, Enabled: r.Enabled == 1,
		CreatedByUserID: r.CreatedByUserID, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

// tagRuleBody is the create/update body. A missing enabled means true on
// create and the stored value on update.
type tagRuleBody struct {
	Tag    string `json:"tag" doc:"The tag to assign; normalised like an asset tag"`
	Prompt string `json:"prompt" doc:"The CLIP text prompt, 1 to 256 characters"`
	// Threshold is the CLIP cosine score (best frame) at or above which an
	// asset gets the tag.
	Threshold float64 `json:"threshold" minimum:"0" maximum:"1"`
	Enabled   *bool   `json:"enabled,omitempty" doc:"Defaults to true on create; omitted on update keeps the rule's current state"`
}

type tagRuleFields struct {
	tag, prompt string
	threshold   float64
	enabled     int64
}

func normalizeTagRulePrompt(raw string) (string, error) {
	prompt := strings.TrimSpace(raw)
	if prompt == "" || utf8.RuneCountInString(prompt) > tagRulePromptMaxRunes {
		return "", huma.Error400BadRequest("prompt must be 1 to 256 characters")
	}
	for _, r := range prompt {
		if unicode.IsControl(r) {
			return "", huma.Error400BadRequest("prompt must not contain control characters")
		}
	}
	return prompt, nil
}

func validTagRuleThreshold(t float64) error {
	if math.IsNaN(t) || t < 0 || t > 1 {
		return huma.Error400BadRequest("threshold must be 0 to 1")
	}
	return nil
}

func (b tagRuleBody) normalize() (tagRuleFields, error) {
	tag, err := tags.Normalize(b.Tag)
	if err != nil {
		return tagRuleFields{}, huma.Error400BadRequest(err.Error())
	}
	prompt, err := normalizeTagRulePrompt(b.Prompt)
	if err != nil {
		return tagRuleFields{}, err
	}
	if err := validTagRuleThreshold(b.Threshold); err != nil {
		return tagRuleFields{}, err
	}
	f := tagRuleFields{tag: tag, prompt: prompt, threshold: b.Threshold, enabled: 1}
	if b.Enabled != nil && !*b.Enabled {
		f.enabled = 0
	}
	return f, nil
}

// tagRuleEditor resolves the person behind a tag rule write or preview.
// Assistants (OAuth MCP sessions, mcp:* tokens) and devices are refused:
// a rule tags the whole library.
func (s *Server) tagRuleEditor(ctx context.Context) (int64, error) {
	actor, err := s.enrichmentActor(ctx)
	if err != nil {
		return 0, err
	}
	if actor.Source != "user" {
		return 0, huma.Error403Forbidden("tag rules are managed by a person")
	}
	return actor.UserID, nil
}

type ListTagRulesOutput struct {
	Body struct {
		Rules []tagRuleDTO `json:"rules"`
	}
}

func (s *Server) handleListTagRules(ctx context.Context, _ *struct{}) (*ListTagRulesOutput, error) {
	if _, err := s.enrichmentActor(ctx); err != nil {
		return nil, err
	}
	rows, err := s.db.Reader.ListTagRules(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list tag rules", err)
	}
	out := &ListTagRulesOutput{}
	out.Body.Rules = make([]tagRuleDTO, len(rows))
	for i, r := range rows {
		out.Body.Rules[i] = toTagRuleDTO(r)
	}
	return out, nil
}

type CreateTagRuleInput struct {
	Body tagRuleBody
}

type TagRuleOutput struct {
	Body tagRuleDTO
}

func (s *Server) handleCreateTagRule(ctx context.Context, in *CreateTagRuleInput) (*TagRuleOutput, error) {
	f, err := in.Body.normalize()
	if err != nil {
		return nil, err
	}
	userID, err := s.tagRuleEditor(ctx)
	if err != nil {
		return nil, err
	}
	var rule sqlcgen.TagRule
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
		rule, err = q.InsertTagRule(ctx, sqlcgen.InsertTagRuleParams{
			Tag: f.tag, Prompt: f.prompt, Threshold: f.threshold, Enabled: f.enabled, CreatedByUserID: userID,
		})
		return err
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("create tag rule", err)
	}
	if err := s.tagRuleChanged(ctx, audit.EventTagRuleCreated, rule); err != nil {
		return nil, err
	}
	return &TagRuleOutput{Body: toTagRuleDTO(rule)}, nil
}

type UpdateTagRuleInput struct {
	ID   int64 `path:"id"`
	Body tagRuleBody
}

func (s *Server) handleUpdateTagRule(ctx context.Context, in *UpdateTagRuleInput) (*TagRuleOutput, error) {
	f, err := in.Body.normalize()
	if err != nil {
		return nil, err
	}
	if _, err := s.tagRuleEditor(ctx); err != nil {
		return nil, err
	}
	var rule sqlcgen.TagRule
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
		if in.Body.Enabled == nil {
			cur, err := q.GetTagRule(ctx, in.ID)
			if err != nil {
				return err
			}
			f.enabled = cur.Enabled
		}
		rule, err = q.UpdateTagRule(ctx, sqlcgen.UpdateTagRuleParams{
			ID: in.ID, Tag: f.tag, Prompt: f.prompt, Threshold: f.threshold, Enabled: f.enabled,
		})
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("tag rule not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("update tag rule", err)
	}
	if err := s.tagRuleChanged(ctx, audit.EventTagRuleUpdated, rule); err != nil {
		return nil, err
	}
	return &TagRuleOutput{Body: toTagRuleDTO(rule)}, nil
}

type TagRulePathInput struct {
	ID int64 `path:"id"`
}

func (s *Server) handleDeleteTagRule(ctx context.Context, in *TagRulePathInput) (*OKOutput, error) {
	if _, err := s.tagRuleEditor(ctx); err != nil {
		return nil, err
	}
	var rule sqlcgen.TagRule
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
		rule, err = q.GetTagRule(ctx, in.ID)
		if err != nil {
			return err
		}
		_, err = q.DeleteTagRule(ctx, in.ID)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("tag rule not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("delete tag rule", err)
	}
	if err := s.tagRuleChanged(ctx, audit.EventTagRuleDeleted, rule); err != nil {
		return nil, err
	}
	return okOutput(), nil
}

// tagRuleChanged audits a rule write, asks the worker to re-sweep the
// auto tags, and tells open pages to re-fetch.
func (s *Server) tagRuleChanged(ctx context.Context, event string, r sqlcgen.TagRule) error {
	return s.tagRuleChangedDetail(ctx, event, r, nil)
}

// tagRuleChangedDetail is tagRuleChanged with extra audit detail.
func (s *Server) tagRuleChangedDetail(ctx context.Context, event string, r sqlcgen.TagRule, extra map[string]any) error {
	if s.tagRules != nil {
		s.tagRules.RequestRuleSweep()
	}
	if s.audit != nil {
		detail := map[string]any{
			"tag": r.Tag, "prompt": r.Prompt, "threshold": r.Threshold, "enabled": r.Enabled == 1,
		}
		for k, v := range extra {
			detail[k] = v
		}
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), event, "tag_rule", strconv.FormatInt(r.ID, 10), detail); err != nil {
			return huma.Error500InternalServerError("write audit", err)
		}
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return nil
}

type tagRuleMatchDTO struct {
	AssetID        int64   `json:"assetId"`
	NodeUUID       string  `json:"nodeUuid"`
	FileName       string  `json:"fileName"`
	LifecycleState string  `json:"lifecycleState"`
	Score          float64 `json:"score"`
	// FrameMs is the offset of the best-scoring frame (0 for a still).
	FrameMs int64 `json:"frameMs"`
	// ThumbUpdatedAt moves when the thumbnail is regenerated (cache-buster).
	ThumbUpdatedAt int64 `json:"thumbUpdatedAt,omitempty"`
}

type TagRulePreviewOutput struct {
	Body struct {
		// Count is how many assets the rule would tag now.
		Count int `json:"count"`
		// Model is the CLIP model the scores come from.
		Model string `json:"model"`
		// Matches are the best 20 of them, best first.
		Matches []tagRuleMatchDTO `json:"matches"`
	}
}

type PreviewTagRuleInput struct {
	Body struct {
		Prompt    string  `json:"prompt" doc:"The CLIP text prompt, 1 to 256 characters"`
		Threshold float64 `json:"threshold" minimum:"0" maximum:"1"`
	}
}

// handlePreviewTagRule scores an unsaved prompt and threshold. Writes
// nothing.
func (s *Server) handlePreviewTagRule(ctx context.Context, in *PreviewTagRuleInput) (*TagRulePreviewOutput, error) {
	prompt, err := normalizeTagRulePrompt(in.Body.Prompt)
	if err != nil {
		return nil, err
	}
	if err := validTagRuleThreshold(in.Body.Threshold); err != nil {
		return nil, err
	}
	if _, err := s.tagRuleEditor(ctx); err != nil {
		return nil, err
	}
	return s.previewTagRule(ctx, prompt, in.Body.Threshold)
}

// handlePreviewSavedTagRule scores a saved rule's prompt and threshold
// (whether or not it is enabled). Writes nothing.
func (s *Server) handlePreviewSavedTagRule(ctx context.Context, in *TagRulePathInput) (*TagRulePreviewOutput, error) {
	if _, err := s.tagRuleEditor(ctx); err != nil {
		return nil, err
	}
	rule, err := s.db.Reader.GetTagRule(ctx, in.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("tag rule not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get tag rule", err)
	}
	return s.previewTagRule(ctx, rule.Prompt, rule.Threshold)
}

// previewTagRule scores prompt the way the worker assigns it: against
// every live indexed asset's own frames, or a paired RAW's JPEG's (a proxy
// gets the tag through lineage, not here), keeping scores at or above threshold.
func (s *Server) previewTagRule(ctx context.Context, prompt string, threshold float64) (*TagRulePreviewOutput, error) {
	cfg, vec, err := s.smartSearchVector(ctx, prompt)
	if err != nil {
		return nil, err
	}
	// The index drops a trashed asset only at the worker's next pass.
	ids, err := s.db.Reader.ListLiveClipNodeIDs(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list live assets", err)
	}
	if ids == nil {
		ids = []int64{} // nil would score the whole index
	}
	// A paired RAW gets the tag through its JPEG, as the worker assigns it.
	pairs, err := s.db.Reader.ListClipRawStills(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list camera pairs", err)
	}
	stills := make(map[int64][]int64, len(pairs))
	for _, p := range pairs {
		stills[p.RawID] = []int64{p.StillID}
	}
	matches, err := s.smartSearch.Index().Search(smartsearch.Query{Model: cfg.Model, Vec: vec, IDs: ids, Masters: stills, MinScore: threshold})
	if errors.Is(err, smartsearch.ErrModel) || errors.Is(err, smartsearch.ErrDimension) {
		return nil, huma.Error503ServiceUnavailable("smart search is loading its index for model " + cfg.Model + "; try again shortly")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("score tag rule", err)
	}
	out := &TagRulePreviewOutput{}
	out.Body.Count, out.Body.Model = len(matches), cfg.Model
	out.Body.Matches = []tagRuleMatchDTO{}
	for _, m := range matches {
		if len(out.Body.Matches) == tagRulePreviewTop {
			break
		}
		node, err := s.db.Reader.GetMediaNodeByID(ctx, m.NodeID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, huma.Error500InternalServerError("load asset", err)
		}
		_, thumbUpdated := s.listedThumb(node.FilePath, node.ThumbState, thumbUpdatedAt(node))
		out.Body.Matches = append(out.Body.Matches, tagRuleMatchDTO{
			AssetID: node.ID, NodeUUID: node.NodeUuid, FileName: node.FileName, LifecycleState: node.LifecycleState,
			Score: m.Score, FrameMs: m.FrameMs, ThumbUpdatedAt: thumbUpdated,
		})
	}
	return out, nil
}
