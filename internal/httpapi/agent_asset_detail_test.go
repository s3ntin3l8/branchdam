package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/users"
)

func agentAssetDetailGet(t *testing.T, srv *Server, uuid string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/agent/assets/"+uuid, nil)
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

func agentAssetDetailNode(t *testing.T, database *db.DB, loc int64, uuid, name, ext string, tweak func(*sqlcgen.InsertMediaNodeParams)) sqlcgen.MediaNode {
	t.Helper()
	var n sqlcgen.MediaNode
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		p := sqlcgen.InsertMediaNodeParams{
			NodeUuid: uuid, StorageLocationID: loc,
			FilePath: "/tmp/assets_archive/" + name, FileName: name, FileExt: ext,
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		}
		if tweak != nil {
			tweak(&p)
		}
		n, err = q.InsertMediaNode(context.Background(), p)
		return err
	}))
	return n
}

func agentAssetDetailMeta(t *testing.T, database *db.DB, nodeID int64, rows [][3]string) {
	t.Helper()
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		for _, r := range rows {
			if err := q.InsertNodeMetadata(context.Background(), sqlcgen.InsertNodeMetadataParams{
				NodeID: nodeID, Source: r[0], Key: r[1], Value: r[2],
			}); err != nil {
				return err
			}
		}
		return nil
	}))
}

func TestAgentAssetDetail(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)
	ctx := context.Background()
	sl := agentAssetsLocation(t, database)

	const photoUUID = "00000000-0000-4000-8000-00000000d001"
	const videoUUID = "00000000-0000-4000-8000-00000000d002"
	photo := agentAssetDetailNode(t, database, sl.ID, photoUUID, "IMG_0001.jpg", "jpg", func(p *sqlcgen.InsertMediaNodeParams) {
		p.CameraMake = sql.NullString{String: "Canon", Valid: true}
		p.CameraModel = sql.NullString{String: "EOS R5", Valid: true}
		p.LensModel = sql.NullString{String: "RF24-70mm", Valid: true}
		p.CapturedAtUnix = sql.NullInt64{Int64: 1760000000, Valid: true}
	})
	video := agentAssetDetailNode(t, database, sl.ID, videoUUID, "clip.mp4", "mp4", nil)

	owner, err := users.NewService(database).EnsureSystemUser(ctx)
	require.NoError(t, err)
	ownerID := owner.ID
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, tag := range []string{"zebra", "alpha"} {
			if _, err := q.InsertAssetTag(ctx, sqlcgen.InsertAssetTagParams{NodeID: photo.ID, Tag: tag, Source: "user", CreatedByUserID: ownerID}); err != nil {
				return err
			}
		}
		return nil
	}))
	agentAssetDetailMeta(t, database, photo.ID, [][3]string{
		{"exiftool", "width", "6000"}, {"exiftool", "height", "4000"},
		{"internal", "internal:capture_time_source", "exif_local"},
		{"internal", "internal:capture_tz", "Europe/Berlin"},
	})
	agentAssetDetailMeta(t, database, video.ID, [][3]string{
		{"ffprobe", "width", "1920"}, {"ffprobe", "height", "1080"},
		{"ffprobe", "duration_seconds", "12.5"},
	})

	code, body := agentAssetDetailGet(t, srv, photoUUID)
	require.Equal(t, http.StatusOK, code, string(body))
	var got AgentAssetDetail
	require.NoError(t, json.Unmarshal(body, &got))
	assert.Equal(t, photoUUID, got.NodeUUID)
	assert.Equal(t, "IMG_0001.jpg", got.FileName)
	assert.Equal(t, "image/jpeg", got.MimeType)
	assert.Equal(t, "TIER3_MASTER_ARCHIVE", got.Tier)
	assert.Equal(t, "Canon", got.CameraMake)
	assert.Equal(t, "EOS R5", got.CameraModel)
	assert.Equal(t, "RF24-70mm", got.LensModel)
	assert.Equal(t, 6000, got.Width)
	assert.Equal(t, 4000, got.Height)
	assert.Zero(t, got.DurationMs)
	assert.Equal(t, "exif_local", got.CaptureTimeSource)
	assert.Equal(t, "2025-10-09T10:53:20+02:00", got.CapturedAt)
	assert.Equal(t, int64(1760000000), got.CapturedAtUnix)
	assert.Equal(t, []string{"alpha", "zebra"}, got.Tags)
	assert.NotEmpty(t, got.ThumbState)

	// The wire carries nothing about places or people.
	var keys map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(body, &keys))
	for _, banned := range []string{"gps", "latitude", "longitude", "location", "place", "people", "faces"} {
		assert.NotContains(t, keys, banned)
	}

	code, body = agentAssetDetailGet(t, srv, videoUUID)
	require.Equal(t, http.StatusOK, code, string(body))
	got = AgentAssetDetail{}
	require.NoError(t, json.Unmarshal(body, &got))
	assert.Equal(t, int64(12500), got.DurationMs)
	assert.Equal(t, 1920, got.Width)
	assert.Equal(t, 1080, got.Height)
	assert.Equal(t, "", got.CapturedAt)
	assert.Equal(t, "", got.LensModel)
	assert.Equal(t, []string{}, got.Tags)
	// [] on the wire, never null.
	assert.JSONEq(t, `[]`, string(func() json.RawMessage {
		require.NoError(t, json.Unmarshal(body, &keys))
		return keys["tags"]
	}()))

	// The checked-in fixture has exactly the keys of a real response.
	raw, err := os.ReadFile(contractFixtureDir + "/asset_detail_response.json")
	require.NoError(t, err)
	var fixture map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &fixture))
	// Huma adds "$schema" to every response; the fixtures leave it out.
	delete(keys, "$schema")
	assert.Equal(t, mapKeys(fixture), mapKeys(keys))
}

func mapKeys(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func TestAgentAssetDetail_NotVisible(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)
	ctx := context.Background()
	sl := agentAssetsLocation(t, database)

	trashed := agentAssetsInsertState(t, database, sl.ID, "gone.jpg", 1, "TRASHED")
	parent := agentAssetsInsertState(t, database, sl.ID, "parent.jpg", 2, "ACTIVE")
	var comp sqlcgen.MediaNode
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		comp, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "00000000-0000-4000-8000-0000000000bb", StorageLocationID: sl.ID,
			FilePath: "/tmp/assets_archive/parent.srt", FileName: "parent.srt", FileExt: "srt",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		_, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parent.ID, TargetNodeID: comp.ID, RelationshipType: "PROXY_OF",
			Confidence: 1, Tier: 1, Resolver: "test", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}))

	for _, uuid := range []string{trashed.NodeUuid, comp.NodeUuid, "00000000-0000-4000-8000-00000000ffff", "not-a-uuid"} {
		code, body := agentAssetDetailGet(t, srv, uuid)
		assert.Equal(t, http.StatusNotFound, code, uuid)
		assert.Contains(t, string(body), "NODE_NOT_FOUND", uuid)
	}
	code, _ := agentAssetDetailGet(t, srv, parent.NodeUuid)
	assert.Equal(t, http.StatusOK, code)
}

func TestAgentAssetDetail_RefusesNonDevices(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	userCookie, userID := mintSessionForUser(t, database, srv.localAuth.users, "bob", false, "local")
	token, _, err := patSvc.Mint(ctx, userID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)

	const path = "/api/v1/agent/assets/00000000-0000-4000-8000-00000000d001"
	for name, req := range map[string]*http.Request{
		"anonymous": httptest.NewRequest(http.MethodGet, path, nil),
		"session":   withSessionCookie(http.MethodGet, path, userCookie, nil),
		"pat":       bearerJSON(http.MethodGet, path, token, ""),
	} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code, name)
	}
}
