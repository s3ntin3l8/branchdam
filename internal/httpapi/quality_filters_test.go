package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mcp"
)

// TestListAssetsQualitySortAndFilter covers sort=quality and minQuality on
// GET /api/v1/assets (both query paths) and MCP search_assets.
func TestListAssetsQualitySortAndFilter(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	// quality:score as the smart-search worker stores it; "" = unscored.
	// An exiftool row with the same key must not count.
	fixtures := []struct{ name, score string }{
		{"soft.jpg", "41.5"},
		{"sharp.jpg", "88.2"},
		{"unscored.jpg", ""},
		{"ok.jpg", "64.0"},
		{"decoy.jpg", ""},
		{"zero.jpg", "0"},
	}
	ids := map[string]int64{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "q", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		for i, f := range fixtures {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198ffff-0000-7000-8000-0000000000a%d", i+1),
				StorageLocationID: loc.ID, FilePath: "/q/" + f.name, FileName: f.name, FileExt: "jpg",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			ids[f.name] = node.ID
			if f.score != "" {
				if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: node.ID, Source: "internal", Key: "quality:score", Value: f.score}); err != nil {
					return err
				}
			}
		}
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: ids["decoy.jpg"], Source: "exiftool", Key: "quality:score", Value: "99"})
	}))

	type listOut struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	names := func(out listOut) []string {
		var got []string
		for _, a := range out.Assets {
			got = append(got, a.FileName)
		}
		return got
	}
	list := func(query url.Values) listOut {
		t.Helper()
		return getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?"+query.Encode(), adminCookie, nil))
	}

	// Best first; unscored nodes last, newest (id DESC) among them.
	want := []string{"sharp.jpg", "ok.jpg", "soft.jpg", "zero.jpg", "decoy.jpg", "unscored.jpg"}
	assert.Equal(t, want, names(list(url.Values{"sort": {"quality"}})))
	assert.Equal(t, want, names(list(url.Values{"sort": {"quality"}, "lifecycleState": {"ACTIVE"}})))
	// Paging stays in quality order.
	assert.Equal(t, []string{"ok.jpg", "soft.jpg"}, names(list(url.Values{"sort": {"quality"}, "limit": {"2"}, "offset": {"1"}})))

	// minQuality keeps scores at or above it; unscored nodes never match.
	out := list(url.Values{"minQuality": {"64"}, "sort": {"quality"}})
	assert.Equal(t, []string{"sharp.jpg", "ok.jpg"}, names(out))
	assert.Equal(t, int64(2), out.Total)
	out = list(url.Values{"minQuality": {"50"}, "lifecycleState": {"ACTIVE"}})
	assert.ElementsMatch(t, []string{"sharp.jpg", "ok.jpg"}, names(out))
	assert.Equal(t, int64(2), out.Total)
	assert.Len(t, list(url.Values{"minQuality": {"0"}}).Assets, len(fixtures))

	for _, bad := range []url.Values{{"minQuality": {"101"}}, {"minQuality": {"-1"}}, {"sort": {"blurriest"}}} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets?"+bad.Encode(), adminCookie, nil))
		assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, "%v: %s", bad, rr.Body.String())
	}

	// The list and the detail carry qualityScore for a scored node and omit
	// it (not null, not 0) for an unscored one; the exiftool decoy's row does
	// not count. A legitimate score of 0 is still emitted.
	wantScores := map[string]any{"soft.jpg": 41.5, "sharp.jpg": 88.2, "ok.jpg": 64.0, "zero.jpg": 0.0}
	listed := getJSON[struct {
		Assets []map[string]any `json:"assets"`
	}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets", adminCookie, nil))
	require.Len(t, listed.Assets, len(fixtures))
	for _, a := range listed.Assets {
		name := a["fileName"].(string)
		score, ok := a["qualityScore"]
		if want, scored := wantScores[name]; scored {
			assert.Equal(t, want, score, name)
		} else {
			assert.False(t, ok, "%s: qualityScore = %v, want omitted", name, score)
		}
	}
	for _, f := range fixtures {
		detail := getJSON[map[string]any](t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", ids[f.name]), adminCookie, nil))
		score, ok := detail["qualityScore"]
		if want, scored := wantScores[f.name]; scored {
			assert.Equal(t, want, score, f.name)
		} else {
			assert.False(t, ok, "%s: qualityScore = %v, want omitted", f.name, score)
		}
	}

	// MCP search_assets takes the sort and the filter too.
	body, err := mcpBackend{s: srv}.SearchAssets(ctx, mcp.SearchAssetsInput{AssetFilterInput: mcp.AssetFilterInput{MinQuality: 40}, Sort: "quality"})
	require.NoError(t, err)
	got := body.(struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	})
	require.Len(t, got.Assets, 3)
	assert.Equal(t, ids["sharp.jpg"], got.Assets[0].ID)
	_, err = mcpBackend{s: srv}.SearchAssets(ctx, mcp.SearchAssetsInput{AssetFilterInput: mcp.AssetFilterInput{MinQuality: 500}})
	assert.Error(t, err)
}
