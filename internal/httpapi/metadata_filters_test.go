package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/fields"
	"github.com/s3ntin3l8/branchdam/internal/mcp"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// TestListAssetsMetadataFilters covers the capture-range, rating, label
// and keyword-search filters on GET /api/v1/assets and MCP search_assets,
// and exercises the metadata filters in a saved collection.
func TestListAssetsMetadataFilters(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	// June 1st 2025, 00:00 in UTC+2.
	day := time.Date(2025, 6, 1, 0, 0, 0, 0, time.FixedZone("CEST", 2*3600))
	type fixture struct {
		name     string
		captured *time.Time
		meta     map[string]string
	}
	inDay := day.Add(10 * time.Hour)
	lastSecond := day.Add(24*time.Hour - time.Second)
	nextDay := day.Add(24 * time.Hour)
	fixtures := []fixture{
		{"morning.jpg", &inDay, map[string]string{"XMP:Rating": "5", "XMP:Label": "Red", "XMP:Subject": `["seagull","old town"]`}},
		{"latenight.jpg", &lastSecond, map[string]string{"XMP:Rating": "3", "XMP:Label": "Green"}},
		{"nextday.jpg", &nextDay, map[string]string{"XMP:Rating": "4", "IPTC:Keywords": `["lighthouse"]`}},
		{"undated.jpg", nil, map[string]string{"XMP:Rating": "-1"}},
	}
	ids := map[string]int64{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "meta", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		for i, f := range fixtures {
			p := sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198ffff-0000-7000-8000-00000000000%d", i+1),
				StorageLocationID: loc.ID, FilePath: "/m/" + f.name, FileName: f.name, FileExt: "jpg",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			}
			if f.captured != nil {
				p.CapturedAtUnix = sql.NullInt64{Int64: f.captured.Unix(), Valid: true}
			}
			node, err := q.InsertMediaNode(ctx, p)
			if err != nil {
				return err
			}
			ids[f.name] = node.ID
			for k, v := range f.meta {
				if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: node.ID, Source: "exiftool", Key: k, Value: v}); err != nil {
					return err
				}
			}
			// The rating and label filters read the projected asset_fields
			// rows, as a scan's commit writes them.
			if _, err := fields.RefreshEmbeddedTx(ctx, q, []int64{node.ID}); err != nil {
				return err
			}
		}
		return nil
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
	from, to := day.Format(time.RFC3339), nextDay.Format(time.RFC3339)

	// The day is half-open: its last second is in, the next midnight out,
	// and an undated node never matches a range.
	out := list(url.Values{"capturedFrom": {from}, "capturedTo": {to}, "sort": {"captured_asc"}})
	assert.Equal(t, []string{"morning.jpg", "latenight.jpg"}, names(out))
	assert.Equal(t, int64(2), out.Total)
	assert.ElementsMatch(t, []string{"nextday.jpg"}, names(list(url.Values{"capturedFrom": {to}})))
	assert.ElementsMatch(t, []string{"morning.jpg", "latenight.jpg"}, names(list(url.Values{"capturedTo": {to}})))

	// The same bounds on the filtered path (a structural filter is set).
	out = list(url.Values{"capturedFrom": {from}, "capturedTo": {to}, "lifecycleState": {"ACTIVE"}})
	assert.ElementsMatch(t, []string{"morning.jpg", "latenight.jpg"}, names(out))
	assert.Equal(t, int64(2), out.Total)

	out = list(url.Values{"minRating": {"4"}})
	assert.ElementsMatch(t, []string{"morning.jpg", "nextday.jpg"}, names(out))
	assert.Equal(t, int64(2), out.Total)
	assert.ElementsMatch(t, []string{"latenight.jpg"}, names(list(url.Values{"label": {"green"}})))
	assert.ElementsMatch(t, []string{"morning.jpg"}, names(list(url.Values{"label": {"Red"}, "minRating": {"5"}, "lifecycleState": {"ACTIVE"}})))

	// Embedded keywords are searchable, alone and combined with filters.
	assert.ElementsMatch(t, []string{"morning.jpg"}, names(list(url.Values{"q": {"seagull"}})))
	assert.ElementsMatch(t, []string{"morning.jpg"}, names(list(url.Values{"q": {"old town"}, "minRating": {"5"}})))
	assert.Empty(t, names(list(url.Values{"q": {"seagull"}, "label": {"green"}})))
	assert.ElementsMatch(t, []string{"nextday.jpg"}, names(list(url.Values{"q": {"lighthouse"}})))

	for _, bad := range []url.Values{
		{"capturedFrom": {"2025-06-01"}},
		{"capturedFrom": {to}, "capturedTo": {from}},
		{"minRating": {"6"}},
	} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets?"+bad.Encode(), adminCookie, nil))
		assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, "%v: %s", bad, rr.Body.String())
	}

	// MCP search_assets passes the filters through and validates them too.
	body, err := mcpBackend{s: srv}.SearchAssets(ctx, mcp.SearchAssetsInput{AssetFilterInput: mcp.AssetFilterInput{CapturedFrom: from, CapturedTo: to, MinRating: 5, Label: "red"}})
	require.NoError(t, err)
	got := body.(struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	})
	require.Len(t, got.Assets, 1)
	assert.Equal(t, ids["morning.jpg"], got.Assets[0].ID)
	_, err = mcpBackend{s: srv}.SearchAssets(ctx, mcp.SearchAssetsInput{AssetFilterInput: mcp.AssetFilterInput{CapturedFrom: "yesterday"}})
	assert.Error(t, err)

	t.Run("saved collection", func(t *testing.T) {
		body := fmt.Appendf(nil, `{"name":"June selects","query":{"capturedFrom":%q,"capturedTo":%q,"minRating":5,"label":"Red"}}`, from, to)
		created := getJSON[collectionDTO](t, handler, withSessionCookie(http.MethodPost, "/api/v1/collections", adminCookie, body))
		saved := getJSON[collectionsOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/collections", adminCookie, nil))
		require.Len(t, saved.Collections, 1)
		assert.Equal(t, created.ID, saved.Collections[0].ID)
		assert.Equal(t, map[string]any{
			"capturedFrom": from,
			"capturedTo":   to,
			"minRating":    float64(5),
			"label":        "Red",
		}, saved.Collections[0].Query)

		path := fmt.Sprintf("/api/v1/collections/%d", created.ID)
		count := getJSON[collectionCountOut](t, handler, withSessionCookie(http.MethodGet, path+"/count", adminCookie, nil))
		assets := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, path+"/assets", adminCookie, nil))
		assert.Equal(t, int64(1), count.Total)
		assert.Equal(t, count.Total, assets.Total)
		assert.Equal(t, []string{"morning.jpg"}, names(assets))
	})
}

func TestAssetMetadataConflicts(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	cookie, userID := mintSessionForUser(t, database, srv.localAuth.users, "reviewer", false, "local")
	var conflicted, clean int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "archive", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		for name, id := range map[string]*int64{"conflicted.jpg": &conflicted, "clean.jpg": &clean} {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: name, StorageLocationID: loc.ID, FilePath: loc.RootPath + "/" + name,
				FileName: name, FileExt: "jpg", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			*id = node.ID
		}
		return nil
	}))
	require.NoError(t, pipeline.PersistExifMetadata(ctx, database, conflicted, &probe.ExifResult{
		Raw:               map[string]string{"XMP:Rating": "1"},
		MetadataConflicts: map[string]probe.MetadataConflict{"rating": {Embedded: "5", Sidecar: "1"}},
	}, srv.log))
	handler := srv.Handler()
	detail := func(id int64) []metadataConflictDTO {
		t.Helper()
		return getJSON[struct {
			MetadataConflicts []metadataConflictDTO `json:"metadataConflicts"`
		}](t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", id), cookie, nil)).MetadataConflicts
	}
	list := func(query string) []assetDTO {
		t.Helper()
		out := getJSON[struct {
			Assets []assetDTO `json:"assets"`
			Total  int64      `json:"total"`
		}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?"+query, cookie, nil))
		assert.Equal(t, int64(1), out.Total, query)
		return out.Assets
	}

	assert.Equal(t, []metadataConflictDTO{{Key: "rating", Embedded: "5", Sidecar: "1"}}, detail(conflicted))
	assert.Equal(t, []metadataConflictDTO{}, detail(clean))
	for _, q := range []string{"", "&lifecycleState=ACTIVE"} {
		// The clean asset sorts first and must be excluded before paging.
		assets := list("hasMetadataConflicts=true&sort=name_asc&limit=1" + q)
		require.Len(t, assets, 1)
		assert.Equal(t, conflicted, assets[0].ID)
		assert.Empty(t, list("hasMetadataConflicts=true&limit=1&offset=1"+q))
	}
	token, _, err := patSvc.Mint(ctx, userID, "metadata search", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	session := dialMCP(t, handler, token)
	mcpResult := callMCP(t, session, "search_assets", map[string]any{"hasMetadataConflicts": true})
	require.False(t, mcpResult.IsError, "%s", mcpText(mcpResult))
	assets := structuredSlice(t, mcpResult, "assets")
	require.Len(t, assets, 1)
	assert.Equal(t, "conflicted.jpg", assets[0]["fileName"])

	require.NoError(t, pipeline.PersistExifMetadata(ctx, database, conflicted, &probe.ExifResult{
		Raw: map[string]string{"EXIF:Rating": "5"},
	}, srv.log))
	assert.Equal(t, []metadataConflictDTO{}, detail(conflicted))
	_, err = database.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{
		NodeID: conflicted, Source: "exiftool", Key: "XMP:Rating",
	})
	assert.ErrorIs(t, err, sql.ErrNoRows, "the old sidecar rating should disappear when absent on re-probe")
}
