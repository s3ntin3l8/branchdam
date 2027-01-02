package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

func createMultipartUploadRequest(t *testing.T, filename string, content []byte, formFields map[string]string) (*http.Request, string) {
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	for k, v := range formFields {
		require.NoError(t, writer.WriteField(k, v))
	}

	part, err := writer.CreateFormFile("file", filename)
	require.NoError(t, err)
	_, err = part.Write(content)
	require.NoError(t, err)

	require.NoError(t, writer.Close())

	req := httptest.NewRequest(http.MethodPost, "/api/v1/upload", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("X-Authentik-Username", "operator")
	return req, writer.FormDataContentType()
}

func TestWebUpload_MultipartSuccess(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)

	tmpDir := t.TempDir()
	archiveDir := filepath.Join(tmpDir, "archive")
	require.NoError(t, os.MkdirAll(archiveDir, 0o755))

	var archiveLoc sqlcgen.StorageLocation
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		archiveLoc, err = q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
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
	content := []byte("Camera RAW photo file content for web upload test")

	req, _ := createMultipartUploadRequest(t, "DSC_1001.ARW", content, map[string]string{
		"overrideCameraModel": "Sony A7IV",
		"overrideCapturedAt":  "1787998200", // 2026-08-29
		"applyNamingTemplate": "true",
	})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusCreated, rec.Code)

	var resp WebUploadResponse
	err = json.Unmarshal(rec.Body.Bytes(), &resp)
	require.NoError(t, err)

	assert.Equal(t, "UPLOADED", resp.Status)
	assert.NotEmpty(t, resp.NodeUUID)
	assert.NotEmpty(t, resp.Blake3Hash)
	assert.Contains(t, resp.RelativePath, "Sony A7IV")
	assert.Contains(t, resp.RelativePath, "DSC_1001.ARW")
	assert.Equal(t, int64(len(content)), resp.BytesWritten)
	assert.Equal(t, resp.NodeUUID, resp.Asset.NodeUUID)

	// Verify file on disk
	diskPath := filepath.Join(archiveDir, resp.RelativePath)
	diskBytes, err := os.ReadFile(diskPath)
	require.NoError(t, err)
	assert.Equal(t, content, diskBytes)

	// Verify media node in database
	node, err := database.Reader.GetMediaNodeByUUID(context.Background(), resp.NodeUUID)
	require.NoError(t, err)
	assert.Equal(t, archiveLoc.ID, node.StorageLocationID)
	// The upload engine computes the BLAKE3 full hash in-stream, so the
	// node is INDEXED_FULL -- what the scanner assigns to a file it has
	// fully hashed (pipeline.IndexingStatusFor) -- not INDEXED_SHALLOW.
	assert.Equal(t, "INDEXED_FULL", node.IndexingStatus)
	assert.Equal(t, "INDEXED_FULL", resp.Asset.IndexingStatus)
	assert.NotNil(t, node.FastHash)
	assert.Equal(t, resp.Blake3Hash, *node.FullHash)
}

func TestWebUpload_ProcessesRW2And3GP(t *testing.T) {
	srv, database, _, _, _, _ := serverWithGuard(t)
	ctx := context.Background()
	archiveDir := t.TempDir()
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name:     "Writable archive",
			RootPath: archiveDir,
			Tier:     "TIER3_MASTER_ARCHIVE",
		})
		return err
	}))
	syncGuardFromDB(t, srv, database)

	binDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "ffprobe"), []byte(`#!/bin/sh
printf '%s\n' '{"format":{"format_name":"3gp"}}'
`), 0o755))
	t.Setenv("PATH", binDir)
	srv.prober = probe.New().WithGuard(srv.guard)
	handler := srv.Handler()

	upload := func(t *testing.T, name string, content []byte) sqlcgen.MediaNode {
		t.Helper()
		req, _ := createMultipartUploadRequest(t, name, content, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		var resp WebUploadResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.Equal(t, "UPLOADED", resp.Status)
		node, err := database.Reader.GetMediaNodeByUUID(ctx, resp.NodeUUID)
		require.NoError(t, err)
		return node
	}

	t.Run("rw2", func(t *testing.T) {
		// Decodable bytes under a RAW filename exercise the pHash gate without a RAW decoder.
		var content bytes.Buffer
		require.NoError(t, png.Encode(&content, image.NewRGBA(image.Rect(0, 0, 64, 64))))
		node := upload(t, "photo.rw2", content.Bytes())
		assert.Equal(t, "rw2", node.FileExt)
		assert.True(t, node.Phash.Valid, "the image upload should produce a pHash")
	})

	t.Run("3gp", func(t *testing.T) {
		node := upload(t, "clip.3gp", []byte("video fixture for fake ffprobe"))
		assert.Equal(t, "3gp", node.FileExt)
		rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
		require.NoError(t, err)
		formats := make(map[string]string)
		for _, row := range rows {
			if row.Source == "ffprobe" {
				formats[row.Key] = row.Value
			}
		}
		assert.Equal(t, "3gp", formats["format_name"])
	})
}

func TestWebUpload_PreserveRelativePath(t *testing.T) {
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
	content := []byte("Video footage content")

	req, _ := createMultipartUploadRequest(t, "CLIP_01.MP4", content, map[string]string{
		"relativePath":        "Shoots/2026_ProjectA",
		"applyNamingTemplate": "false",
	})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusCreated, rec.Code)

	var resp WebUploadResponse
	err = json.Unmarshal(rec.Body.Bytes(), &resp)
	require.NoError(t, err)

	assert.Equal(t, "UPLOADED", resp.Status)
	assert.Equal(t, filepath.Join("Shoots", "2026_ProjectA", "CLIP_01.MP4"), filepath.Clean(resp.RelativePath))

	diskPath := filepath.Join(archiveDir, "Shoots", "2026_ProjectA", "CLIP_01.MP4")
	diskBytes, err := os.ReadFile(diskPath)
	require.NoError(t, err)
	assert.Equal(t, content, diskBytes)
}

func TestWebUpload_AuthRejection(t *testing.T) {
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

	// 1. Unauthenticated (no X-Authentik-Username)
	req, _ := createMultipartUploadRequest(t, "test.jpg", []byte("data"), nil)
	req.Header.Del("X-Authentik-Username")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestWebUpload_AdminGroupGating(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)
	srv.cfg().Authz.Groups = []string{"dam-admins"}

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

	// Non-admin user
	reqNonAdmin, _ := createMultipartUploadRequest(t, "test.jpg", []byte("data"), nil)
	reqNonAdmin.Header.Set("X-Authentik-Username", "regular_user")
	reqNonAdmin.Header.Set("X-Authentik-Groups", "viewers|editors")

	recNonAdmin := httptest.NewRecorder()
	handler.ServeHTTP(recNonAdmin, reqNonAdmin)
	assert.Equal(t, http.StatusForbidden, recNonAdmin.Code)

	// Admin user
	reqAdmin, _ := createMultipartUploadRequest(t, "test.jpg", []byte("data"), nil)
	reqAdmin.Header.Set("X-Authentik-Username", "admin_user")
	reqAdmin.Header.Set("X-Authentik-Groups", "dam-admins|staff")

	recAdmin := httptest.NewRecorder()
	handler.ServeHTTP(recAdmin, reqAdmin)
	assert.Equal(t, http.StatusCreated, recAdmin.Code)
}

func TestWebUpload_ReadOnlyLocationConflict(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)

	tmpDir := t.TempDir()
	roDir := filepath.Join(tmpDir, "ro_archive")
	require.NoError(t, os.MkdirAll(roDir, 0o755))

	var roLoc sqlcgen.StorageLocation
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		roLoc, err = q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     "ROArchive",
			RootPath: roDir,
			Tier:     "TIER3_MASTER_ARCHIVE",
			ReadOnly: 1, // Read-only
			Prunable: 0,
		})
		return err
	})
	require.NoError(t, err)

	handler := srv.Handler()

	req, _ := createMultipartUploadRequest(t, "test.jpg", []byte("data"), map[string]string{
		"storageLocationId": strconv.FormatInt(roLoc.ID, 10),
	})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	// Should be refused as read-only (403 Forbidden)
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestWebUpload_PathTraversalRejection(t *testing.T) {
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

	// Traversal in relative path
	req, _ := createMultipartUploadRequest(t, "payload.sh", []byte("malicious"), map[string]string{
		"relativePath":        "../../etc",
		"applyNamingTemplate": "false",
	})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestWebUpload_CollisionHandling(t *testing.T) {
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

	// Upload 1
	req1, _ := createMultipartUploadRequest(t, "photo.jpg", []byte("file 1 content"), map[string]string{
		"relativePath":        "coll_test",
		"applyNamingTemplate": "false",
	})
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	assert.Equal(t, http.StatusCreated, rec1.Code)

	var resp1 WebUploadResponse
	require.NoError(t, json.Unmarshal(rec1.Body.Bytes(), &resp1))
	assert.Equal(t, filepath.Join("coll_test", "photo.jpg"), filepath.Clean(resp1.RelativePath))

	// Upload 2 (same name and path)
	req2, _ := createMultipartUploadRequest(t, "photo.jpg", []byte("file 2 content"), map[string]string{
		"relativePath":        "coll_test",
		"applyNamingTemplate": "false",
	})
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	assert.Equal(t, http.StatusCreated, rec2.Code)

	var resp2 WebUploadResponse
	require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &resp2))
	assert.Equal(t, filepath.Join("coll_test", "photo_1.jpg"), filepath.Clean(resp2.RelativePath))
}

func TestWebUpload_ContentDedup(t *testing.T) {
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
	payload := []byte("identical binary content for web dedup")

	// First upload
	req1, _ := createMultipartUploadRequest(t, "dedup.jpg", payload, map[string]string{
		"relativePath":        "dedup_test",
		"applyNamingTemplate": "false",
	})
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	assert.Equal(t, http.StatusCreated, rec1.Code)

	var resp1 WebUploadResponse
	require.NoError(t, json.Unmarshal(rec1.Body.Bytes(), &resp1))
	assert.Equal(t, "UPLOADED", resp1.Status)

	// Second upload with same content
	req2, _ := createMultipartUploadRequest(t, "another_name.jpg", payload, map[string]string{
		"relativePath":        "dedup_test",
		"applyNamingTemplate": "false",
	})
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	assert.Equal(t, http.StatusOK, rec2.Code)
	assert.Equal(t, "true", rec2.Header().Get("X-Dedup"))

	var resp2 WebUploadResponse
	require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &resp2))
	assert.Equal(t, "DEDUPLICATED", resp2.Status)
	assert.Equal(t, resp1.NodeUUID, resp2.NodeUUID)
	assert.NotZero(t, resp2.Asset.ID)
	assert.Equal(t, resp1.Asset.ID, resp2.Asset.ID)
	assert.Equal(t, resp1.Asset.SizeBytes, resp2.Asset.SizeBytes)
	assert.Positive(t, resp2.Asset.SizeBytes)
	assert.Equal(t, int64(len(payload)), resp2.Asset.SizeBytes)
}

func TestWebUpload_ContentDedup_PreFlightHash(t *testing.T) {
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
	payload := []byte("distinct content for preflight dedup test")
	blake3Hash, err := hashing.FullHash(bytes.NewReader(payload))
	require.NoError(t, err)

	// First upload
	req1, _ := createMultipartUploadRequest(t, "original.jpg", payload, map[string]string{
		"relativePath":        "preflight_test",
		"applyNamingTemplate": "false",
	})
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	assert.Equal(t, http.StatusCreated, rec1.Code)

	var resp1 WebUploadResponse
	require.NoError(t, json.Unmarshal(rec1.Body.Bytes(), &resp1))
	assert.Equal(t, "UPLOADED", resp1.Status)
	assert.Equal(t, int64(len(payload)), resp1.Asset.SizeBytes)

	// Second upload with pre-flight X-Blake3-Hash header
	req2, _ := createMultipartUploadRequest(t, "preflight_dup.jpg", payload, map[string]string{
		"relativePath":        "preflight_test",
		"applyNamingTemplate": "false",
	})
	req2.Header.Set("X-Blake3-Hash", blake3Hash)

	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	assert.Equal(t, http.StatusOK, rec2.Code)
	assert.Equal(t, "true", rec2.Header().Get("X-Dedup"))

	var resp2 WebUploadResponse
	require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &resp2))
	assert.Equal(t, "DEDUPLICATED", resp2.Status)
	assert.Equal(t, resp1.NodeUUID, resp2.NodeUUID)
	assert.Equal(t, int64(0), resp2.BytesWritten)
	assert.NotZero(t, resp2.Asset.ID)
	assert.Equal(t, resp1.Asset.ID, resp2.Asset.ID)
	assert.Equal(t, resp1.Asset.SizeBytes, resp2.Asset.SizeBytes)
	assert.Positive(t, resp2.Asset.SizeBytes)
	assert.Equal(t, int64(len(payload)), resp2.Asset.SizeBytes)
}

func TestWebUpload_InvalidStorageLocation(t *testing.T) {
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

	// Non-existent storage location ID
	reqNonExistent, _ := createMultipartUploadRequest(t, "test.jpg", []byte("sample"), map[string]string{
		"storageLocationId": "99999",
	})
	recNonExistent := httptest.NewRecorder()
	handler.ServeHTTP(recNonExistent, reqNonExistent)
	assert.Equal(t, http.StatusBadRequest, recNonExistent.Code)

	// Negative storage location ID
	reqNegative, _ := createMultipartUploadRequest(t, "test.jpg", []byte("sample"), map[string]string{
		"storageLocationId": "-5",
	})
	recNegative := httptest.NewRecorder()
	handler.ServeHTTP(recNegative, reqNegative)
	assert.Equal(t, http.StatusBadRequest, recNegative.Code)

	// Non-numeric storage location ID
	reqInvalid, _ := createMultipartUploadRequest(t, "test.jpg", []byte("sample"), map[string]string{
		"storageLocationId": "not-a-number",
	})
	recInvalid := httptest.NewRecorder()
	handler.ServeHTTP(recInvalid, reqInvalid)
	assert.Equal(t, http.StatusBadRequest, recInvalid.Code)
}

func TestWebUpload_InactiveStorageLocation(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)

	tmpDir := t.TempDir()
	archiveDir := filepath.Join(tmpDir, "archive")
	require.NoError(t, os.MkdirAll(archiveDir, 0o755))

	var inactiveLoc sqlcgen.StorageLocation
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		inactiveLoc, err = q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     "InactiveLocation",
			RootPath: archiveDir,
			Tier:     "TIER3_MASTER_ARCHIVE",
			ReadOnly: 0,
			Prunable: 0,
		})
		if err != nil {
			return err
		}
		return q.SetStorageLocationActive(context.Background(), sqlcgen.SetStorageLocationActiveParams{
			ID:       inactiveLoc.ID,
			IsActive: 0,
		})
	})
	require.NoError(t, err)

	handler := srv.Handler()

	req, _ := createMultipartUploadRequest(t, "test.jpg", []byte("sample"), map[string]string{
		"storageLocationId": strconv.FormatInt(inactiveLoc.ID, 10),
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestWebUpload_DedupRaceOrphanCleanup(t *testing.T) {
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
	payload := []byte("distinct payload for dedup race orphan cleanup test")

	// First upload
	req1, _ := createMultipartUploadRequest(t, "first.jpg", payload, map[string]string{
		"relativePath":        "orphan_test",
		"applyNamingTemplate": "false",
	})
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusCreated, rec1.Code)

	var resp1 WebUploadResponse
	require.NoError(t, json.Unmarshal(rec1.Body.Bytes(), &resp1))
	firstFilePath := filepath.Join(archiveDir, resp1.RelativePath)
	_, err = os.Stat(firstFilePath)
	require.NoError(t, err, "first upload file must exist on disk")

	// Second upload without preflight hash: streams bytes to disk (as first_1.jpg),
	// then detects dedup match post-write, removes first_1.jpg, and returns DEDUPLICATED
	req2, _ := createMultipartUploadRequest(t, "first.jpg", payload, map[string]string{
		"relativePath":        "orphan_test",
		"applyNamingTemplate": "false",
	})
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	assert.Equal(t, http.StatusOK, rec2.Code)
	assert.Equal(t, "true", rec2.Header().Get("X-Dedup"))

	// Verify only first.jpg exists on disk and no orphan first_1.jpg exists
	orphanPath := filepath.Join(archiveDir, "orphan_test", "first_1.jpg")
	_, orphanErr := os.Stat(orphanPath)
	assert.True(t, os.IsNotExist(orphanErr), "orphan file must be cleaned up on dedup match")
}

func TestWebUpload_NonArchiveLocationRejected(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)

	tmpDir := t.TempDir()
	stagingDir := filepath.Join(tmpDir, "staging")
	exportsDir := filepath.Join(tmpDir, "exports")
	require.NoError(t, os.MkdirAll(stagingDir, 0o755))
	require.NoError(t, os.MkdirAll(exportsDir, 0o755))

	var stagingLoc, exportsLoc sqlcgen.StorageLocation
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		stagingLoc, err = q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     "Staging",
			RootPath: stagingDir,
			Tier:     "TIER0_LOCAL_STAGING",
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

	handler := srv.Handler()

	// Upload targeting TIER0_LOCAL_STAGING -> 400 Bad Request
	reqStaging, _ := createMultipartUploadRequest(t, "test.jpg", []byte("sample"), map[string]string{
		"storageLocationId": strconv.FormatInt(stagingLoc.ID, 10),
	})
	recStaging := httptest.NewRecorder()
	handler.ServeHTTP(recStaging, reqStaging)
	assert.Equal(t, http.StatusBadRequest, recStaging.Code)

	// Upload targeting TIER2_EXPORTS -> 400 Bad Request
	reqExports, _ := createMultipartUploadRequest(t, "test.jpg", []byte("sample"), map[string]string{
		"storageLocationId": strconv.FormatInt(exportsLoc.ID, 10),
	})
	recExports := httptest.NewRecorder()
	handler.ServeHTTP(recExports, reqExports)
	assert.Equal(t, http.StatusBadRequest, recExports.Code)
}

func TestWebUpload_VideoPHash(t *testing.T) {
	t.Parallel()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed, skipping")
	}

	srv, database, _, _, _, _ := serverWithGuard(t)
	ctx := context.Background()
	archiveDir := t.TempDir()
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name:     "Writable archive",
			RootPath: archiveDir,
			Tier:     "TIER3_MASTER_ARCHIVE",
		})
		return err
	}))
	syncGuardFromDB(t, srv, database)
	handler := srv.Handler()

	genVideo := func(t *testing.T, name, source string) []byte {
		t.Helper()
		p := filepath.Join(t.TempDir(), name)
		cmd := exec.Command(ffmpeg, "-v", "error", "-y",
			"-f", "lavfi", "-i", source,
			"-pix_fmt", "yuv420p", p,
		)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "ffmpeg generate %s: %s", name, string(out))
		b, err := os.ReadFile(p)
		require.NoError(t, err)
		return b
	}

	uploadFile := func(t *testing.T, name string, content []byte) sqlcgen.MediaNode {
		t.Helper()
		req, _ := createMultipartUploadRequest(t, name, content, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		var resp WebUploadResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.Equal(t, "UPLOADED", resp.Status)
		node, err := database.Reader.GetMediaNodeByUUID(ctx, resp.NodeUUID)
		require.NoError(t, err)
		return node
	}

	testsrcBytes := genVideo(t, "testsrc.mp4", "testsrc=size=64x64:rate=10:duration=2")

	t.Run("testsrc_produces_phash_and_source", func(t *testing.T) {
		node := uploadFile(t, "testsrc.mp4", testsrcBytes)
		require.True(t, node.Phash.Valid, "video upload should produce a pHash")
		assert.NotZero(t, node.Phash.Int64)

		src, err := database.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{
			NodeID: node.ID,
			Source: "internal",
			Key:    probe.PHashSourceMetadataKey,
		})
		require.NoError(t, err)
		assert.True(t, strings.HasPrefix(src, "video_frame@"), "got %q", src)
		assert.NotEqual(t, probe.PHashSourceUnavailable, src)
	})

	t.Run("black_records_unavailable_marker", func(t *testing.T) {
		blackBytes := genVideo(t, "black.mp4", "color=c=black:size=64x64:rate=10:duration=2")
		node := uploadFile(t, "black.mp4", blackBytes)
		assert.False(t, node.Phash.Valid, "uniform black video should not produce a pHash")

		src, err := database.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{
			NodeID: node.ID,
			Source: "internal",
			Key:    probe.PHashSourceMetadataKey,
		})
		require.NoError(t, err)
		assert.Equal(t, probe.PHashSourceUnavailable, src)
	})

	t.Run("disabled_by_config_skips_image_and_video_phash", func(t *testing.T) {
		srv.cfgProvider = staticConfigProvider{cfg: &config.Config{Workers: config.Workers{PerceptualHash: false}}}

		// Use a different file name/content so it doesn't content-dedup against testsrc.mp4.
		disabledBytes := genVideo(t, "disabled.mp4", "smptebars=size=64x64:rate=10:duration=2")
		vNode := uploadFile(t, "disabled.mp4", disabledBytes)
		assert.False(t, vNode.Phash.Valid, "video upload must skip pHash when workers.perceptualHash is false")
		_, err := database.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{
			NodeID: vNode.ID,
			Source: "internal",
			Key:    probe.PHashSourceMetadataKey,
		})
		assert.Error(t, err, "no phash_source marker should be written when perceptualHash is false")

		var imgBuf bytes.Buffer
		require.NoError(t, png.Encode(&imgBuf, image.NewRGBA(image.Rect(0, 0, 64, 64))))
		iNode := uploadFile(t, "disabled.png", imgBuf.Bytes())
		assert.False(t, iNode.Phash.Valid, "image upload must skip pHash when workers.perceptualHash is false")
	})
}

func TestWebUpload_RejectsHousekeepingFile(t *testing.T) {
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

	for _, name := range []string{"DJI_0001_D.SCR", "DJI_0001_D.THM", "PP-101.db", "desktop.ini"} {
		t.Run(name, func(t *testing.T) {
			req, _ := createMultipartUploadRequest(t, name, []byte("housekeeping bytes"), nil)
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
