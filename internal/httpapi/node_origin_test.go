package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

// routeTestDevice is the principal name routeTestAgentKey authenticates as.
const routeTestDevice = "test-device"

// assertOrigin checks the node's node_origins row. An empty kind or agentID
// means the column is NULL.
func assertOrigin(t *testing.T, database *db.DB, nodeUUID, kind, agentID string) {
	t.Helper()
	ctx := context.Background()
	node, err := database.Reader.GetMediaNodeByUUID(ctx, nodeUUID)
	require.NoError(t, err)
	o, err := database.Reader.GetNodeOrigin(ctx, node.ID)
	require.NoError(t, err)
	assert.Equal(t, kind, o.Kind.String, "origin kind")
	assert.Equal(t, agentID, o.AgentID.String, "origin agent")
}

func originAgentUpload(t *testing.T, srv *Server, name string, data []byte) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data))
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", name)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var resp AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	return resp.NodeUUID
}

func originBrowserUpload(t *testing.T, srv *Server, name string, data []byte) WebUploadResponse {
	t.Helper()
	req, _ := createMultipartUploadRequest(t, name, data, nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var resp WebUploadResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	return resp
}

func scanArchive(t *testing.T, srv *Server, loc *sqlcgen.StorageLocation) {
	t.Helper()
	pool := workers.New[string](1, 16)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pool.Run(ctx)
	tracker := &pipeline.ScanTracker{}
	_, err := pipeline.RunScan(context.Background(), pipeline.ScanDeps{
		DB: srv.db, Guard: srv.guard, Prober: probe.New(), Pool: pool, Tracker: tracker,
	}, storage.Location{ID: loc.ID, Name: loc.Name, RootPath: loc.RootPath, Tier: loc.Tier})
	require.NoError(t, err)
	tracker.Wait()
}

func TestNodeOriginUploads(t *testing.T) {
	t.Parallel()

	t.Run("agent upload", func(t *testing.T) {
		t.Parallel()
		srv, _, _ := setupUploadTestArchive(t)
		id := originAgentUpload(t, srv, "PHONE.JPG", []byte("agent upload bytes"))
		assertOrigin(t, srv.db, id, "", routeTestDevice)
	})

	t.Run("agent upload from a device of known kind", func(t *testing.T) {
		t.Parallel()
		srv, _, _ := setupUploadTestArchive(t)
		require.NoError(t, srv.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			return q.SetDevicePairingKind(context.Background(), sqlcgen.SetDevicePairingKindParams{AgentID: routeTestDevice, Kind: "PHONE"})
		}))
		id := originAgentUpload(t, srv, "PHONE.JPG", []byte("known phone bytes"))
		assertOrigin(t, srv.db, id, "mobile", routeTestDevice)
	})

	t.Run("tus upload by a device", func(t *testing.T) {
		t.Parallel()
		srv, _, _ := setupTUSUploadServer(t)
		ts := httptest.NewServer(srv.Handler())
		t.Cleanup(ts.Close)
		data := []byte("tus device bytes")

		req, err := http.NewRequest(http.MethodPost, ts.URL+tusAgentBasePath, nil)
		require.NoError(t, err)
		req.Header.Set("X-API-Key", routeTestAgentKey)
		req.Header.Set("Tus-Resumable", "1.0.0")
		req.Header.Set("Upload-Length", fmt.Sprint(len(data)))
		// creatorAgentId is not a metadata key: it cannot name another device.
		req.Header.Set("Upload-Metadata", tusMeta("filename", "TUS.JPG", "creatorAgentId", "someone-else"))
		created, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		require.NoError(t, created.Body.Close())
		require.Equal(t, http.StatusCreated, created.StatusCode)
		location, err := created.Location()
		require.NoError(t, err)
		location = created.Request.URL.ResolveReference(location)

		req, err = http.NewRequest(http.MethodPatch, location.String(), bytes.NewReader(data))
		require.NoError(t, err)
		req.Header.Set("X-API-Key", routeTestAgentKey)
		req.Header.Set("Tus-Resumable", "1.0.0")
		req.Header.Set("Upload-Offset", "0")
		req.Header.Set("Content-Type", "application/offset+octet-stream")
		patched, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		require.NoError(t, patched.Body.Close())
		require.Less(t, patched.StatusCode, 300)

		hash := trashedTestHash(data)
		node, err := srv.db.Reader.GetMediaNodeByContentHash(context.Background(), &hash)
		require.NoError(t, err)
		assertOrigin(t, srv.db, node.NodeUuid, "", routeTestDevice)
	})

	t.Run("browser upload", func(t *testing.T) {
		t.Parallel()
		srv, _, _ := setupUploadTestArchive(t)
		resp := originBrowserUpload(t, srv, "WEB.JPG", []byte("browser upload bytes"))
		assertOrigin(t, srv.db, resp.NodeUUID, "browser", "")
	})
}

// A scan never changes an uploaded file's origin, not even when the file was
// edited in place and the scan supersedes its node.
func TestNodeOriginScan(t *testing.T) {
	t.Parallel()
	srv, loc, archive := setupUploadTestArchive(t)
	uploaded := originAgentUpload(t, srv, "PHONE.JPG", []byte("uploaded then scanned"))
	node, err := srv.db.Reader.GetMediaNodeByUUID(context.Background(), uploaded)
	require.NoError(t, err)
	found := filepath.Join(archive, "found.jpg")
	require.NoError(t, os.WriteFile(found, []byte("only the scan has seen this"), 0o644))

	scanArchive(t, srv, loc)

	assertOrigin(t, srv.db, uploaded, "", routeTestDevice)
	scanned, err := srv.db.Reader.GetLiveNodeByPath(context.Background(), found)
	require.NoError(t, err)
	assertOrigin(t, srv.db, scanned.NodeUuid, "scan", "")

	require.NoError(t, os.WriteFile(node.FilePath, []byte("edited in place, and longer than before"), 0o644))
	scanArchive(t, srv, loc)
	successor, err := srv.db.Reader.GetLiveNodeByPath(context.Background(), node.FilePath)
	require.NoError(t, err)
	require.NotEqual(t, uploaded, successor.NodeUuid)
	assertOrigin(t, srv.db, successor.NodeUuid, "", routeTestDevice)
}

func TestNodeOriginAgentEventAndRebase(t *testing.T) {
	t.Parallel()
	srv, _, archive := setupUploadTestArchive(t)
	h := srv.Handler()
	ctx := context.Background()

	nodeUUID := uuid.NewString()
	// Extra payload fields naming another device or kind are ignored.
	payload, err := json.Marshal(map[string]any{
		"nodeUuid": nodeUUID, "filePath": filepath.Join(archive, "event.jpg"),
		"agentId": "someone-else", "kind": "browser", "origin": "browser",
	})
	require.NoError(t, err)
	event := map[string]any{
		"eventUuid": uuid.NewString(), "agentId": "someone-else",
		"eventType": agent.EventNodeCreated, "payload": string(payload),
	}
	rec := agentRequest(t, h, http.MethodPost, "/api/v1/agent/events", routeTestAgentKey, event)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	event["agentId"] = routeTestDevice
	rec = agentRequest(t, h, http.MethodPost, "/api/v1/agent/events", routeTestAgentKey, event)
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	stats, err := agent.NewDrainer(srv.db, srv.guard, nil).DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, stats.Failed)
	assertOrigin(t, srv.db, nodeUUID, "", routeTestDevice)

	rebased := uuid.NewString()
	target := filepath.Join(archive, "rebased.jpg")
	require.NoError(t, os.WriteFile(target, []byte("rebased bytes"), 0o644))
	rec = agentRequest(t, h, http.MethodPost, "/api/v1/agent/rebase", routeTestAgentKey, map[string]any{
		"nodeUuid": rebased, "targetPath": target, "sizeBytes": 13, "agentId": "someone-else",
	})
	if rec.Code != http.StatusOK {
		// The route refuses unknown fields; retry without the spoofed one.
		require.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
		rec = agentRequest(t, h, http.MethodPost, "/api/v1/agent/rebase", routeTestAgentKey, map[string]any{
			"nodeUuid": rebased, "targetPath": target, "sizeBytes": 13,
		})
	}
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assertOrigin(t, srv.db, rebased, "", routeTestDevice)
}

func TestNodeOriginTelemetryFillsKind(t *testing.T) {
	t.Parallel()
	srv, _, _ := setupUploadTestArchive(t)
	mine := originAgentUpload(t, srv, "MINE.JPG", []byte("this device"))
	theirs := originBrowserUpload(t, srv, "THEIRS.JPG", []byte("from a browser")).NodeUUID
	other := originUnknownDeviceNode(t, srv, "other-device")

	post := func(mobile bool) {
		body := map[string]any{
			"agentId": routeTestDevice, "timestampUnix": 1, "scratchStorage": scratchBlock(1, 1, 0),
		}
		if mobile {
			body["mobile"] = mobileBlock()
		}
		rec := postTelemetry(t, srv, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	post(true)
	assertOrigin(t, srv.db, mine, "mobile", routeTestDevice)
	assertOrigin(t, srv.db, other, "", "other-device")
	assertOrigin(t, srv.db, theirs, "browser", "")

	// A later post never rewrites a kind that is set.
	post(false)
	assertOrigin(t, srv.db, mine, "mobile", routeTestDevice)
}

// originUnknownDeviceNode adds a node created by agentID, of unknown kind.
func originUnknownDeviceNode(t *testing.T, srv *Server, agentID string) string {
	t.Helper()
	ctx := context.Background()
	id := originBrowserUpload(t, srv, "SEED.JPG", []byte("seed for "+agentID)).NodeUUID
	node, err := srv.db.Reader.GetMediaNodeByUUID(ctx, id)
	require.NoError(t, err)
	nodeUUID := uuid.NewString()
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: nodeUUID, StorageLocationID: node.StorageLocationID,
			FilePath: node.FilePath + ".other", FileName: "other.jpg", FileExt: ".jpg",
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		return q.SetDeviceNodeOrigin(ctx, sqlcgen.SetDeviceNodeOriginParams{NodeID: n.ID, AgentID: agentID})
	}))
	return nodeUUID
}

func TestAssetOriginAndDeviceFilters(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "alice", true, "local")

	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "main", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		if _, err := q.CreateDevicePairing(ctx, sqlcgen.CreateDevicePairingParams{
			AgentID: "pixel", FriendlyLabel: "Anna's Pixel", CreatedAt: 1, CreatedBy: "user:test",
		}); err != nil {
			return err
		}
		if err := q.SetDevicePairingKind(ctx, sqlcgen.SetDevicePairingKindParams{AgentID: "pixel", Kind: "PHONE"}); err != nil {
			return err
		}
		for _, sp := range []struct{ name, kind, device string }{
			{"phone.jpg", "", "pixel"},
			{"desktop.jpg", "", "mac"},
			{"web.jpg", "browser", ""},
			{"scanned.jpg", "scan", ""},
			{"unknown.jpg", "", ""},
		} {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				StorageLocationID: loc.ID, NodeUuid: "uuid-" + sp.name,
				FilePath: loc.RootPath + "/" + sp.name, FileName: sp.name, FileExt: ".jpg",
				IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			switch {
			case sp.device != "":
				err = q.SetDeviceNodeOrigin(ctx, sqlcgen.SetDeviceNodeOriginParams{NodeID: n.ID, AgentID: sp.device})
			case sp.kind != "":
				err = q.SetNodeOrigin(ctx, sqlcgen.SetNodeOriginParams{NodeID: n.ID, Kind: nullStr(sp.kind)})
			}
			if err != nil {
				return err
			}
		}
		return nil
	}))

	list := func(query string) []string {
		t.Helper()
		out := getJSON[struct {
			Assets []assetDTO `json:"assets"`
			Total  int64      `json:"total"`
		}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?"+query, adminCookie, nil))
		names := []string{}
		for _, a := range out.Assets {
			names = append(names, a.FileName)
		}
		assert.Equal(t, int64(len(names)), out.Total, query)
		return names
	}
	assert.ElementsMatch(t, []string{"phone.jpg"}, list("origin=mobile"))
	assert.ElementsMatch(t, []string{"web.jpg", "scanned.jpg"}, list("origin=browser&origin=scan"))
	assert.ElementsMatch(t, []string{"phone.jpg", "desktop.jpg"}, list("device=pixel&device=mac"))
	assert.Empty(t, list("origin=scan&device=pixel"))
	assert.Empty(t, list("origin=inbox"))
	// The smart-search-free filtered and unstacked query paths.
	assert.ElementsMatch(t, []string{"phone.jpg"}, list("device=pixel&lifecycleState=ACTIVE&stack=false"))

	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets?origin=drone", adminCookie, nil))
	assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, rr.Body.String())

	facets := getJSON[struct {
		Origin []facetOptionDTO `json:"origin"`
		Device []facetOptionDTO `json:"device"`
	}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets/facets?device=pixel&origin=mobile", adminCookie, nil))
	assert.Equal(t, []facetOptionDTO{{Value: "mobile", Label: "Phone", Count: 1}}, facets.Origin)
	assert.Equal(t, []facetOptionDTO{{Value: "pixel", Label: "Anna's Pixel", Count: 1}}, facets.Device)

	body := []byte(`{"name":"From devices","query":{"device":["pixel","mac"],"origin":"mobile"}}`)
	created := getJSON[collectionDTO](t, handler, withSessionCookie(http.MethodPost, "/api/v1/collections", adminCookie, body))
	path := fmt.Sprintf("/api/v1/collections/%d", created.ID)
	count := getJSON[collectionCountOut](t, handler, withSessionCookie(http.MethodGet, path+"/count", adminCookie, nil))
	assets := getJSON[struct {
		Assets []assetDTO `json:"assets"`
	}](t, handler, withSessionCookie(http.MethodGet, path+"/assets", adminCookie, nil))
	assert.Equal(t, int64(1), count.Total)
	require.Len(t, assets.Assets, 1)
	assert.Equal(t, "phone.jpg", assets.Assets[0].FileName)
}

func nullStr(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }
