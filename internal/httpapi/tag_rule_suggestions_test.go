package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

type fakeSuggester struct {
	calls  []int64
	jobID  int64
	err    error
	userID int64
}

func (f *fakeSuggester) StartSuggestions(_ context.Context, userID int64) (int64, error) {
	f.calls = append(f.calls, userID)
	f.userID = userID
	return f.jobID, f.err
}

func TestTagRuleSuggestionsRoutes(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	adminCookie, adminID := mintSessionForUser(t, database, srv.localAuth.users, "sugadmin", true, "local")
	userCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "suguser", false, "local")
	sweeps := &sweepCounter{}
	srv.tagRules = sweeps
	suggester := &fakeSuggester{jobID: 42}
	srv.tagSuggest = suggester

	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, s := range []sqlcgen.InsertTagRuleSuggestionParams{
			{Prompt: "aerial shot", Tag: "luftaufnahme", Threshold: smartsearch.DefaultRuleThreshold, MatchCount: 12, SampleNodeIds: "[5,4,3]", Model: "m"},
			{Prompt: "beach", Tag: "strand", Threshold: smartsearch.DefaultRuleThreshold, MatchCount: 30, SampleNodeIds: "[9]", Model: "m"},
		} {
			if err := q.InsertTagRuleSuggestion(ctx, s); err != nil {
				return err
			}
		}
		return nil
	}))

	handler := srv.Handler()
	send := func(method, path, cookie string) *httptest.ResponseRecorder {
		t.Helper()
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(method, path, cookie, nil))
		return rr
	}
	type listBody struct {
		Suggestions []tagRuleSuggestionDTO `json:"suggestions"`
		Job         *scanJobDTO            `json:"job"`
	}
	list := func() listBody {
		t.Helper()
		rr := send(http.MethodGet, "/api/v1/tag-rules/suggestions", adminCookie)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var b listBody
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &b))
		return b
	}
	auditCount := func() int64 {
		n, err := database.Reader.CountActorAudit(ctx, sqlcgen.CountActorAuditParams{})
		require.NoError(t, err)
		return n
	}

	// Admin only, GET included (RequireAdmin alone lets any GET through).
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/tag-rules/suggestions"},
		{http.MethodPost, "/api/v1/tag-rules/suggestions/run"},
		{http.MethodPost, "/api/v1/tag-rules/suggestions/beach/accept"},
	} {
		rr := send(c.method, c.path, userCookie)
		require.Equal(t, http.StatusForbidden, rr.Code, "%s %s: %s", c.method, c.path, rr.Body.String())
	}
	require.Empty(t, suggester.calls)

	// The list: most matches first, samples as ids, no job yet.
	b := list()
	require.Nil(t, b.Job)
	require.Len(t, b.Suggestions, 2)
	require.Equal(t, tagRuleSuggestionDTO{Prompt: "beach", TagName: "strand", MatchCount: 30, SampleNodeIDs: []int64{9}}, b.Suggestions[0])
	require.Equal(t, []int64{5, 4, 3}, b.Suggestions[1].SampleNodeIDs)

	// Run: starts the job as the admin, audited.
	before := auditCount()
	rr := send(http.MethodPost, "/api/v1/tag-rules/suggestions/run", adminCookie)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var run struct {
		JobID int64 `json:"jobId"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &run))
	require.EqualValues(t, 42, run.JobID)
	require.Equal(t, adminID, suggester.userID)
	require.Equal(t, before+1, auditCount())
	entries, _, err := srv.audit.ListActivity(ctx, audit.Filter{}, 1, 0)
	require.NoError(t, err)
	require.Equal(t, audit.EventTagRuleSuggestionsRun, entries[0].Event)
	suggester.err = smartsearch.ErrSuggestRunning
	rr = send(http.MethodPost, "/api/v1/tag-rules/suggestions/run", adminCookie)
	require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	suggester.err = smartsearch.ErrSuggestOff
	rr = send(http.MethodPost, "/api/v1/tag-rules/suggestions/run", adminCookie)
	require.Equal(t, http.StatusServiceUnavailable, rr.Code, rr.Body.String())

	// The latest job shows with the list.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{Kind: smartsearch.SuggestJobKind})
		return err
	}))
	b = list()
	require.NotNil(t, b.Job)
	require.Equal(t, smartsearch.SuggestJobKind, b.Job.Kind)
	require.Equal(t, "RUNNING", b.Job.State)

	// Accept a multi-word prompt (percent-encoded in the path): a disabled
	// rule with the suggestion's tag and threshold, audited, and the
	// suggestion is gone.
	before = auditCount()
	rr = send(http.MethodPost, "/api/v1/tag-rules/suggestions/aerial%20shot/accept", adminCookie)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var rule tagRuleDTO
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &rule))
	require.Equal(t, "aerial shot", rule.Prompt)
	require.Equal(t, "luftaufnahme", rule.Tag)
	require.False(t, rule.Enabled)
	require.Equal(t, smartsearch.DefaultRuleThreshold, rule.Threshold)
	require.Equal(t, adminID, rule.CreatedByUserID)
	require.Equal(t, before+1, auditCount())
	entries, _, err = srv.audit.ListActivity(ctx, audit.Filter{}, 1, 0)
	require.NoError(t, err)
	require.Equal(t, audit.EventTagRuleCreated, entries[0].Event)
	b = list()
	require.Len(t, b.Suggestions, 1)
	require.Equal(t, "beach", b.Suggestions[0].Prompt)
	rr = send(http.MethodPost, "/api/v1/tag-rules/suggestions/aerial%20shot/accept", adminCookie)
	require.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())

	// A prompt that gained a rule since the job ran: hidden from the list,
	// and accepting it is a conflict. Prompts compare case-insensitively.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.InsertTagRule(ctx, sqlcgen.InsertTagRuleParams{Tag: "beach", Prompt: "Beach", Threshold: 0.3, Enabled: 1, CreatedByUserID: adminID})
		return err
	}))
	require.Empty(t, list().Suggestions)
	rr = send(http.MethodPost, "/api/v1/tag-rules/suggestions/beach/accept", adminCookie)
	require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	rules, err := database.Reader.ListTagRules(ctx)
	require.NoError(t, err)
	require.Len(t, rules, 2)
}
