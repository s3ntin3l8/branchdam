package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mcp"
)

func TestAddedFilterAndBulk(t *testing.T) {
	t.Cleanup(clock.Unfreeze)
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	base := time.Date(2026, 12, 13, 22, 0, 0, 0, time.UTC)
	fixtures := []struct {
		name      string
		createdAt time.Time
	}{
		{"before.jpg", base.Add(-time.Hour)},
		{"first.jpg", base},
		{"last.jpg", base.Add(15 * time.Minute)},
		{"after.jpg", base.Add(30 * time.Minute)},
	}
	var locID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "added", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		locID = loc.ID
		return nil
	}))
	for i, f := range fixtures {
		clock.Freeze(f.createdAt)
		require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
			_, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198aaaa-0000-7000-8000-00000000000%d", i+1),
				StorageLocationID: locID,
				FilePath:          "/a/" + f.name,
				FileName:          f.name,
				FileExt:           "jpg",
				IndexingStatus:    "INDEXED_FULL",
				GraphStatus:       "UNLINKED",
				LifecycleState:    "ACTIVE",
			})
			return err
		}))
	}
	clock.Unfreeze()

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

	from := base.Format(time.RFC3339)
	to := base.Add(30 * time.Minute).Format(time.RFC3339)

	// Half-open [addedFrom, addedTo): first.jpg and last.jpg are in, after.jpg is out.
	out := list(url.Values{"addedFrom": {from}, "addedTo": {to}})
	assert.ElementsMatch(t, []string{"first.jpg", "last.jpg"}, names(out))
	assert.Equal(t, int64(2), out.Total)

	// Filtered path and unstacked path.
	out = list(url.Values{"addedFrom": {from}, "addedTo": {to}, "lifecycleState": {"ACTIVE"}, "stack": {"false"}})
	assert.ElementsMatch(t, []string{"first.jpg", "last.jpg"}, names(out))
	assert.Equal(t, int64(2), out.Total)

	// Validation errors.
	for _, bad := range []url.Values{
		{"addedFrom": {"2026-12-13"}},
		{"addedFrom": {to}, "addedTo": {from}},
		{"addedFrom": {from}, "addedTo": {from}},
	} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets?"+bad.Encode(), adminCookie, nil))
		assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, "%v: %s", bad, rr.Body.String())
	}

	// Bulk with the same filter targets the exact same nodes.
	bulkBody := fmt.Appendf(nil, `{"filter":{"addedFrom":%q,"addedTo":%q},"operations":{"addTags":["just-added"]}}`, from, to)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, bulkBody))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var bulkResp struct {
		Total     int `json:"total"`
		Succeeded int `json:"succeeded"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &bulkResp))
	assert.Equal(t, 2, bulkResp.Total)
	assert.Equal(t, 2, bulkResp.Succeeded)

	tagged := list(url.Values{"tag": {"just-added"}})
	assert.ElementsMatch(t, []string{"first.jpg", "last.jpg"}, names(tagged))

	// MCP search_assets passes addedFrom / addedTo through.
	body, err := mcpBackend{s: srv}.SearchAssets(ctx, mcp.SearchAssetsInput{AssetFilterInput: mcp.AssetFilterInput{AddedFrom: from, AddedTo: to}})
	require.NoError(t, err)
	got := body.(struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	})
	assert.Len(t, got.Assets, 2)

	// Saved collection preserves addedFrom / addedTo.
	collBody := fmt.Appendf(nil, `{"name":"Ingest batch","query":{"addedFrom":%q,"addedTo":%q}}`, from, to)
	created := getJSON[collectionDTO](t, handler, withSessionCookie(http.MethodPost, "/api/v1/collections", adminCookie, collBody))
	collAssets := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/collections/%d/assets", created.ID), adminCookie, nil))
	assert.ElementsMatch(t, []string{"first.jpg", "last.jpg"}, names(collAssets))
}

func TestLatestIngest(t *testing.T) {
	t.Cleanup(clock.Unfreeze)
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	// Empty database returns an empty result, not an error.
	empty := getJSON[LatestIngestBody](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets/latest-ingest", adminCookie, nil))
	assert.Equal(t, int64(0), empty.Count)
	assert.Empty(t, empty.From)
	assert.Empty(t, empty.To)

	tNow := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	var locID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "burst", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		locID = loc.ID
		return nil
	}))

	fixtures := []struct {
		name      string
		createdAt time.Time
	}{
		{"newest.jpg", tNow},
		{"mid.jpg", tNow.Add(-10 * time.Minute)},
		{"oldest_in_burst.jpg", tNow.Add(-25 * time.Minute)},
		{"old_batch.jpg", tNow.Add(-3 * time.Hour)},
		// Folded frame at t - 40 min (within 30 min of oldest_in_burst.jpg) must not extend the window.
		{"folded_frame.jpg", tNow.Add(-40 * time.Minute)},
	}
	ids := map[string]int64{}
	for i, f := range fixtures {
		clock.Freeze(f.createdAt)
		require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198bbbb-0000-7000-8000-00000000000%d", i+1),
				StorageLocationID: locID,
				FilePath:          "/b/" + f.name,
				FileName:          f.name,
				FileExt:           "jpg",
				IndexingStatus:    "INDEXED_FULL",
				GraphStatus:       "UNLINKED",
				LifecycleState:    "ACTIVE",
			})
			if err != nil {
				return err
			}
			ids[f.name] = node.ID
			return nil
		}))
	}
	clock.Unfreeze()

	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.UpsertMediaEdge(ctx, sqlcgen.UpsertMediaEdgeParams{
			SourceNodeID:     ids["newest.jpg"],
			TargetNodeID:     ids["folded_frame.jpg"],
			RelationshipType: "FRAME_OF",
			Confidence:       0.95,
			Tier:             2,
			Resolver:         "test",
			EvidenceJson:     "{}",
			ReviewState:      "AUTO_ACCEPTED",
		})
		return err
	}))

	burst := getJSON[LatestIngestBody](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets/latest-ingest", adminCookie, nil))
	assert.Equal(t, int64(3), burst.Count)
	assert.Equal(t, tNow.Add(-25*time.Minute).Format(time.RFC3339), burst.From)
	assert.Equal(t, tNow.Add(time.Second).Format(time.RFC3339), burst.To)

	// Filtering the asset list by the returned window yields those 3 nodes.
	q := url.Values{"addedFrom": {burst.From}, "addedTo": {burst.To}}
	listOut := getJSON[struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?"+q.Encode(), adminCookie, nil))
	assert.Equal(t, int64(3), listOut.Total)
	var gotNames []string
	for _, a := range listOut.Assets {
		gotNames = append(gotNames, a.FileName)
	}
	assert.ElementsMatch(t, []string{"newest.jpg", "mid.jpg", "oldest_in_burst.jpg"}, gotNames)
}
