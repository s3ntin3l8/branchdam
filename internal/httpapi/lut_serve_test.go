package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

func cameraTestCube() []byte {
	return []byte("LUT_3D_SIZE 2\n0 0 0\n0.5 0 0\n0 0.5 0\n0.5 0.5 0\n0 0 0.5\n0.5 0 0.5\n0 0.5 0.5\n0.5 0.5 0.5\n")
}

func lutGet(t *testing.T, srv *Server, target, inm string) *httptest.ResponseRecorder {
	t.Helper()
	req := withForwardHeaders(httptest.NewRequest(http.MethodGet, target, nil), "viewer", "dam-admins")
	if inm != "" {
		req.Header.Set("If-None-Match", inm)
	}
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	return rr
}

func TestGetLUTServesCameraLUTOverProfileDefault(t *testing.T) {
	t.Parallel()
	srv, database, cache, _ := newLUTTestServer(t)
	ctx := context.Background()
	const camera = "Osmo Pocket 3"

	// No LUT yet: 404 for the route, no hint on the asset.
	assert.Equal(t, http.StatusNotFound, lutGet(t, srv, "/api/v1/luts/dlog_m", "").Code)

	_, _, err := cache.SaveLUT("dlog_m", validTestCube())
	require.NoError(t, err)
	def := lutGet(t, srv, "/api/v1/luts/dlog_m?camera="+url.QueryEscape(camera), "")
	require.Equal(t, http.StatusOK, def.Code)
	assert.Equal(t, string(validTestCube()), def.Body.String(), "no camera LUT: the profile default is served")

	staged, err := cache.StageSaveCameraLUT("dlog_m", camera, "pocket3.cube", cameraTestCube())
	require.NoError(t, err)
	staged.Commit()
	cam := lutGet(t, srv, "/api/v1/luts/dlog_m?camera="+url.QueryEscape(camera), "")
	require.Equal(t, http.StatusOK, cam.Code)
	assert.Contains(t, cam.Body.String(), string(cameraTestCube()), "the camera LUT wins")
	other := lutGet(t, srv, "/api/v1/luts/dlog_m?camera=Other", "")
	assert.Equal(t, string(validTestCube()), other.Body.String(), "another camera falls back to the default")
	assert.Equal(t, string(validTestCube()), lutGet(t, srv, "/api/v1/luts/dlog_m", "").Body.String())

	etag := cam.Header().Get("ETag")
	require.NotEmpty(t, etag)
	assert.NotEqual(t, etag, def.Header().Get("ETag"))
	assert.Equal(t, http.StatusNotModified, lutGet(t, srv, "/api/v1/luts/dlog_m?camera="+url.QueryEscape(camera), etag).Code)

	assert.Equal(t, http.StatusNotFound, lutGet(t, srv, "/api/v1/luts/hlg", "").Code)
	assert.Equal(t, http.StatusUnprocessableEntity, lutGet(t, srv, "/api/v1/luts/dlog_m?camera=%00", "").Code)

	// The asset detail names the LUT, the camera one for that camera.
	var id int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "master", RootPath: "/media", Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198abcd-0000-7000-8000-000000000201", StorageLocationID: loc.ID,
			FilePath: "/media/a.mp4", FileName: "a.mp4", FileExt: "mp4",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			CameraModel: sql.NullString{String: camera, Valid: true},
		})
		if err != nil {
			return err
		}
		id = n.ID
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: n.ID, Source: "internal", Key: probe.ColorProfileMetadataKey, Value: probe.ColorProfileDLogM,
		})
	}))
	rr := lutGet(t, srv, "/api/v1/assets/"+strconv.FormatInt(id, 10), "")
	require.Equal(t, http.StatusOK, rr.Code)
	var body struct {
		DisplayLut *struct{ Profile, Camera, Etag string } `json:"displayLut"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
	require.NotNil(t, body.DisplayLut)
	assert.Equal(t, "dlog_m", body.DisplayLut.Profile)
	assert.Equal(t, camera, body.DisplayLut.Camera)
	assert.Equal(t, `"`+body.DisplayLut.Etag+`"`, etag)

	// A normal-profile node has no hint.
	_, err = database.ExecInTx(ctx, "UPDATE node_metadata SET value = 'normal' WHERE key = ?", probe.ColorProfileMetadataKey)
	require.NoError(t, err)
	rr = lutGet(t, srv, "/api/v1/assets/"+strconv.FormatInt(id, 10), "")
	assert.NotContains(t, rr.Body.String(), "displayLut")
}
