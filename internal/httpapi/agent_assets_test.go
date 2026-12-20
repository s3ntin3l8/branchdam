package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func agentAssetsGet(t *testing.T, srv *Server, query string) (int, AgentListAssetsResult) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/agent/assets"+query, nil)
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	var res AgentListAssetsResult
	if rec.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &res))
	}
	return rec.Code, res
}

func agentAssetsLocation(t *testing.T, database *db.DB) sqlcgen.StorageLocation {
	t.Helper()
	var sl sqlcgen.StorageLocation
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		sl, err = q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "AssetsArchive", RootPath: "/tmp/assets_archive", Tier: "TIER3_MASTER_ARCHIVE",
		})
		return err
	}))
	return sl
}

func TestAgentAssets_Auth(t *testing.T) {
	t.Parallel()
	srv, _, _, _, _, _ := serverWithGuard(t)

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/agent/assets", nil))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/agent/assets", nil)
	req.Header.Set("X-Authentik-Username", "operator")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	req = httptest.NewRequest(http.MethodGet, "/api/v1/agent/assets", nil)
	req.Header.Set("X-API-Key", "not-a-device-key")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	code, _ := agentAssetsGet(t, srv, "")
	assert.Equal(t, http.StatusOK, code)
}

func TestAgentAssets_LiveOnlyAndFields(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)
	sl := agentAssetsLocation(t, database)

	live := agentAssetsInsertState(t, database, sl.ID, "live_one.jpg", 10, "ACTIVE")
	hidden := agentAssetsInsertState(t, database, sl.ID, "hidden_two.jpg", 11, "HIDDEN")
	agentAssetsInsertState(t, database, sl.ID, "trashed_three.jpg", 12, "TRASHED")
	agentAssetsInsertState(t, database, sl.ID, "archived_four.jpg", 13, "ARCHIVED")

	// A live .srt companion of a live parent folds away.
	parent := agentAssetsInsertState(t, database, sl.ID, "clip_parent.jpg", 14, "ACTIVE")
	var comp sqlcgen.MediaNode
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		comp, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: "00000000-0000-4000-8000-0000000000aa", StorageLocationID: sl.ID,
			FilePath: "/tmp/assets_archive/clip_parent.srt", FileName: "clip_parent.srt", FileExt: "srt",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		_, err = q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parent.ID, TargetNodeID: comp.ID, RelationshipType: "PROXY_OF",
			Confidence: 1, Tier: 1, Resolver: "test", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}))

	code, res := agentAssetsGet(t, srv, "")
	require.Equal(t, http.StatusOK, code)
	got := map[string]AgentAssetItem{}
	for _, it := range res.Items {
		got[it.FileName] = it
	}
	assert.Len(t, got, 3)
	assert.Contains(t, got, "live_one.jpg")
	assert.Contains(t, got, "hidden_two.jpg")
	assert.Contains(t, got, "clip_parent.jpg")
	assert.Empty(t, res.NextCursor)

	it := got["live_one.jpg"]
	assert.Equal(t, live.NodeUuid, it.NodeUUID)
	assert.Equal(t, "image/jpeg", it.MimeType)
	assert.Equal(t, "ACTIVE", it.LifecycleState)
	assert.Equal(t, "TIER3_MASTER_ARCHIVE", it.Tier)
	assert.False(t, it.Verified)
	assert.Zero(t, it.CapturedAtUnix)
	assert.Equal(t, live.CreatedAt, it.IndexedAtUnix)
	assert.Equal(t, "HIDDEN", got["hidden_two.jpg"].LifecycleState)
	_ = hidden
}

func TestAgentAssets_PagingStableUnderIngest(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)
	sl := agentAssetsLocation(t, database)

	const n = 7
	want := map[string]bool{}
	for i := 0; i < n; i++ {
		node := agentAssetsInsertUnique(t, database, sl.ID, fmt.Sprintf("page_%02d.jpg", i), i)
		want[node.NodeUuid] = true
	}

	seen := map[string]int{}
	cursor := ""
	pages := 0
	inserted := false
	for {
		q := "?limit=3"
		if cursor != "" {
			q += "&cursor=" + url.QueryEscape(cursor)
		}
		code, res := agentAssetsGet(t, srv, q)
		require.Equal(t, http.StatusOK, code)
		for _, it := range res.Items {
			seen[it.NodeUUID]++
		}
		pages++
		if !inserted {
			// A node ingested between two page requests.
			agentAssetsInsertUnique(t, database, sl.ID, "late_arrival.jpg", 99)
			inserted = true
		}
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
		require.Less(t, pages, 10)
	}
	assert.Equal(t, 3, pages)
	for uuid := range want {
		assert.Equal(t, 1, seen[uuid], "node %s must appear exactly once", uuid)
	}
	assert.Len(t, seen, n, "the mid-walk node sorts ahead of the cursor and is not returned")
}

func agentAssetsInsertUnique(t *testing.T, database *db.DB, loc int64, name string, i int) sqlcgen.MediaNode {
	t.Helper()
	return agentAssetsInsertState(t, database, loc, name, i, "ACTIVE")
}

func agentAssetsInsertState(t *testing.T, database *db.DB, loc int64, name string, i int, state string) sqlcgen.MediaNode {
	t.Helper()
	var n sqlcgen.MediaNode
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		n, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          fmt.Sprintf("00000000-0000-4000-8000-%012d", 5000+i),
			StorageLocationID: loc,
			FilePath:          "/tmp/assets_archive/" + name,
			FileName:          name,
			FileExt:           "jpg",
			IndexingStatus:    "INDEXED_FULL",
			GraphStatus:       "UNLINKED",
			LifecycleState:    state,
		})
		return err
	}))
	return n
}

func TestAgentAssets_QueryFilter(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)
	sl := agentAssetsLocation(t, database)
	agentAssetsInsertUnique(t, database, sl.ID, "Holiday_Beach.jpg", 1)
	agentAssetsInsertUnique(t, database, sl.ID, "work_notes.jpg", 2)
	agentAssetsInsertUnique(t, database, sl.ID, "100%_done.jpg", 3)

	code, res := agentAssetsGet(t, srv, "?q=BEACH")
	require.Equal(t, http.StatusOK, code)
	require.Len(t, res.Items, 1)
	assert.Equal(t, "Holiday_Beach.jpg", res.Items[0].FileName)

	// % and _ are literal characters, not wildcards.
	code, res = agentAssetsGet(t, srv, "?q="+url.QueryEscape("%"))
	require.Equal(t, http.StatusOK, code)
	require.Len(t, res.Items, 1)
	assert.Equal(t, "100%_done.jpg", res.Items[0].FileName)

	code, res = agentAssetsGet(t, srv, "?q=nomatch")
	require.Equal(t, http.StatusOK, code)
	assert.Empty(t, res.Items)
	assert.NotNil(t, res.Items)
}

func TestAgentAssets_Validation(t *testing.T) {
	t.Parallel()
	srv, _, _, _, _, _ := serverWithGuard(t)

	for _, q := range []string{
		"?limit=0", "?limit=501", "?limit=-1",
		"?cursor=!!!notbase64", // not base64
		"?cursor=" + base64.RawURLEncoding.EncodeToString([]byte("nocolon")),
		"?cursor=" + base64.RawURLEncoding.EncodeToString([]byte("a:b")),
		"?cursor=" + base64.RawURLEncoding.EncodeToString([]byte("1:-5")),
		"?cursor=" + base64.RawURLEncoding.EncodeToString([]byte("-1:0")),
		"?cursor=" + base64.RawURLEncoding.EncodeToString([]byte("5:0")),
		"?cursor=" + base64.RawURLEncoding.EncodeToString([]byte("-1:5")),
	} {
		code, _ := agentAssetsGet(t, srv, q)
		assert.Equal(t, http.StatusBadRequest, code, q)
	}
	code, _ := agentAssetsGet(t, srv, "?limit=500")
	assert.Equal(t, http.StatusOK, code)
}
