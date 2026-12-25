package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mcp"
	"github.com/s3ntin3l8/branchdam/internal/publish"
)

func TestPublishedFilter(t *testing.T) {
	t.Parallel()
	l := newRuleLib(t)
	published, conflict, chosen := l.photos[0], l.photos[1], l.clips[0]
	plain := l.file("d.jpg")
	require.NoError(t, l.srv.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		for id, state := range map[int64]string{published: publish.StatePublished, conflict: publish.StateConflict} {
			if _, err := q.ReservePublishedCopy(context.Background(), sqlcgen.ReservePublishedCopyParams{
				SourceNodeID: id, Path: l.exports + "/" + state, Method: "LINK", State: state,
			}); err != nil {
				return err
			}
		}
		return nil
	}))
	// A choice the reconciler has not acted on is pending.
	rec := l.admin(http.MethodPost, "/api/v1/publish/overrides", map[string]any{"ids": []int64{chosen}, "action": "publish"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	list := func(query string) (map[int64]string, int64) {
		t.Helper()
		rec := l.admin(http.MethodGet, "/api/v1/assets?"+query, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out struct {
			Assets []assetDTO `json:"assets"`
			Total  int64      `json:"total"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		states := map[int64]string{}
		for _, a := range out.Assets {
			states[a.ID] = a.PublishState
		}
		return states, out.Total
	}

	all, _ := list("")
	assert.Equal(t, map[int64]string{published: "yes", conflict: "conflict", chosen: "pending", plain: ""}, all)

	for query, want := range map[string][]int64{
		"published=yes":                            {published},
		"published=conflict":                       {conflict},
		"published=pending":                        {chosen},
		"published=no":                             {plain},
		"published=yes&published=conflict":         {published, conflict},
		"published=yes&stack=false":                {published},
		"published=yes&q=a":                        {published},
		"published=yes&sort=name_asc":              {published},
		"published=yes&mediaType=photo":            {published},
		"published=pending&includeCompanions=true": {chosen},
	} {
		got, total := list(query)
		ids := make([]int64, 0, len(got))
		for id := range got {
			ids = append(ids, id)
		}
		assert.ElementsMatch(t, want, ids, query)
		assert.Equal(t, int64(len(want)), total, "count of %s", query)
	}

	assert.Equal(t, http.StatusUnprocessableEntity, l.admin(http.MethodGet, "/api/v1/assets?published=maybe", nil).Code)

	// search_assets takes the same filter.
	found, err := mcpBackend{s: l.srv}.SearchAssets(context.Background(), mcp.SearchAssetsInput{
		AssetFilterInput: mcp.AssetFilterInput{Published: []string{"yes", "conflict"}},
	})
	require.NoError(t, err)
	raw, err := json.Marshal(found)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"total":2`)
	_, err = listFilters(mcp.AssetFilterInput{Published: []string{"maybe"}})
	assert.Error(t, err)

	// A collection that does not publish may save the filter, and counts by it.
	id := l.create("admin", "dam-admins", "online", map[string]any{"published": "yes"})
	rec = l.admin(http.MethodGet, "/api/v1/collections/"+id+"/count", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"total":1`)

	// Once the reconciler has seen the choice, only copies say what is pending.
	require.NoError(t, l.srv.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		marks, err := q.ListPublishDirty(context.Background())
		if err != nil {
			return err
		}
		for _, m := range marks {
			if err := q.ClearPublishDirty(context.Background(), sqlcgen.ClearPublishDirtyParams(m)); err != nil {
				return err
			}
		}
		return nil
	}))
	got, _ := list("published=pending")
	assert.Empty(t, got)
}
