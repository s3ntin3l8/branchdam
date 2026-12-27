package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
)

func seedFaceSuggestionAsset(t *testing.T, database *db.DB, locationID int64, number int, tracks ...faces.Track) (int64, []int64) {
	t.Helper()
	ctx := context.Background()
	var assetID int64
	var appearances []int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: fmt.Sprintf("0198cccc-0000-7000-8000-%012d", number), StorageLocationID: locationID,
			FilePath: fmt.Sprintf("/archive/clip%d.mov", number), FileName: fmt.Sprintf("clip%d.mov", number),
			FileExt: "mov", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		assetID = node.ID
		_, appearances, err = new(faces.Worker).RescanTx(ctx, q, assetID, tracks, "buffalo_l", 0.6)
		return err
	}))
	return assetID, appearances
}

func TestMCPSuggestFaceName(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	_, userID := mintSessionForUser(t, database, srv.localAuth.users, "bob", true, "local")
	readToken, _, err := patSvc.Mint(ctx, userID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	reviewToken, pat, err := patSvc.Mint(ctx, userID, "review", []string{"mcp:review"}, 0)
	require.NoError(t, err)

	loc := seedAuditLocation(t, database)
	later := faceTrack(2)
	later.FirstMs = 100
	asset, _ := seedFaceSuggestionAsset(t, database, loc, 1, later, faceTrack(1))
	visible, err := database.Reader.ListNodeFaceAppearances(ctx, asset)
	require.NoError(t, err)
	require.Len(t, visible, 2)
	require.Zero(t, visible[0].FirstMs)
	hiddenAsset, hiddenIDs := seedFaceSuggestionAsset(t, database, loc, 2, faceTrack(3))
	hidden, err := database.Reader.GetFaceAppearance(ctx, hiddenIDs[0])
	require.NoError(t, err)
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := faces.NameClusterTx(ctx, q, hidden.ClusterID.Int64, "Private person"); err != nil {
			return err
		}
		_, err := faces.SetHiddenTx(ctx, q, hidden.ClusterID.Int64, true)
		return err
	}))

	args := map[string]any{"assetId": asset, "faceIndex": 0, "name": "  Mara  ", "rationale": "Named in the caption."}
	read := dialMCP(t, handler, readToken)
	denied := callMCP(t, read, "suggest_face_name", args)
	require.True(t, denied.IsError)
	assert.Contains(t, mcpText(denied), "mcp:review")
	review := dialMCP(t, handler, reviewToken)
	for _, invalid := range []map[string]any{
		{"assetId": asset, "name": "Mara"}, // two faces requires an explicit selector
		{"assetId": asset, "appearanceId": hidden.ID, "name": "Mara"},
		{"assetId": hiddenAsset, "appearanceId": hidden.ID, "name": "Mara"},
		{"assetId": asset, "faceIndex": 0, "appearanceId": visible[0].ID, "name": "Mara"},
		{"assetId": asset, "faceIndex": 0, "name": "Mara", "rationale": strings.Repeat("ü", 501)},
	} {
		result := callMCP(t, review, "suggest_face_name", invalid)
		assert.True(t, result.IsError, "%v", invalid)
		assert.NotContains(t, mcpText(result), "Private person")
	}
	hiddenDetail := callMCP(t, read, "get_asset", map[string]any{"id": hiddenAsset})
	require.False(t, hiddenDetail.IsError)
	assert.NotContains(t, fmt.Sprint(hiddenDetail.StructuredContent), "Private person")
	assert.Nil(t, mcpImage(hiddenDetail))
	for _, path := range []string{
		"/api/v1/faces/clusters?hidden=true",
		fmt.Sprintf("/api/v1/faces/clusters/%d", hidden.ClusterID.Int64),
	} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, bearerJSON(http.MethodGet, path, readToken, ""))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		assert.NotContains(t, rr.Body.String(), "Private person")
	}

	before, err := database.Reader.ListPendingFaceNameSuggestions(ctx, sqlcgen.ListPendingFaceNameSuggestionsParams{Limit: 10})
	require.NoError(t, err)
	require.Empty(t, before)

	result := callMCP(t, review, "suggest_face_name", args)
	require.False(t, result.IsError, "%s", mcpText(result))
	assert.Equal(t, "suggestion recorded", mcpText(result))
	assert.Nil(t, result.StructuredContent)
	require.Len(t, result.Content, 1)

	// Check source attribution along with the proposal payload.
	suggestion, err := database.Reader.GetPendingFaceNameSuggestion(ctx, 1)
	require.NoError(t, err)
	assert.Equal(t, visible[0].ID, suggestion.AppearanceID)
	assert.Equal(t, "Mara", suggestion.Name)
	assert.Equal(t, "Named in the caption.", suggestion.Rationale)
	assert.Equal(t, userID, suggestion.SourceUserID)
	assert.Equal(t, nullInt(pat.ID), suggestion.SourcePatID)
	assert.Equal(t, "NEEDS_REVIEW", suggestion.State)

	after, err := database.Reader.ListNodeFaceAppearances(ctx, asset)
	require.NoError(t, err)
	assert.Equal(t, visible, after)
	people, err := database.Reader.ListNodePeople(ctx, asset)
	require.NoError(t, err)
	assert.Empty(t, people)
}

func TestFaceNameSuggestionReviewRoutes(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, auditSvc := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	bobCookie, bobID := mintSessionForUser(t, database, srv.localAuth.users, "bob", true, "local")
	_, adminID := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	reviewToken, _, err := patSvc.Mint(ctx, bobID, "review", []string{"mcp:review"}, 0)
	require.NoError(t, err)
	allToken, _, err := patSvc.Mint(ctx, adminID, "all", []string{"*"}, 0)
	require.NoError(t, err)
	loc := seedAuditLocation(t, database)
	// Advance the cluster ID so a suggestion ID cannot pass the audit filter.
	seedFaceSuggestionAsset(t, database, loc, 2, faceTrack(2))
	asset, ids := seedFaceSuggestionAsset(t, database, loc, 1, faceTrack(1))
	const queue = "/api/v1/faces/name-suggestions"
	list := func() []faceNameSuggestionDTO {
		t.Helper()
		return getJSON[struct {
			Items []faceNameSuggestionDTO `json:"items"`
		}](t, handler, withSessionCookie(http.MethodGet, queue, bobCookie, nil)).Items
	}
	route := func(id int64, action string) string { return fmt.Sprintf("%s/%d/%s", queue, id, action) }
	do := func(req *http.Request, status int) {
		t.Helper()
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		require.Equal(t, status, rr.Code, rr.Body.String())
	}
	review := dialMCP(t, handler, reviewToken)
	suggest := func(name string) {
		t.Helper()
		res := callMCP(t, review, "suggest_face_name", map[string]any{"assetId": asset, "name": name})
		require.False(t, res.IsError, "%s", mcpText(res))
	}

	suggest("Mara")
	items := list()
	require.Len(t, items, 1)
	item := items[0]
	assert.Equal(t, ids[0], item.AppearanceID)
	assert.Equal(t, "Mara", item.Name)
	for _, token := range []string{reviewToken, allToken} {
		do(bearerJSON(http.MethodGet, queue, token, ""), http.StatusForbidden)
		do(bearerJSON(http.MethodPost, route(item.ID, "accept"), token, ""), http.StatusForbidden)
		do(bearerJSON(http.MethodPost, route(item.ID, "dismiss"), token, ""), http.StatusForbidden)
	}

	a, err := database.Reader.GetFaceAppearance(ctx, ids[0])
	require.NoError(t, err)
	clusterPath := fmt.Sprintf("/api/v1/faces/clusters/%d", a.ClusterID.Int64)
	do(bearerJSON(http.MethodPut, clusterPath, allToken, `{"name":"Mara"}`), http.StatusForbidden)

	do(withSessionCookie(http.MethodPost, route(item.ID, "dismiss"), bobCookie, nil), http.StatusOK)
	assert.Empty(t, list())
	suggest("mara") // a dismissed name cannot resurface with different case
	assert.Empty(t, list())
	a, err = database.Reader.GetFaceAppearance(ctx, ids[0])
	require.NoError(t, err)
	assert.Equal(t, faces.StateUnnamed, a.State)

	suggest("Nina")
	suggest("Lena")
	items = list()
	require.Len(t, items, 2)
	require.Equal(t, "Lena", items[0].Name)
	do(withSessionCookie(http.MethodPost, route(items[0].ID, "accept"), bobCookie, nil), http.StatusOK)
	assert.Empty(t, list())
	do(withSessionCookie(http.MethodPost, route(items[1].ID, "accept"), bobCookie, nil), http.StatusNotFound)
	a, err = database.Reader.GetFaceAppearance(ctx, ids[0])
	require.NoError(t, err)
	assert.Equal(t, faces.StateAssigned, a.State)
	assert.Equal(t, "user", a.AssignedBy.String)
	people, err := database.Reader.ListNodePeople(ctx, asset)
	require.NoError(t, err)
	require.Len(t, people, 1)
	assert.Equal(t, "Lena", people[0].PersonName)

	for _, event := range []string{audit.EventFaceNamed, audit.EventFaceNameSuggestionDismissed} {
		entries, _, err := auditSvc.ListActivity(ctx, audit.Filter{
			Event: event, ResourceType: "face", ResourceID: fmt.Sprint(a.ClusterID.Int64),
		}, 10, 0)
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, nullInt(bobID), entries[0].ActorUserID)
		if event == audit.EventFaceNameSuggestionDismissed {
			assert.JSONEq(t, fmt.Sprintf(`{"name":"Mara","appearanceId":%d}`, item.AppearanceID), entries[0].DetailsJSON)
		}
	}

	// A decided suggestion never blocks forgetting its face.
	do(withSessionCookie(http.MethodDelete, fmt.Sprintf("/api/v1/faces/clusters/%d", a.ClusterID.Int64), bobCookie, nil), http.StatusOK)
}
