package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

// Tag-rule suggestions (docs/smart-search.md "Tag rule suggestions"): an
// admin runs a job that scores a built-in vocabulary against the CLIP index
// (smartsearch.Worker.StartSuggestions, recorded in the jobs list), reads
// the proposals, and accepts one as a disabled rule to preview and enable
// in the editor. Every route is an admin's, GET included: RequireAdmin
// lets any GET through, so each handler checks for itself.

// errSuggestionExists is returned inside the accept transaction when a
// rule already uses the prompt.
var errSuggestionExists = errors.New("a tag rule already uses this prompt")

// tagRuleSuggestionsAdmin resolves the admin person behind a suggestion
// request: machines, non-admins and assistants are refused.
func (s *Server) tagRuleSuggestionsAdmin(ctx context.Context) (int64, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return 0, err
	}
	return s.tagRuleEditor(ctx)
}

type tagRuleSuggestionDTO struct {
	Prompt string `json:"prompt"`
	// TagName is the (German) tag an accepted rule assigns.
	TagName string `json:"tagName"`
	// MatchCount is how many assets scored at or above the suggestion
	// threshold when the job ran.
	MatchCount int64 `json:"matchCount"`
	// SampleNodeIDs are up to five of them (asset ids), best first.
	SampleNodeIDs []int64 `json:"sampleNodeIds"`
}

type ListTagRuleSuggestionsOutput struct {
	Body struct {
		Suggestions []tagRuleSuggestionDTO `json:"suggestions"`
		// Job is the latest suggestion job, absent before the first run.
		Job *scanJobDTO `json:"job,omitempty"`
	}
}

func (s *Server) handleListTagRuleSuggestions(ctx context.Context, _ *struct{}) (*ListTagRuleSuggestionsOutput, error) {
	if _, err := s.tagRuleSuggestionsAdmin(ctx); err != nil {
		return nil, err
	}
	out := &ListTagRuleSuggestionsOutput{}
	out.Body.Suggestions = []tagRuleSuggestionDTO{}
	err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		rows, err := q.ListTagRuleSuggestions(ctx)
		if err != nil {
			return err
		}
		for _, r := range rows {
			ids := []int64{}
			if err := json.Unmarshal([]byte(r.SampleNodeIds), &ids); err != nil || ids == nil {
				ids = []int64{}
			}
			out.Body.Suggestions = append(out.Body.Suggestions, tagRuleSuggestionDTO{
				Prompt: r.Prompt, TagName: r.Tag, MatchCount: r.MatchCount, SampleNodeIDs: ids,
			})
		}
		job, err := q.GetLatestJobByKind(ctx, smartsearch.SuggestJobKind)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		dto := scanJobToDTO(job)
		out.Body.Job = &dto
		return nil
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("list tag rule suggestions", err)
	}
	return out, nil
}

type RunTagRuleSuggestionsOutput struct {
	Body struct {
		// JobID is the scan_jobs id of the started job (GET /api/v1/jobs).
		JobID int64 `json:"jobId"`
	}
}

func (s *Server) handleRunTagRuleSuggestions(ctx context.Context, _ *struct{}) (*RunTagRuleSuggestionsOutput, error) {
	userID, err := s.tagRuleSuggestionsAdmin(ctx)
	if err != nil {
		return nil, err
	}
	if s.tagSuggest == nil {
		return nil, huma.Error503ServiceUnavailable("smart search is not available on this server")
	}
	jobID, err := s.tagSuggest.StartSuggestions(ctx, userID)
	switch {
	case errors.Is(err, smartsearch.ErrSuggestRunning):
		return nil, huma.Error409Conflict("a tag suggestion job is already running")
	case errors.Is(err, smartsearch.ErrSuggestOff):
		return nil, huma.Error503ServiceUnavailable("smart search is off: enable smartSearch.enabled and set faces.mlUrl (the Immich ML service)")
	case errors.Is(err, smartsearch.ErrModel):
		return nil, huma.Error503ServiceUnavailable("smart search is loading its index; try again shortly")
	case err != nil:
		return nil, huma.Error500InternalServerError("start tag suggestion job", err)
	}
	if s.audit != nil {
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), audit.EventTagRuleSuggestionsRun, "scan_job",
			strconv.FormatInt(jobID, 10), map[string]any{"jobId": jobID}); err != nil {
			return nil, huma.Error500InternalServerError("write audit", err)
		}
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	out := &RunTagRuleSuggestionsOutput{}
	out.Body.JobID = jobID
	return out, nil
}

type AcceptTagRuleSuggestionInput struct {
	Prompt string `path:"prompt" doc:"The suggestion's prompt, URL-encoded"`
}

// handleAcceptTagRuleSuggestion turns a suggestion into a disabled rule
// (its prompt, tag and the suggestion threshold); the admin previews and
// enables it in the editor. The suggestion row goes with it.
func (s *Server) handleAcceptTagRuleSuggestion(ctx context.Context, in *AcceptTagRuleSuggestionInput) (*TagRuleOutput, error) {
	userID, err := s.tagRuleSuggestionsAdmin(ctx)
	if err != nil {
		return nil, err
	}
	prompt := strings.TrimSpace(in.Prompt)
	var rule sqlcgen.TagRule
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		sug, err := q.GetTagRuleSuggestion(ctx, prompt)
		if err != nil {
			return err
		}
		n, err := q.CountTagRulesWithPrompt(ctx, sug.Prompt)
		if err != nil {
			return err
		}
		if n > 0 {
			return errSuggestionExists
		}
		rule, err = q.InsertTagRule(ctx, sqlcgen.InsertTagRuleParams{
			Tag: sug.Tag, Prompt: sug.Prompt, Threshold: sug.Threshold, Enabled: 0, CreatedByUserID: userID,
		})
		if err != nil {
			return err
		}
		return q.DeleteTagRuleSuggestion(ctx, sug.Prompt)
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, huma.Error404NotFound("tag rule suggestion not found")
	case errors.Is(err, errSuggestionExists):
		return nil, huma.Error409Conflict(errSuggestionExists.Error())
	case err != nil:
		return nil, huma.Error500InternalServerError("accept tag rule suggestion", err)
	}
	if err := s.tagRuleChangedDetail(ctx, audit.EventTagRuleCreated, rule, map[string]any{"suggested": true}); err != nil {
		return nil, err
	}
	return &TagRuleOutput{Body: toTagRuleDTO(rule)}, nil
}
