package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/sse"
)

type repathPlanResp struct {
	Fingerprint string `json:"fingerprint"`
	Items       []struct {
		NodeID int64  `json:"nodeId"`
		From   string `json:"from"`
		To     string `json:"to"`
		Status string `json:"status"`
		Reason string `json:"reason"`
	} `json:"items"`
	Counts struct {
		Move      int `json:"move"`
		Collision int `json:"collision"`
		ReadOnly  int `json:"read_only"`
		Skipped   int `json:"skipped"`
	} `json:"counts"`
}

func postRepathPlan(t *testing.T, srv *Server, headers map[string]string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/repath/plan", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	return rr
}

func adminHeaders() map[string]string {
	return map[string]string{
		"X-Authentik-Username": "alice",
		"X-Authentik-Groups":   "admins",
	}
}

func seedArchiveNode(t *testing.T, srv *Server, locID int64, archiveDir, relPath, state string, capturedAt *int64, makeStr, modelStr string, writeDisk bool) sqlcgen.MediaNode {
	t.Helper()
	abs := filepath.Join(archiveDir, filepath.FromSlash(relPath))
	if writeDisk {
		require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o755))
		require.NoError(t, os.WriteFile(abs, []byte("test-bytes"), 0o644))
	}
	if state == "" {
		state = "ACTIVE"
	}
	var capAt sql.NullInt64
	if capturedAt != nil {
		capAt = sql.NullInt64{Int64: *capturedAt, Valid: true}
	}
	var makeNull, modelNull sql.NullString
	if makeStr != "" {
		makeNull = sql.NullString{String: makeStr, Valid: true}
	}
	if modelStr != "" {
		modelNull = sql.NullString{String: modelStr, Valid: true}
	}
	var node sqlcgen.MediaNode
	err := srv.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		node, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          "uuid-" + relPath + "-" + state,
			StorageLocationID: locID,
			FilePath:          abs,
			FileName:          filepath.Base(abs),
			FileExt:           filepath.Ext(abs),
			SizeBytes:         10,
			MtimeUnix:         1700000000,
			IndexingStatus:    "INDEXED_FULL",
			GraphStatus:       "UNLINKED",
			LifecycleState:    state,
			CapturedAtUnix:    capAt,
			CameraMake:        makeNull,
			CameraModel:       modelNull,
		})
		return err
	})
	require.NoError(t, err)
	return node
}

func snapshotTree(t *testing.T, root string) []string {
	t.Helper()
	var entries []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(root, p)
		require.NoError(t, rerr)
		if rel != "." {
			entries = append(entries, filepath.ToSlash(rel))
		}
		return nil
	})
	require.NoError(t, err)
	sort.Strings(entries)
	return entries
}

func TestRepathPlanRoute_GroupingReadOnlyAndDryRunInvariant(t *testing.T) {
	t.Parallel()
	srv, loc, archiveDir := setupUploadTestArchive(t)
	ts := time.Date(2025, 8, 10, 14, 30, 0, 0, time.UTC).Unix()

	master := seedArchiveNode(t, srv, loc.ID, archiveDir, "inbox/DJI_0001.MP4", "ACTIVE", &ts, "DJI", "Air 3", true)
	xmp := seedArchiveNode(t, srv, loc.ID, archiveDir, "inbox/DJI_0001.MP4.xmp", "ACTIVE", nil, "", "", true)
	srtAbs := filepath.Join(archiveDir, "inbox", "DJI_0001.SRT")
	require.NoError(t, os.WriteFile(srtAbs, []byte("1\n00:00:00,000 --> 00:00:01,000\n"), 0o644))

	beforeTree := snapshotTree(t, archiveDir)
	beforeRows, err := srv.db.Reader.ListMediaNodesForRepath(context.Background(), loc.ID)
	require.NoError(t, err)

	rr := postRepathPlan(t, srv, adminHeaders(), map[string]any{
		"storageLocationId": loc.ID,
		"limit":             50,
		"offset":            0,
	})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	var resp repathPlanResp
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	assert.Equal(t, 3, resp.Counts.Move)
	assert.Equal(t, 0, resp.Counts.Collision)
	assert.Equal(t, 0, resp.Counts.ReadOnly)
	assert.Equal(t, 0, resp.Counts.Skipped)
	require.Len(t, resp.Items, 3)

	wantDir := "2025/2025-08-10_Air 3"
	byFrom := map[string]int64{}
	for _, it := range resp.Items {
		assert.Equal(t, "move", it.Status)
		assert.Equal(t, wantDir+"/"+filepath.Base(it.From), it.To)
		byFrom[it.From] = it.NodeID
	}
	assert.Equal(t, master.ID, byFrom["inbox/DJI_0001.MP4"])
	assert.Equal(t, xmp.ID, byFrom["inbox/DJI_0001.MP4.xmp"])
	assert.Equal(t, int64(0), byFrom["inbox/DJI_0001.SRT"])

	// Dry-run invariant: disk tree and DB rows are completely unchanged.
	afterTree := snapshotTree(t, archiveDir)
	afterRows, err := srv.db.Reader.ListMediaNodesForRepath(context.Background(), loc.ID)
	require.NoError(t, err)
	assert.Equal(t, beforeTree, afterTree)
	assert.Equal(t, beforeRows, afterRows)
}

func TestRepathPlanRoute_CollisionsSkipsAndPagination(t *testing.T) {
	t.Parallel()
	srv, loc, archiveDir := setupUploadTestArchive(t)
	ts := time.Date(2025, 8, 11, 9, 0, 0, 0, time.UTC).Unix()

	// Occupied target collision (master + companion both marked collision).
	seedArchiveNode(t, srv, loc.ID, archiveDir, "batch1/IMG_100.JPG", "ACTIVE", &ts, "Sony", "A7C", true)
	require.NoError(t, os.WriteFile(filepath.Join(archiveDir, "batch1", "IMG_100.xmp"), []byte("<xmp/>"), 0o644))
	// Existing file at target (already in place, so omitted itself, but blocks batch1/IMG_100.JPG).
	seedArchiveNode(t, srv, loc.ID, archiveDir, "2025/2025-08-11_A7C/IMG_100.JPG", "ACTIVE", &ts, "Sony", "A7C", true)

	// Two sources rendering to the same target.
	seedArchiveNode(t, srv, loc.ID, archiveDir, "batch2/DUP.JPG", "ACTIVE", &ts, "Sony", "A7C", true)
	seedArchiveNode(t, srv, loc.ID, archiveDir, "batch3/DUP.JPG", "ACTIVE", &ts, "Sony", "A7C", true)

	// Missing capture time -> skipped.
	seedArchiveNode(t, srv, loc.ID, archiveDir, "batch4/NODATE.JPG", "ACTIVE", nil, "Sony", "A7C", true)

	// Group with a project file -> whole group skipped.
	seedArchiveNode(t, srv, loc.ID, archiveDir, "batch5/EDIT.MP4", "ACTIVE", &ts, "Sony", "A7C", true)
	require.NoError(t, os.WriteFile(filepath.Join(archiveDir, "batch5", "EDIT.drp"), []byte("<drp/>"), 0o644))

	// Page with limit=2, offset=1 -> items has 2, counts has full totals.
	rr := postRepathPlan(t, srv, adminHeaders(), map[string]any{
		"storageLocationId": loc.ID,
		"limit":             2,
		"offset":            1,
	})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	var page repathPlanResp
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &page))
	assert.Len(t, page.Items, 2)
	assert.Equal(t, 0, page.Counts.Move)
	assert.Equal(t, 4, page.Counts.Collision) // batch1/IMG_100.JPG, batch1/IMG_100.xmp, batch2/DUP.JPG, batch3/DUP.JPG
	assert.Equal(t, 3, page.Counts.Skipped)   // batch4/NODATE.JPG, batch5/EDIT.MP4, batch5/EDIT.drp

	// Fetch all to inspect reasons.
	rrAll := postRepathPlan(t, srv, adminHeaders(), map[string]any{
		"storageLocationId": loc.ID,
		"limit":             50,
		"offset":            0,
	})
	require.Equal(t, http.StatusOK, rrAll.Code)
	var all repathPlanResp
	require.NoError(t, json.Unmarshal(rrAll.Body.Bytes(), &all))
	require.NotEmpty(t, all.Fingerprint)
	assert.Equal(t, all.Fingerprint, page.Fingerprint)
	for _, it := range all.Items {
		assert.NotEqual(t, "move", it.Status, "expected no moves for %s", it.From)
		assert.NotEmpty(t, it.Reason, "expected reason for %s", it.From)
	}
}

func TestRepathPlanRoute_ReadOnlyNonTier3AndPrefixEscape(t *testing.T) {
	t.Parallel()
	srv, _, _ := setupUploadTestArchive(t)

	// Create a read-only TIER3_MASTER_ARCHIVE and a TIER1_LOCAL_SCRATCH.
	roDir := filepath.Join(t.TempDir(), "ro-archive")
	require.NoError(t, os.MkdirAll(roDir, 0o755))
	tier1Dir := filepath.Join(t.TempDir(), "tier1")
	require.NoError(t, os.MkdirAll(tier1Dir, 0o755))

	var roLoc, tier1Loc sqlcgen.StorageLocation
	err := srv.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		roLoc, err = q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     "ROArchive",
			RootPath: roDir,
			Tier:     "TIER3_MASTER_ARCHIVE",
			ReadOnly: 1,
		})
		if err != nil {
			return err
		}
		tier1Loc, err = q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     "Scratch",
			RootPath: tier1Dir,
			Tier:     "TIER1_LOCAL_SCRATCH",
			Prunable: 1,
		})
		return err
	})
	require.NoError(t, err)

	ts := time.Date(2025, 9, 1, 8, 0, 0, 0, time.UTC).Unix()
	seedArchiveNode(t, srv, roLoc.ID, roDir, "raw/IMG_1.ARW", "ACTIVE", &ts, "Sony", "A1", true)

	// Read-only location returns computed targets marked read_only.
	rrRO := postRepathPlan(t, srv, adminHeaders(), map[string]any{
		"storageLocationId": roLoc.ID,
		"pathPrefix":        "raw",
	})
	require.Equal(t, http.StatusOK, rrRO.Code, rrRO.Body.String())
	var roResp repathPlanResp
	require.NoError(t, json.Unmarshal(rrRO.Body.Bytes(), &roResp))
	assert.Equal(t, 1, roResp.Counts.ReadOnly)
	require.Len(t, roResp.Items, 1)
	assert.Equal(t, "read_only", roResp.Items[0].Status)
	assert.Equal(t, "2025/2025-09-01_A1/IMG_1.ARW", roResp.Items[0].To)

	// Non-Tier-3 location is refused.
	rrT1 := postRepathPlan(t, srv, adminHeaders(), map[string]any{
		"storageLocationId": tier1Loc.ID,
	})
	assert.Equal(t, http.StatusUnprocessableEntity, rrT1.Code, rrT1.Body.String())

	// pathPrefix escapes and non-directory prefixes are refused (lexical, symlink, and file).
	outsideDir := t.TempDir()
	require.NoError(t, os.Symlink(outsideDir, filepath.Join(roDir, "escape-link")))
	for _, badPrefix := range []string{"../etc", "/etc", "raw/../../etc", "escape-link", "raw/IMG_1.ARW"} {
		rrBad := postRepathPlan(t, srv, adminHeaders(), map[string]any{
			"storageLocationId": roLoc.ID,
			"pathPrefix":        badPrefix,
		})
		assert.Equal(t, http.StatusUnprocessableEntity, rrBad.Code, "prefix %q: %s", badPrefix, rrBad.Body.String())
	}
}

func TestRepathPlanRoute_AuthzRequiresAdminAndRejectsMachine(t *testing.T) {
	t.Parallel()
	srv, loc, _ := setupUploadTestArchive(t)
	authzCfg := *srv.cfg()
	authzCfg.Authz = config.Authz{Groups: []string{"dam-admins"}}
	authzSrv := New(Deps{
		Config:         &authzCfg,
		DB:             srv.db,
		Guard:          srv.guard,
		Hub:            sse.New(),
		Version:        "test",
		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey),
	})
	body := map[string]any{"storageLocationId": loc.ID}

	// Non-admin browser user -> 403.
	rrUser := postRepathPlan(t, authzSrv, map[string]string{
		"X-Authentik-Username": "bob",
		"X-Authentik-Groups":   "users",
	}, body)
	assert.Equal(t, http.StatusForbidden, rrUser.Code, rrUser.Body.String())

	// Machine principal (paired device API key) -> 403.
	rrAgent := postRepathPlan(t, authzSrv, map[string]string{
		"X-API-Key": routeTestAgentKey,
	}, body)
	assert.Equal(t, http.StatusForbidden, rrAgent.Code, rrAgent.Body.String())

	// Admin browser user -> 200.
	rrAdmin := postRepathPlan(t, authzSrv, map[string]string{
		"X-Authentik-Username": "alice",
		"X-Authentik-Groups":   "dam-admins",
	}, body)
	assert.Equal(t, http.StatusOK, rrAdmin.Code, rrAdmin.Body.String())
}

func TestRepathPlanRoute_TimeoutCanceledAndBudget(t *testing.T) {
	t.Parallel()
	srv, loc, _ := setupUploadTestArchive(t)
	raw, err := json.Marshal(map[string]any{"storageLocationId": loc.ID})
	require.NoError(t, err)

	postWithCtx := func(ctx context.Context) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/repath/plan", bytes.NewReader(raw)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		for k, v := range adminHeaders() {
			req.Header.Set(k, v)
		}
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)
		return rr
	}

	expiredCtx, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	rrTimeout := postWithCtx(expiredCtx)
	assert.Equal(t, http.StatusGatewayTimeout, rrTimeout.Code, rrTimeout.Body.String())

	canceledCtx, cancelCanceled := context.WithCancel(context.Background())
	cancelCanceled()
	rrCanceled := postWithCtx(canceledCtx)
	assert.Equal(t, 499, rrCanceled.Code, rrCanceled.Body.String())

	assert.Equal(t, 10*time.Second, repathPlanBudget(nil))
	assert.Equal(t, 10*time.Second, repathPlanBudget(&config.Config{HTTP: config.HTTP{WriteTimeoutSecs: 0}}))
	assert.Equal(t, 500*time.Millisecond, repathPlanBudget(&config.Config{HTTP: config.HTTP{WriteTimeoutSecs: 1}}))
	assert.Equal(t, 3*time.Second, repathPlanBudget(&config.Config{HTTP: config.HTTP{WriteTimeoutSecs: 5}}))
	assert.Equal(t, 10*time.Second, repathPlanBudget(&config.Config{HTTP: config.HTTP{WriteTimeoutSecs: 15}}))
	assert.Equal(t, 10*time.Second, repathPlanBudget(&config.Config{HTTP: config.HTTP{WriteTimeoutSecs: 60}}))
}

func TestRepathPlan_PreservesUploadNamingOverDisagreeingEXIF(t *testing.T) {
	installUploadExiftoolDouble(t)
	srv, loc, _ := setupUploadTestArchive(t)
	srv.prober = probe.New()

	tpl := "{yyyy}/{yyyy}-{mm}-{dd}_{camera_model}/{original_name}"
	srv.cfgProvider = staticConfigProvider{cfg: &config.Config{
		Ingest: config.Ingest{NamingTemplate: tpl},
	}}

	headerTs := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	probedTs := time.Date(2026, 8, 15, 12, 34, 56, 0, time.UTC)

	// 1. Upload with X-Camera-Model and X-Capture-Timestamp differing from EXIF.
	payload1 := []byte("EXIF:Make=Sony\nEXIF:Model=EXIFCam\nEXIF:LensModel=FE 24-70mm\nEXIF:DateTimeOriginal=2026:08:15 12:34:56\n")
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(payload1))
	req1.Header.Set("X-API-Key", routeTestAgentKey)
	req1.Header.Set("X-Filename", "IMG_0001.JPG")
	req1.Header.Set("X-Camera-Model", "HeaderCam")
	req1.Header.Set("X-Capture-Timestamp", strconv.FormatInt(headerTs.Unix(), 10))
	rec1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusCreated, rec1.Code, rec1.Body.String())

	var up1 AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec1.Body.Bytes(), &up1))
	// EXIF outranks the client time for the date; the client camera still names the folder.
	assert.Equal(t, "2026/2026-08-15_HeaderCam/IMG_0001.JPG", up1.RelativePath)

	// Probed metadata on media_nodes is preserved (not overwritten by headers).
	node1, err := srv.db.Reader.GetMediaNodeByUUID(context.Background(), up1.NodeUUID)
	require.NoError(t, err)
	assert.Equal(t, "EXIFCam", node1.CameraModel.String)
	assert.Equal(t, probedTs.Unix(), node1.CapturedAtUnix.Int64)
	assert.Equal(t, "HeaderCam", node1.UploadCameraModel.String)
	assert.Equal(t, probedTs.Unix(), node1.UploadCapturedAtUnix.Int64)

	// 2. Upload with no headers uses probed values.
	payload2 := []byte("EXIF:Make=Canon\nEXIF:Model=ProbedCam\nEXIF:DateTimeOriginal=2026:08:15 12:34:56\n")
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(payload2))
	req2.Header.Set("X-API-Key", routeTestAgentKey)
	req2.Header.Set("X-Filename", "IMG_0002.JPG")
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, req2)
	require.Equal(t, http.StatusCreated, rec2.Code, rec2.Body.String())

	var up2 AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &up2))
	assert.Equal(t, "2026/2026-08-15_ProbedCam/IMG_0002.JPG", up2.RelativePath)

	// Dry run with the same template omits both uploaded files as already in place.
	rrPlan := postRepathPlan(t, srv, adminHeaders(), map[string]any{
		"storageLocationId": loc.ID,
	})
	require.Equal(t, http.StatusOK, rrPlan.Code, rrPlan.Body.String())
	var planResp repathPlanResp
	require.NoError(t, json.Unmarshal(rrPlan.Body.Bytes(), &planResp))
	assert.Empty(t, planResp.Items)
	assert.Equal(t, 0, planResp.Counts.Move)

	// 3. Explicit metadata correction on node1 via pipeline.Commit (exercising
	// reconcilePromotedColumns) is reflected in the planned target while
	// preserving unrelated promoted columns such as LensModel and CameraMake.
	editedTs := time.Date(2024, 4, 5, 6, 7, 8, 0, time.UTC)
	require.NotNil(t, node1.FastHash)
	require.NotNil(t, node1.FullHash)
	_, err = pipeline.Commit(context.Background(), srv.db, loc.ID, []pipeline.Result{{
		Path:        node1.FilePath,
		FileName:    node1.FileName,
		FileExt:     node1.FileExt,
		Size:        node1.SizeBytes,
		ModTime:     time.Unix(node1.MtimeUnix, 0).UTC(),
		FastHash:    *node1.FastHash,
		FullHash:    *node1.FullHash,
		ExifProbed:  true,
		CameraModel: "CorrectedCam",
		CapturedAt:  &editedTs,
	}}, 0)
	require.NoError(t, err)

	updated1, err := srv.db.Reader.GetMediaNodeByUUID(context.Background(), up1.NodeUUID)
	require.NoError(t, err)
	assert.Equal(t, "Sony", updated1.CameraMake.String)
	assert.Equal(t, "FE 24-70mm", updated1.LensModel.String)
	assert.Equal(t, "CorrectedCam", updated1.CameraModel.String)
	assert.Equal(t, editedTs.Unix(), updated1.CapturedAtUnix.Int64)
	assert.False(t, updated1.UploadCameraModel.Valid)
	assert.False(t, updated1.UploadCapturedAtUnix.Valid)

	rrEdited := postRepathPlan(t, srv, adminHeaders(), map[string]any{
		"storageLocationId": loc.ID,
	})
	require.Equal(t, http.StatusOK, rrEdited.Code, rrEdited.Body.String())
	var editedResp repathPlanResp
	require.NoError(t, json.Unmarshal(rrEdited.Body.Bytes(), &editedResp))
	require.Len(t, editedResp.Items, 1)
	assert.Equal(t, node1.ID, editedResp.Items[0].NodeID)
	assert.Equal(t, "2026/2026-08-15_HeaderCam/IMG_0001.JPG", editedResp.Items[0].From)
	assert.Equal(t, "2024/2024-04-05_CorrectedCam/IMG_0001.JPG", editedResp.Items[0].To)
	assert.Equal(t, "move", editedResp.Items[0].Status)
}
