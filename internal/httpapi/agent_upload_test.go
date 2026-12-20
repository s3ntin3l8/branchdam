package httpapi

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zeebo/blake3"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/settings"
)

func TestAgentUploadStreaming(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)

	tmpDir := t.TempDir()
	locDir := filepath.Join(tmpDir, "tier1")
	require.NoError(t, os.MkdirAll(locDir, 0o755))

	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     "MasterArchive",
			RootPath: locDir,
			Tier:     "TIER3_MASTER_ARCHIVE",
			ReadOnly: 0,
			Prunable: 0,
		})
		return err
	})
	require.NoError(t, err)

	syncGuardFromDB(t, srv, database)

	handler := srv.Handler()

	data := []byte("Hello, branchDAM streaming agent upload test bytes!")
	hasher := blake3.New()
	_, err = hasher.Write(data)
	require.NoError(t, err)
	expectedHash := hex.EncodeToString(hasher.Sum(nil))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data))
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", "PXL_20260829_001.dng")
	req.Header.Set("X-Blake3-Hash", expectedHash)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusCreated, rec.Code)

	var resp AgentUploadResponse
	err = json.Unmarshal(rec.Body.Bytes(), &resp)
	require.NoError(t, err)
	assert.Equal(t, "UPLOADED", resp.Status)
	assert.Equal(t, int64(len(data)), resp.BytesWritten)
	assert.Equal(t, expectedHash, resp.Blake3Hash)
	assert.NotEmpty(t, resp.NodeUUID)

	// Verify node in database
	node, err := database.Reader.GetMediaNodeByUUID(context.Background(), resp.NodeUUID)
	require.NoError(t, err)
	assert.Equal(t, "INDEXED_FULL", node.IndexingStatus, "full hash computed in-stream: same status the scanner assigns")
	assert.Equal(t, expectedHash, *node.FullHash)

	// The uploading device becomes the node's recorded creator, so it can
	// later rebase / delete its own upload.
	creator, err := database.Reader.GetNodeCreator(context.Background(), resp.NodeUUID)
	require.NoError(t, err)
	assert.Equal(t, "test-device", creator)
	// The server hashed the streamed bytes itself, so the hash is
	// server-computed even though a device sent them (#505).
	prov, err := database.Reader.GetFullHashProvenance(context.Background(), node.ID)
	require.NoError(t, err)
	assert.Equal(t, db.HashSourceServer, prov.Source)
	assert.Equal(t, expectedHash, prov.FullHash)

	// A second upload of identical bytes dedups onto the existing node; it
	// must not hand that node to whichever device uploaded the duplicate.
	_, err = database.ExecInTx(context.Background(), `UPDATE node_creators SET agent_id = 'someone-else' WHERE node_uuid = ?`, resp.NodeUUID)
	require.NoError(t, err)
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data))
	req2.Header.Set("X-API-Key", routeTestAgentKey)
	req2.Header.Set("X-Filename", "PXL_20260829_001_copy.dng")
	req2.Header.Set("X-Blake3-Hash", expectedHash)
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	assert.Equal(t, http.StatusOK, rec2.Code)
	creator, err = database.Reader.GetNodeCreator(context.Background(), resp.NodeUUID)
	require.NoError(t, err)
	assert.Equal(t, "someone-else", creator, "dedup must not reassign the creator")
}

func TestAgentUploadNoWritableLocation(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)

	handler := srv.Handler()

	data := []byte("sample payload")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data))
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", "test.jpg")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestAgentUploadChecksumMismatch(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)

	tmpDir := t.TempDir()
	locDir := filepath.Join(tmpDir, "tier1")
	require.NoError(t, os.MkdirAll(locDir, 0o755))

	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     "MasterArchive",
			RootPath: locDir,
			Tier:     "TIER3_MASTER_ARCHIVE",
			ReadOnly: 0,
			Prunable: 0,
		})
		return err
	})
	require.NoError(t, err)

	syncGuardFromDB(t, srv, database)

	handler := srv.Handler()

	data := []byte("sample payload")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data))
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", "test.jpg")
	req.Header.Set("X-Blake3-Hash", "0000000000000000000000000000000000000000000000000000000000000000")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestAgentUploadAuthForbidden(t *testing.T) {
	t.Parallel()
	srv, _, _, _, _, _ := serverWithGuard(t)

	handler := srv.Handler()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader([]byte("unauthed")))
	req.Header.Set("X-API-Key", "wrong-key")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func agentUploadArchiveAndExports(t *testing.T) (*Server, *db.DB, sqlcgen.StorageLocation, sqlcgen.StorageLocation) {
	t.Helper()
	srv, database, _, _, _, _ := serverWithGuard(t)

	tmpDir := t.TempDir()
	archiveDir := filepath.Join(tmpDir, "archive")
	exportsDir := filepath.Join(tmpDir, "exports")
	require.NoError(t, os.MkdirAll(archiveDir, 0o755))
	require.NoError(t, os.MkdirAll(exportsDir, 0o755))

	var (
		archiveLoc sqlcgen.StorageLocation
		exportsLoc sqlcgen.StorageLocation
	)
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		archiveLoc, err = q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     "MasterArchive",
			RootPath: archiveDir,
			Tier:     "TIER3_MASTER_ARCHIVE",
			ReadOnly: 0,
			Prunable: 0,
		})
		if err != nil {
			return err
		}
		exportsLoc, err = q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     "Exports",
			RootPath: exportsDir,
			Tier:     "TIER2_EXPORTS",
			ReadOnly: 0,
			Prunable: 0,
		})
		return err
	})
	require.NoError(t, err)

	syncGuardFromDB(t, srv, database)
	return srv, database, archiveLoc, exportsLoc
}

func TestAgentUploadMasterArchiveAndHardlink(t *testing.T) {
	t.Parallel()
	srv, database, archiveLoc, exportsLoc := agentUploadArchiveAndExports(t)
	archiveDir, exportsDir := archiveLoc.RootPath, exportsLoc.RootPath

	ctx := t.Context()
	base := *srv.cfg()
	base.Immich.AutoExport = true
	store, err := settings.NewStore(ctx, database, base, nil, nil)
	require.NoError(t, err)
	srv.cfgProvider = store
	handler := srv.Handler()

	require.NoError(t, store.Apply(ctx, map[string]any{"immich.autoExport": false}, nil, "test"))
	disabledReq := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", strings.NewReader("JPEG with export disabled"))
	disabledReq.Header.Set("X-API-Key", routeTestAgentKey)
	disabledReq.Header.Set("X-Filename", "disabled.JPG")
	disabledRec := httptest.NewRecorder()
	handler.ServeHTTP(disabledRec, disabledReq)
	require.Equal(t, http.StatusCreated, disabledRec.Code, disabledRec.Body.String())
	var disabledResp AgentUploadResponse
	require.NoError(t, json.Unmarshal(disabledRec.Body.Bytes(), &disabledResp))
	assert.FileExists(t, filepath.Join(archiveDir, disabledResp.RelativePath))
	entries, err := os.ReadDir(exportsDir)
	require.NoError(t, err)
	assert.Empty(t, entries)
	count, err := database.Reader.CountMediaNodes(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 1, count)
	disabledNode, err := database.Reader.GetMediaNodeByUUID(ctx, disabledResp.NodeUUID)
	require.NoError(t, err)
	disabledEdges, err := database.Reader.ListEdgesBySource(ctx, disabledNode.ID)
	require.NoError(t, err)
	assert.Empty(t, disabledEdges)

	require.NoError(t, store.Apply(ctx, nil, []string{"immich.autoExport"}, "test"))
	data := []byte("JPEG image binary content for testing standalone upload")
	hasher := blake3.New()
	_, err = hasher.Write(data)
	require.NoError(t, err)
	expectedHash := hex.EncodeToString(hasher.Sum(nil))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data))
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", "IMG_2026.JPG")
	req.Header.Set("X-Camera-Model", "Pixel 9 Pro")
	req.Header.Set("X-Capture-Timestamp", "1787998200") // 2026-08-29
	req.Header.Set("X-Blake3-Hash", expectedHash)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusCreated, rec.Code)

	var resp AgentUploadResponse
	err = json.Unmarshal(rec.Body.Bytes(), &resp)
	require.NoError(t, err)
	assert.Equal(t, "UPLOADED", resp.Status)
	assert.Equal(t, expectedHash, resp.Blake3Hash)
	assert.NotEmpty(t, resp.RelativePath)
	assert.Contains(t, resp.RelativePath, "Pixel 9 Pro")
	assert.Contains(t, resp.RelativePath, "IMG_2026.JPG")

	// Verify file exists on archive disk
	archiveFile := filepath.Join(archiveDir, resp.RelativePath)
	content, err := os.ReadFile(archiveFile)
	require.NoError(t, err)
	assert.Equal(t, data, content)

	// Verify hardlink exists in exports/immich/
	exportFile := filepath.Join(exportsDir, "immich", resp.RelativePath)
	exportContent, err := os.ReadFile(exportFile)
	require.NoError(t, err)
	assert.Equal(t, data, exportContent)
	archiveInfo, err := os.Stat(archiveFile)
	require.NoError(t, err)
	exportInfo, err := os.Stat(exportFile)
	require.NoError(t, err)
	assert.True(t, os.SameFile(archiveInfo, exportInfo))

	// Verify both nodes and edge in database
	archiveNode, err := database.Reader.GetMediaNodeByUUID(context.Background(), resp.NodeUUID)
	require.NoError(t, err)
	assert.Equal(t, archiveLoc.ID, archiveNode.StorageLocationID)

	edges, err := database.Reader.ListEdgesBySource(context.Background(), archiveNode.ID)
	require.NoError(t, err)
	require.Len(t, edges, 1)
	assert.Equal(t, "FINAL_EXPORT", edges[0].RelationshipType)
	assert.Equal(t, "immich_export", edges[0].Resolver)

	exportNode, err := database.Reader.GetMediaNodeByID(context.Background(), edges[0].TargetNodeID)
	require.NoError(t, err)
	assert.Equal(t, exportsLoc.ID, exportNode.StorageLocationID)
	assert.Equal(t, exportFile, exportNode.FilePath)

	// Test collision handling on duplicate upload with different content
	data2 := []byte("Different JPEG image content for collision test")
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data2))
	req2.Header.Set("X-API-Key", routeTestAgentKey)
	req2.Header.Set("X-Filename", "IMG_2026.JPG")
	req2.Header.Set("X-Camera-Model", "Pixel 9 Pro")
	req2.Header.Set("X-Capture-Timestamp", "1787998200") // 2026-08-29
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	assert.Equal(t, http.StatusCreated, rec2.Code)
	var resp2 AgentUploadResponse
	err = json.Unmarshal(rec2.Body.Bytes(), &resp2)
	require.NoError(t, err)
	assert.Contains(t, resp2.RelativePath, "IMG_2026_1.JPG")

	// Test RAW file upload (should NOT be linked to exports/immich/)
	rawData := []byte("RAW sensor payload")
	reqRaw := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(rawData))
	reqRaw.Header.Set("X-API-Key", routeTestAgentKey)
	reqRaw.Header.Set("X-Filename", "DSC_9999.ARW")
	reqRaw.Header.Set("X-Camera-Model", "Sony A7IV")
	reqRaw.Header.Set("X-Capture-Timestamp", "1787998200")
	recRaw := httptest.NewRecorder()
	handler.ServeHTTP(recRaw, reqRaw)
	assert.Equal(t, http.StatusCreated, recRaw.Code)
	var respRaw AgentUploadResponse
	err = json.Unmarshal(recRaw.Body.Bytes(), &respRaw)
	require.NoError(t, err)
	assert.Contains(t, respRaw.RelativePath, "DSC_9999.ARW")
	rawExportFile := filepath.Join(exportsDir, "immich", respRaw.RelativePath)
	_, statErr := os.Stat(rawExportFile)
	assert.True(t, os.IsNotExist(statErr), "RAW files should not be linked to Immich exports")
}

func TestAgentUploadImmichExportCopyWarning(t *testing.T) {
	t.Parallel()
	t.Run("copy succeeds", func(t *testing.T) {
		testAgentUploadImmichExportCopyWarning(t, false)
	})
	t.Run("destination appears during copy", func(t *testing.T) {
		testAgentUploadImmichExportCopyWarning(t, true)
	})
}

func testAgentUploadImmichExportCopyWarning(t *testing.T, destinationExists bool) {
	t.Helper()
	srv, _, archiveLoc, exportsLoc := agentUploadArchiveAndExports(t)
	srv.cfg().Immich.AutoExport = true
	var logs bytes.Buffer
	srv.log = slog.New(slog.NewJSONHandler(&logs, nil))
	srv.linkImmichExport = func(src, dst string) error {
		if destinationExists {
			// Simulate a competing writer after the route has checked the destination.
			require.NoError(t, srv.guard.MkdirAll(dst, 0o755))
		}
		return &os.LinkError{Op: "link", Old: src, New: dst, Err: syscall.EXDEV}
	}

	data := []byte("JPEG to copy across filesystems")
	const filename = "private-upload.JPG"
	const cameraModel = "Private Camera"
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data))
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", filename)
	req.Header.Set("X-Camera-Model", cameraModel)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var resp AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Contains(t, resp.RelativePath, filename)
	assert.Contains(t, resp.RelativePath, cameraModel)
	exportPath := filepath.Join(exportsLoc.RootPath, "immich", resp.RelativePath)
	archiveInfo, err := os.Stat(filepath.Join(archiveLoc.RootPath, resp.RelativePath))
	require.NoError(t, err)

	warning := `"level":"WARN","msg":"Immich export hardlink failed, falling back to byte copy"`
	loggedRoot, err := json.Marshal(exportsLoc.RootPath)
	require.NoError(t, err)
	loggedExport := `,"export_root":` + string(loggedRoot) + `,"node_uuid":"` + resp.NodeUUID + `"`
	assert.Equal(t, 1, strings.Count(logs.String(), warning))
	assert.Contains(t, logs.String(), warning+loggedExport)
	assert.NotContains(t, logs.String(), filename)
	assert.NotContains(t, logs.String(), cameraModel)

	failureWarning := `"level":"WARN","msg":"failed to create Immich export hardlink or copy"`
	if destinationExists {
		assert.DirExists(t, exportPath)
		assert.Contains(t, logs.String(), failureWarning+loggedExport+`,"err":"`+syscall.EEXIST.Error()+`"`)
		return
	}
	assert.NotContains(t, logs.String(), failureWarning)
	content, err := os.ReadFile(exportPath)
	require.NoError(t, err)
	assert.Equal(t, data, content)
	exportInfo, err := os.Stat(exportPath)
	require.NoError(t, err)
	assert.False(t, os.SameFile(archiveInfo, exportInfo))
}

func TestAgentUploadConcurrentSameFilenameNoTOCTOU(t *testing.T) {
	t.Parallel()
	// Two uploads of the same filename at the same timestamp must both succeed
	// and land in distinct on-disk paths. The O_EXCL loop guarantees no
	// Stat→Create window between the two goroutines.
	srv, database, _, _, _, _ := serverWithGuard(t)

	tmpDir := t.TempDir()
	archiveDir := filepath.Join(tmpDir, "archive")
	require.NoError(t, os.MkdirAll(archiveDir, 0o755))

	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     "MasterArchive",
			RootPath: archiveDir,
			Tier:     "TIER3_MASTER_ARCHIVE",
			ReadOnly: 0,
			Prunable: 0,
		})
		return err
	})
	require.NoError(t, err)

	syncGuardFromDB(t, srv, database)

	handler := srv.Handler()

	type result struct {
		nodeUUID string
		path     string
		code     int
	}

	results := make(chan result, 2)
	for i := range 2 {
		go func(i int) {
			data := []byte(fmt.Sprintf("concurrent upload payload bytes %d", i))
			req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data))
			req.Header.Set("X-API-Key", routeTestAgentKey)
			req.Header.Set("X-Filename", "CONCURRENT.JPG")
			req.Header.Set("X-Camera-Model", "TestCamera")
			req.Header.Set("X-Capture-Timestamp", "1787998200")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			var resp AgentUploadResponse
			_ = json.Unmarshal(rec.Body.Bytes(), &resp)
			results <- result{nodeUUID: resp.NodeUUID, path: resp.RelativePath, code: rec.Code}
		}(i)
	}

	r1 := <-results
	r2 := <-results
	assert.Equal(t, http.StatusCreated, r1.code)
	assert.Equal(t, http.StatusCreated, r2.code)
	// Both must have landed at different paths — no file was silently overwritten.
	assert.NotEqual(t, r1.path, r2.path, "concurrent uploads must produce distinct archive paths")
	_, err1 := os.Stat(filepath.Join(archiveDir, r1.path))
	_, err2 := os.Stat(filepath.Join(archiveDir, r2.path))
	assert.NoError(t, err1, "first upload's file must exist on disk")
	assert.NoError(t, err2, "second upload's file must exist on disk")

	// Verify fast_hash is populated (non-nil) in both DB nodes. This catches
	// any regression where O_WRONLY prevents ReadAt inside hashing.FastHash.
	node1, err := database.Reader.GetMediaNodeByUUID(context.Background(), r1.nodeUUID)
	require.NoError(t, err)
	assert.NotNil(t, node1.FastHash, "fast_hash must be populated for first upload node")

	node2, err := database.Reader.GetMediaNodeByUUID(context.Background(), r2.nodeUUID)
	require.NoError(t, err)
	assert.NotNil(t, node2.FastHash, "fast_hash must be populated for second upload node")
}

func TestAgentUploadContentDedup(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)

	tmpDir := t.TempDir()
	archiveDir := filepath.Join(tmpDir, "archive")
	require.NoError(t, os.MkdirAll(archiveDir, 0o755))

	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     "MasterArchive",
			RootPath: archiveDir,
			Tier:     "TIER3_MASTER_ARCHIVE",
			ReadOnly: 0,
			Prunable: 0,
		})
		return err
	})
	require.NoError(t, err)

	syncGuardFromDB(t, srv, database)

	handler := srv.Handler()
	data := []byte("identical upload bytes for dedup test")
	hasher := blake3.New()
	_, _ = hasher.Write(data)
	expectedHash := hex.EncodeToString(hasher.Sum(nil))

	// First upload: creates node
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data))
	req1.Header.Set("X-API-Key", routeTestAgentKey)
	req1.Header.Set("X-Filename", "FIRST.JPG")
	req1.Header.Set("X-Blake3-Hash", expectedHash)

	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusCreated, rec1.Code)

	var resp1 AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec1.Body.Bytes(), &resp1))
	require.Equal(t, "UPLOADED", resp1.Status)
	require.Equal(t, expectedHash, resp1.Blake3Hash)
	firstNode, err := database.Reader.GetMediaNodeByUUID(context.Background(), resp1.NodeUUID)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(archiveDir, filepath.FromSlash(resp1.RelativePath)), firstNode.FilePath,
		"a fresh upload's relativePath is location-relative")
	firstUUID := resp1.NodeUUID

	// Second upload with pre-flight X-Blake3-Hash header: pre-write dedup hit
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data))
	req2.Header.Set("X-API-Key", routeTestAgentKey)
	req2.Header.Set("X-Filename", "SECOND.JPG")
	req2.Header.Set("X-Blake3-Hash", expectedHash)

	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	assert.Equal(t, http.StatusOK, rec2.Code)
	assert.Equal(t, "true", rec2.Header().Get("X-Dedup"))

	var resp2 AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &resp2))
	assert.Equal(t, "DEDUPLICATED", resp2.Status)
	assert.Equal(t, firstUUID, resp2.NodeUUID)
	assert.Equal(t, expectedHash, resp2.Blake3Hash)
	assert.Equal(t, int64(0), resp2.BytesWritten)
	// relativePath names the existing node inside its location root, the
	// same value the first upload reported -- never the absolute file path.
	assert.Equal(t, resp1.RelativePath, resp2.RelativePath)

	// Third upload without X-Blake3-Hash header: post-compute dedup hit
	req3 := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data))
	req3.Header.Set("X-API-Key", routeTestAgentKey)
	req3.Header.Set("X-Filename", "THIRD.JPG")

	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, req3)
	assert.Equal(t, http.StatusOK, rec3.Code)
	assert.Equal(t, "true", rec3.Header().Get("X-Dedup"))

	var resp3 AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec3.Body.Bytes(), &resp3))
	assert.Equal(t, "DEDUPLICATED", resp3.Status)
	assert.Equal(t, firstUUID, resp3.NodeUUID)
	assert.Equal(t, resp1.RelativePath, resp3.RelativePath)
}

func TestAgentUploadContentDedup_AllowsReingestAfterMissing(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)

	tmpDir := t.TempDir()
	archiveDir := filepath.Join(tmpDir, "archive")
	require.NoError(t, os.MkdirAll(archiveDir, 0o755))

	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     "MasterArchive",
			RootPath: archiveDir,
			Tier:     "TIER3_MASTER_ARCHIVE",
			ReadOnly: 0,
			Prunable: 0,
		})
		return err
	})
	require.NoError(t, err)

	syncGuardFromDB(t, srv, database)

	handler := srv.Handler()
	data := []byte("content for missing node re-ingest test")

	// First upload: creates node1
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data))
	req1.Header.Set("X-API-Key", routeTestAgentKey)
	req1.Header.Set("X-Filename", "UPLOAD1.JPG")

	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusCreated, rec1.Code)

	var resp1 AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec1.Body.Bytes(), &resp1))
	require.Equal(t, "UPLOADED", resp1.Status)

	// Mark node1 as MISSING
	err = database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		n, err := q.GetMediaNodeByUUID(context.Background(), resp1.NodeUUID)
		if err != nil {
			return err
		}
		return q.MarkNodeMissing(context.Background(), n.ID)
	})
	require.NoError(t, err)

	// Second upload of identical content: should create fresh node2, NOT dedup to MISSING node1
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data))
	req2.Header.Set("X-API-Key", routeTestAgentKey)
	req2.Header.Set("X-Filename", "UPLOAD2.JPG")

	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	assert.Equal(t, http.StatusCreated, rec2.Code)

	var resp2 AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &resp2))
	assert.Equal(t, "UPLOADED", resp2.Status)
	// Routing through pipeline.Commit rebases the MISSING node onto the new
	// upload path (preserving its UUID and flipping lifecycle_state to ACTIVE).
	assert.Equal(t, resp1.NodeUUID, resp2.NodeUUID)
	node2, err := database.Reader.GetMediaNodeByUUID(context.Background(), resp2.NodeUUID)
	require.NoError(t, err)
	assert.Equal(t, "ACTIVE", node2.LifecycleState)
	assert.Equal(t, "UPLOAD2.JPG", node2.FileName)
}

func TestAgentUpload_InvalidFilename(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)

	tmpDir := t.TempDir()
	archiveDir := filepath.Join(tmpDir, "archive")
	require.NoError(t, os.MkdirAll(archiveDir, 0o755))

	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     "MasterArchive",
			RootPath: archiveDir,
			Tier:     "TIER3_MASTER_ARCHIVE",
			ReadOnly: 0,
			Prunable: 0,
		})
		return err
	})
	require.NoError(t, err)

	handler := srv.Handler()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader([]byte("test")))
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", "../../../etc/passwd")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestAgentUpload_DedupRaceOrphanCleanup(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)

	tmpDir := t.TempDir()
	archiveDir := filepath.Join(tmpDir, "archive")
	require.NoError(t, os.MkdirAll(archiveDir, 0o755))

	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     "MasterArchive",
			RootPath: archiveDir,
			Tier:     "TIER3_MASTER_ARCHIVE",
			ReadOnly: 0,
			Prunable: 0,
		})
		return err
	})
	require.NoError(t, err)

	syncGuardFromDB(t, srv, database)

	handler := srv.Handler()
	data := []byte("agent upload bytes for orphan cleanup test")

	// Upload 1
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data))
	req1.Header.Set("X-API-Key", routeTestAgentKey)
	req1.Header.Set("X-Filename", "TEST_ORPHAN.JPG")
	req1.Header.Set("X-Camera-Model", "TestCam")
	req1.Header.Set("X-Capture-Timestamp", "1787998200")

	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	assert.Equal(t, http.StatusCreated, rec1.Code)

	var resp1 AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec1.Body.Bytes(), &resp1))
	firstFile := filepath.Join(archiveDir, resp1.RelativePath)
	_, err = os.Stat(firstFile)
	require.NoError(t, err)

	// Upload 2 without X-Blake3-Hash: writes to TEST_ORPHAN_1.JPG then cleans it up upon dedup match
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data))
	req2.Header.Set("X-API-Key", routeTestAgentKey)
	req2.Header.Set("X-Filename", "TEST_ORPHAN.JPG")
	req2.Header.Set("X-Camera-Model", "TestCam")
	req2.Header.Set("X-Capture-Timestamp", "1787998200")

	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	assert.Equal(t, http.StatusOK, rec2.Code)
	assert.Equal(t, "true", rec2.Header().Get("X-Dedup"))

	// Check orphan file is not present
	dir := filepath.Dir(firstFile)
	orphanFile := filepath.Join(dir, "TEST_ORPHAN_1.JPG")
	_, statErr := os.Stat(orphanFile)
	assert.True(t, os.IsNotExist(statErr), "orphan file must be cleaned up on dedup match")
}

func TestAgentUpload_AutoSelectOnlyTier3(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)

	tmpDir := t.TempDir()
	stagingDir := filepath.Join(tmpDir, "staging")
	exportsDir := filepath.Join(tmpDir, "exports")
	require.NoError(t, os.MkdirAll(stagingDir, 0o755))
	require.NoError(t, os.MkdirAll(exportsDir, 0o755))

	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     "Staging",
			RootPath: stagingDir,
			Tier:     "TIER0_LOCAL_STAGING",
			ReadOnly: 0,
			Prunable: 0,
		})
		if err != nil {
			return err
		}
		_, err = q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     "Exports",
			RootPath: exportsDir,
			Tier:     "TIER2_EXPORTS",
			ReadOnly: 0,
			Prunable: 0,
		})
		return err
	})
	require.NoError(t, err)

	handler := srv.Handler()

	// Since no TIER3_MASTER_ARCHIVE location exists, auto-selection must fail (503 Service Unavailable)
	data := []byte("agent upload data")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data))
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", "test.jpg")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

// If the creator can't be recorded the upload must FAIL (and clean up), not
// report a fresh node the device could never rebase or delete.
func TestAgentUploadFailsAndCleansUpWhenCreatorCannotBeRecorded(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)
	archive := filepath.Join(t.TempDir(), "archive")
	require.NoError(t, os.MkdirAll(archive, 0o755))
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "MasterArchive", RootPath: archive, Tier: "TIER3_MASTER_ARCHIVE",
		})
		return err
	}))
	syncGuardFromDB(t, srv, database)
	// Test-only fault injection on the creator insert.
	_, err := database.ExecInTx(context.Background(), `CREATE TRIGGER fail_creator BEFORE INSERT ON node_creators
BEGIN SELECT RAISE(ABORT, 'injected failure'); END`)
	require.NoError(t, err)

	data := []byte("bytes that must not be left behind")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data))
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", "IMG_FAIL.JPG")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	assert.GreaterOrEqual(t, rec.Code, 500, "body=%s", rec.Body.String())
	var leftovers []string
	_ = filepath.WalkDir(archive, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			leftovers = append(leftovers, p)
		}
		return nil
	})
	assert.Empty(t, leftovers, "the written file must be removed when the upload fails")
	count, err := database.Reader.CountMediaNodes(context.Background())
	require.NoError(t, err)
	assert.Zero(t, count, "no node may be recorded for a failed upload")
}

// A directory symlink planted inside the archive that points outside every
// storage location must not let an upload write there. Guard refuses the
// path (it canonicalises outside all locations); the engine used to treat
// that refusal as "not a managed path" and fall back to raw os calls.
func TestAgentUploadRefusesSymlinkEscapeFromArchive(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)

	tmpDir := t.TempDir()
	archiveDir := filepath.Join(tmpDir, "archive")
	outside := filepath.Join(tmpDir, "outside")
	require.NoError(t, os.MkdirAll(archiveDir, 0o755))
	require.NoError(t, os.MkdirAll(outside, 0o755))
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "MasterArchive", RootPath: archiveDir, Tier: "TIER3_MASTER_ARCHIVE",
		})
		return err
	}))
	// 1787998200 is 2026-08-29: the naming template's year directory.
	if err := os.Symlink(outside, filepath.Join(archiveDir, "2026")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	data := []byte("payload that must not escape the archive")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data))
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", "IMG_ESCAPE.JPG")
	req.Header.Set("X-Camera-Model", "Pixel 9 Pro")
	req.Header.Set("X-Capture-Timestamp", "1787998200")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	var written []string
	_ = filepath.WalkDir(outside, func(p string, d os.DirEntry, err error) error {
		if err == nil && p != outside {
			written = append(written, p)
		}
		return nil
	})
	assert.Empty(t, written, "upload wrote outside the configured storage locations: %v", written)
	assert.NotEqual(t, http.StatusCreated, rec.Code, "upload through an escaping symlink must be refused, body=%s", rec.Body.String())
}

func TestAgentUpload_RejectsHousekeepingFile(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)

	archiveDir := filepath.Join(t.TempDir(), "archive")
	require.NoError(t, os.MkdirAll(archiveDir, 0o755))
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     "MasterArchive",
			RootPath: archiveDir,
			Tier:     "TIER3_MASTER_ARCHIVE",
		})
		return err
	}))
	syncGuardFromDB(t, srv, database)
	handler := srv.Handler()

	for _, name := range []string{"DJI_0001_D.SCR", "DJI_0001_D.THM", "PP-101.db", "Thumbs.db"} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader([]byte("housekeeping bytes")))
			req.Header.Set("X-API-Key", routeTestAgentKey)
			req.Header.Set("X-Filename", name)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
			var body map[string]any
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			assert.Equal(t, "ERR_SKIPPED_FILE", body["code"])
		})
	}

	entries, err := os.ReadDir(archiveDir)
	require.NoError(t, err)
	assert.Empty(t, entries, "rejected housekeeping uploads must not write files to the archive")
}
