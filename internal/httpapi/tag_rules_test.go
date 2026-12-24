package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

type sweepCounter struct{ n int }

func (s *sweepCounter) RequestRuleSweep() { s.n++ }

func TestTagRulesCRUDAndPreview(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "ruleadmin", true, "local")
	userCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "ruleuser", false, "local")
	const model = "ViT-B-32__openai"
	cfg := smartsearch.Config{Enabled: true, MLURL: "http://ml.invalid:3003", Model: model, MinScore: 0.18, MaxResults: 3}
	idx := smartsearch.NewIndex()
	idx.Reset(model)
	srv.smartSearch = smartsearch.NewSearcher(idx, func() smartsearch.Config { return cfg }, func(smartsearch.Config) smartsearch.Encoder { return &fakeCLIP{} })
	sweeps := &sweepCounter{}
	srv.tagRules = sweeps

	ids := map[string]int64{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "rules", RootPath: "/rules", Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		for i := 0; i < 25; i++ {
			name := fmt.Sprintf("clip%02d", i)
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: "rules-" + name, StorageLocationID: loc.ID, FilePath: "/rules/" + name + ".mp4", FileName: name + ".mp4",
				FileExt: ".mp4", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			ids[name] = n.ID
		}
		return nil
	}))
	// clipNN scores 0.30 + NN/100: 0.30 .. 0.54.
	for i := 0; i < 25; i++ {
		require.NoError(t, idx.Set(model, ids[fmt.Sprintf("clip%02d", i)], []smartsearch.Frame{{Ms: int64(i) * 1000, Vec: scoreVec(0.30 + float64(i)/100)}}))
	}

	handler := srv.Handler()
	send := func(method, path, cookie string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var raw []byte
		if body != nil {
			var err error
			raw, err = json.Marshal(body)
			require.NoError(t, err)
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(method, path, cookie, raw))
		return rr
	}
	auditCount := func() int64 {
		n, err := database.Reader.CountActorAudit(ctx, sqlcgen.CountActorAuditParams{})
		require.NoError(t, err)
		return n
	}
	tagRowCount := func() int {
		total := 0
		for _, id := range ids {
			rows, err := database.Reader.ListAssetTags(ctx, id)
			require.NoError(t, err)
			total += len(rows)
		}
		return total
	}

	// Validation: tag normalised, prompt and threshold bounded.
	rr := send(http.MethodPost, "/api/v1/tag-rules", adminCookie, map[string]any{"tag": "a/b", "prompt": "x", "threshold": 0.2})
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	rr = send(http.MethodPost, "/api/v1/tag-rules", adminCookie, map[string]any{"tag": "beach", "prompt": "   ", "threshold": 0.2})
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	rr = send(http.MethodPost, "/api/v1/tag-rules", adminCookie, map[string]any{"tag": "beach", "prompt": "x", "threshold": 1.5})
	require.Equal(t, http.StatusUnprocessableEntity, rr.Code, rr.Body.String())

	// A non-admin person cannot manage rules (admin route group).
	rr = send(http.MethodPost, "/api/v1/tag-rules", userCookie, map[string]any{"tag": "beach", "prompt": "a beach", "threshold": 0.2})
	require.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	require.Zero(t, sweeps.n)

	// Create: normalised, enabled by default, audited, sweep requested.
	before := auditCount()
	rr = send(http.MethodPost, "/api/v1/tag-rules", adminCookie, map[string]any{"tag": "  Beach ", "prompt": " a photo of a beach ", "threshold": 0.4})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var created tagRuleDTO
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &created))
	require.Equal(t, "beach", created.Tag)
	require.Equal(t, "a photo of a beach", created.Prompt)
	require.True(t, created.Enabled)
	require.Equal(t, 1, sweeps.n)
	require.Equal(t, before+1, auditCount())
	entries, _, err := srv.audit.ListActivity(ctx, audit.Filter{}, 10, 0)
	require.NoError(t, err)
	require.Equal(t, audit.EventTagRuleCreated, entries[0].Event)

	// Anyone signed in may list.
	list := getJSON[struct {
		Rules []tagRuleDTO `json:"rules"`
	}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/tag-rules", userCookie, nil))
	require.Len(t, list.Rules, 1)

	// Preview (saved and unsaved) writes nothing: no tag rows, no rule,
	// no audit, no sweep.
	tagsBefore, auditBefore := tagRowCount(), auditCount()
	type preview struct {
		Count   int               `json:"count"`
		Model   string            `json:"model"`
		Matches []tagRuleMatchDTO `json:"matches"`
	}
	rr = send(http.MethodPost, fmt.Sprintf("/api/v1/tag-rules/%d/preview", created.ID), adminCookie, nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var saved preview
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &saved))
	// Scores 0.40 .. 0.54 are at or above 0.4 (float32 vectors: allow the
	// boundary clip either way).
	require.InDelta(t, 15, saved.Count, 1)
	require.Equal(t, model, saved.Model)
	require.Equal(t, "clip24.mp4", saved.Matches[0].FileName)
	require.InDelta(t, 0.54, saved.Matches[0].Score, 0.01)
	require.EqualValues(t, 24000, saved.Matches[0].FrameMs)

	rr = send(http.MethodPost, "/api/v1/tag-rules/preview", adminCookie, map[string]any{"prompt": "anything", "threshold": 0.2})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var unsaved preview
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &unsaved))
	require.Equal(t, 25, unsaved.Count)
	require.Len(t, unsaved.Matches, 20)
	require.Equal(t, tagsBefore, tagRowCount())
	require.Equal(t, auditBefore, auditCount())
	require.Equal(t, 1, sweeps.n)

	// A trashed asset leaves count and matches, even while the index still
	// holds its vectors.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error { return q.MarkNodeTrashed(ctx, ids["clip24"]) }))
	require.True(t, idx.Has(ids["clip24"]))
	rr = send(http.MethodPost, "/api/v1/tag-rules/preview", adminCookie, map[string]any{"prompt": "anything", "threshold": 0.2})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var trashed preview
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &trashed))
	require.Equal(t, 24, trashed.Count)
	require.Equal(t, "clip23.mp4", trashed.Matches[0].FileName)
	rules, err := database.Reader.ListTagRules(ctx)
	require.NoError(t, err)
	require.Len(t, rules, 1)

	rr = send(http.MethodPost, "/api/v1/tag-rules/preview", userCookie, map[string]any{"prompt": "anything", "threshold": 0.2})
	require.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())

	// Update: disable and raise the threshold.
	rr = send(http.MethodPut, fmt.Sprintf("/api/v1/tag-rules/%d", created.ID), adminCookie, map[string]any{"tag": "beach", "prompt": "a beach", "threshold": 0.5, "enabled": false})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var updated tagRuleDTO
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &updated))
	require.False(t, updated.Enabled)
	require.Equal(t, 0.5, updated.Threshold)
	require.Equal(t, 2, sweeps.n)
	// An update without enabled keeps the rule disabled.
	rr = send(http.MethodPut, fmt.Sprintf("/api/v1/tag-rules/%d", created.ID), adminCookie, map[string]any{"tag": "beach", "prompt": "a beach", "threshold": 0.6})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &updated))
	require.False(t, updated.Enabled)
	require.Equal(t, 0.6, updated.Threshold)
	require.Equal(t, 3, sweeps.n)
	rr = send(http.MethodPut, "/api/v1/tag-rules/9999", adminCookie, map[string]any{"tag": "beach", "prompt": "a beach", "threshold": 0.5})
	require.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())

	// Delete.
	rr = send(http.MethodDelete, fmt.Sprintf("/api/v1/tag-rules/%d", created.ID), adminCookie, nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Equal(t, 4, sweeps.n)
	rr = send(http.MethodDelete, fmt.Sprintf("/api/v1/tag-rules/%d", created.ID), adminCookie, nil)
	require.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())
	rr = send(http.MethodPost, fmt.Sprintf("/api/v1/tag-rules/%d/preview", created.ID), adminCookie, nil)
	require.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())

	// Smart search off: preview is 503.
	cfg.Enabled = false
	rr = send(http.MethodPost, "/api/v1/tag-rules/preview", adminCookie, map[string]any{"prompt": "anything", "threshold": 0.2})
	require.Equal(t, http.StatusServiceUnavailable, rr.Code, rr.Body.String())
}
