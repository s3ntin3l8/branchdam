package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

func TestPreviewClipRouteListAndStatus(t *testing.T) {
	t.Parallel()
	database := openThumbnailTestDB(t)
	ctx := context.Background()
	cache := thumbs.New(t.TempDir(), storage.NewGuard(nil), probe.New(), 0)
	srv := New(Deps{DB: database, Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test", ThumbCache: cache, agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	ids := map[string]sqlcgen.MediaNode{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "clips", RootPath: "/clips", Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		for i, state := range []string{"READY", "PENDING", "FAILED", "UNSUPPORTED", "NONE"} {
			name := "clip " + strings.ToLower(state) + ".mp4"
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("0198abcd-0000-7000-8000-00000000000%d", i), StorageLocationID: loc.ID,
				FilePath: "/clips/" + name, FileName: name, FileExt: "mp4",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			ids[state] = n
			if _, err := q.SetPreviewClipState(ctx, sqlcgen.SetPreviewClipStateParams{
				ID: n.ID, FromState: "NONE", State: state, Version: "1",
			}); err != nil {
				return err
			}
		}
		return nil
	}))
	ready := ids["READY"]
	require.NoError(t, os.MkdirAll(filepath.Dir(cache.ClipPath(ready.NodeUuid)), 0o755))
	require.NoError(t, os.WriteFile(cache.ClipPath(ready.NodeUuid), []byte("0123456789"), 0o600))

	get := func(id int64, header ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/preview-clip", id), nil)
		if len(header) == 2 {
			req.Header.Set(header[0], header[1])
		}
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)
		return rr
	}

	rr := get(ready.ID)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Equal(t, "video/mp4", rr.Header().Get("Content-Type"))
	etag := rr.Header().Get("ETag")
	assert.Contains(t, etag, ready.NodeUuid+"-1-")
	assert.Equal(t, http.StatusNotModified, get(ready.ID, "If-None-Match", etag).Code)

	rr = get(ready.ID, "Range", "bytes=2-4")
	assert.Equal(t, http.StatusPartialContent, rr.Code)
	assert.Equal(t, "234", rr.Body.String())

	for _, state := range []string{"PENDING", "FAILED", "UNSUPPORTED", "NONE"} {
		assert.Equal(t, http.StatusNotFound, get(ids[state].ID).Code, state)
	}
	assert.Equal(t, http.StatusNotFound, get(99999).Code)

	for _, path := range []string{
		"/api/v1/assets?limit=100",
		"/api/v1/assets?limit=100&q=clip",
		"/api/v1/assets?limit=100&graphStatus=LINKED",
		"/api/v1/assets?limit=100&graphStatus=LINKED&q=clip",
	} {
		rr := doJSON(t, srv.Handler(), http.MethodGet, path, nil)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var res struct {
			Assets []assetDTO `json:"assets"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &res))
		require.Len(t, res.Assets, 5, path)
		for _, a := range res.Assets {
			assert.Equal(t, a.ID == ready.ID, a.PreviewClip, "%s %s", path, a.FileName)
		}
	}

	rr = doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/thumbnails/status", nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var status ThumbnailStatusOutput
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &status.Body))
	assert.Equal(t, previewStateCounts{Pending: 1, Ready: 1, Unsupported: 1, Failed: 1}, status.Body.PreviewClips)
	assert.Equal(t, previewStateCounts{Pending: 5}, status.Body.Thumbnails)

	// A cache file that is gone is queued again.
	require.NoError(t, os.Remove(cache.ClipPath(ready.NodeUuid)))
	assert.Equal(t, http.StatusNotFound, get(ready.ID).Code)
	row, err := database.Reader.GetMediaNodeByID(ctx, ready.ID)
	require.NoError(t, err)
	assert.Equal(t, "PENDING", row.PreviewClipState)
}

func TestPreviewClipRouteByLifecycle(t *testing.T) {
	t.Parallel()
	database := openThumbnailTestDB(t)
	ctx := context.Background()
	cache := thumbs.New(t.TempDir(), storage.NewGuard(nil), probe.New(), 0)
	srv := New(Deps{DB: database, Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test", ThumbCache: cache, agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	ids := map[string]sqlcgen.MediaNode{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "clips", RootPath: "/clips", Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		for i, lifecycle := range []string{"ARCHIVED", "MISSING"} {
			name := strings.ToLower(lifecycle) + ".mp4"
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("0198abcd-0000-7000-8000-00000000001%d", i), StorageLocationID: loc.ID,
				FilePath: "/clips/" + name, FileName: name, FileExt: "mp4",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: lifecycle,
			})
			if err != nil {
				return err
			}
			ids[lifecycle] = n
			if _, err := q.SetPreviewClipState(ctx, sqlcgen.SetPreviewClipStateParams{
				ID: n.ID, FromState: "NONE", State: "READY", Version: "1",
			}); err != nil {
				return err
			}
		}
		return nil
	}))

	get := func(path string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		return rr
	}

	archived := ids["ARCHIVED"]
	require.NoError(t, os.MkdirAll(filepath.Dir(cache.ClipPath(archived.NodeUuid)), 0o755))
	require.NoError(t, os.WriteFile(cache.ClipPath(archived.NodeUuid), []byte("0123456789"), 0o600))
	assert.Equal(t, http.StatusNotFound, get(fmt.Sprintf("/api/v1/assets/%d/preview-clip", archived.ID)).Code)
	rr := get(fmt.Sprintf("/api/v1/assets/%d", archived.ID))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.NotContains(t, rr.Body.String(), `"previewClip"`)

	// The worker cannot claim a missing node, so a read miss leaves it READY.
	missing := ids["MISSING"]
	assert.Equal(t, http.StatusNotFound, get(fmt.Sprintf("/api/v1/assets/%d/preview-clip", missing.ID)).Code)
	row, err := database.Reader.GetMediaNodeByID(ctx, missing.ID)
	require.NoError(t, err)
	assert.Equal(t, "READY", row.PreviewClipState)
}
