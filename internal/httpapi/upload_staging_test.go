package httpapi

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zeebo/blake3"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func setupUploadTestArchive(t *testing.T) (*Server, *sqlcgen.StorageLocation, string) {
	t.Helper()
	srv, database, _, _, _, _ := serverWithGuard(t)

	archiveDir := filepath.Join(t.TempDir(), "archive")
	require.NoError(t, os.MkdirAll(archiveDir, 0o755))

	var loc sqlcgen.StorageLocation
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		loc, err = q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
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
	return srv, &loc, archiveDir
}

func TestUploadRoute_ClientDisconnectLeavesNoFinalOrPartFile(t *testing.T) {
	t.Parallel()
	for _, reset := range []bool{false, true} {
		name := "graceful_FIN"
		if reset {
			name = "tcp_RST"
		}
		t.Run(name, func(t *testing.T) {
			srv, _, archiveDir := setupUploadTestArchive(t)
			logCapture := &uploadLogCaptureHandler{}
			srv.log = slog.New(logCapture)

			handlerDone := make(chan struct{})
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(handlerDone)
				srv.Handler().ServeHTTP(w, r)
			}))
			defer ts.Close()

			addr := strings.TrimPrefix(ts.URL, "http://")
			conn, err := net.Dial("tcp", addr)
			require.NoError(t, err)

			// Advertise 10,000 bytes, send only 256, then close (or RST) the socket mid-body.
			reqHeaders := fmt.Sprintf(
				"POST /api/v1/agent/upload HTTP/1.1\r\n"+
					"Host: %s\r\n"+
					"X-API-Key: %s\r\n"+
					"X-Filename: disconnected.jpg\r\n"+
					"Content-Length: 10000\r\n"+
					"\r\n",
				addr, routeTestAgentKey,
			)
			_, err = conn.Write([]byte(reqHeaders))
			require.NoError(t, err)
			_, err = conn.Write(bytes.Repeat([]byte("a"), 256))
			require.NoError(t, err)
			if reset {
				tcpConn, ok := conn.(*net.TCPConn)
				require.True(t, ok)
				require.NoError(t, tcpConn.SetLinger(0))
			}
			require.NoError(t, conn.Close())

			select {
			case <-handlerDone:
			case <-time.After(5 * time.Second):
				t.Fatal("upload handler did not finish after client disconnect")
			}

			var leftoverFiles []string
			require.NoError(t, filepath.WalkDir(archiveDir, func(path string, d fs.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if !d.IsDir() {
					leftoverFiles = append(leftoverFiles, path)
				}
				return nil
			}))
			assert.Empty(t, leftoverFiles, "disconnect mid-body must leave neither final nor .part file")

			nodes, err := srv.db.Reader.ListMediaNodesFiltered(context.Background(), sqlcgen.ListMediaNodesFilteredParams{Limit: 10})
			require.NoError(t, err)
			assert.Empty(t, nodes, "disconnect mid-body must not index any media node")
			assert.Zero(t, logCapture.countLevel(slog.LevelError), "client disconnect mid-body must not log an ERROR record")
		})
	}
}

type uploadLogCaptureHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *uploadLogCaptureHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *uploadLogCaptureHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}

func (h *uploadLogCaptureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *uploadLogCaptureHandler) WithGroup(string) slog.Handler      { return h }

func (h *uploadLogCaptureHandler) countLevel(level slog.Level) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, r := range h.records {
		if r.Level == level {
			n++
		}
	}
	return n
}

func TestWriteUploadError_NonCancellationStillLogsError(t *testing.T) {
	t.Parallel()
	srv, _, _ := setupUploadTestArchive(t)

	for _, tc := range []struct {
		name      string
		cancelCtx bool
		err       error
		wantError int
		wantDebug int
	}{
		{
			name:      "disk error with live context logs error",
			err:       errors.New("failed to write stream: no space left on device"),
			wantError: 1,
			wantDebug: 0,
		},
		{
			name:      "disk error even with cancelled context still logs error",
			cancelCtx: true,
			err:       errors.New("failed to write stream: no space left on device"),
			wantError: 1,
			wantDebug: 0,
		},
		{
			name:      "context.Canceled with live context still logs error",
			err:       context.Canceled,
			wantError: 1,
			wantDebug: 0,
		},
		{
			name:      "truncated body read logs debug not error",
			err:       fmt.Errorf("failed to write stream: %w", io.ErrUnexpectedEOF),
			wantError: 0,
			wantDebug: 1,
		},
		{
			name:      "cancelled context with context.Canceled logs debug not error",
			cancelCtx: true,
			err:       fmt.Errorf("resolve location: %w", context.Canceled),
			wantError: 0,
			wantDebug: 1,
		},
		{
			name:      "cancelled context with ECONNRESET logs debug not error",
			cancelCtx: true,
			err:       fmt.Errorf("failed to write stream: %w", syscall.ECONNRESET),
			wantError: 0,
			wantDebug: 1,
		},
		{
			name:      "cancelled context with net.ErrClosed logs debug not error",
			cancelCtx: true,
			err:       fmt.Errorf("failed to write stream: %w", net.ErrClosed),
			wantError: 0,
			wantDebug: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logCapture := &uploadLogCaptureHandler{}
			srv.log = slog.New(logCapture)

			ctx := context.Background()
			if tc.cancelCtx {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}

			rec := httptest.NewRecorder()
			srv.writeUploadError(ctx, rec, tc.err)
			assert.Equal(t, http.StatusInternalServerError, rec.Code)
			assert.Equal(t, tc.wantError, logCapture.countLevel(slog.LevelError))
			assert.Equal(t, tc.wantDebug, logCapture.countLevel(slog.LevelDebug))
		})
	}
}

func TestTUSIngestError_CancellationVsServerErrorLogging(t *testing.T) {
	t.Parallel()
	srv, _, _ := setupTUSUploadServer(t)

	for _, tc := range []struct {
		name      string
		cancelCtx bool
		err       error
		wantError int
		wantDebug int
	}{
		{
			name:      "cancelled context with context.Canceled logs debug not error",
			cancelCtx: true,
			err:       fmt.Errorf("resolve location: %w", context.Canceled),
			wantError: 0,
			wantDebug: 1,
		},
		{
			name:      "cancelled context with ECONNRESET logs debug not error",
			cancelCtx: true,
			err:       fmt.Errorf("failed to write stream: %w", syscall.ECONNRESET),
			wantError: 0,
			wantDebug: 1,
		},
		{
			name:      "cancelled context with net.ErrClosed logs debug not error",
			cancelCtx: true,
			err:       fmt.Errorf("failed to write stream: %w", net.ErrClosed),
			wantError: 0,
			wantDebug: 1,
		},
		{
			name:      "disk error with cancelled context still logs error",
			cancelCtx: true,
			err:       errors.New("failed to create directory: permission denied"),
			wantError: 1,
			wantDebug: 0,
		},
		{
			name:      "disk error with live context logs error",
			err:       errors.New("failed to create directory: permission denied"),
			wantError: 1,
			wantDebug: 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logCapture := &uploadLogCaptureHandler{}
			srv.log = slog.New(logCapture)

			ctx := context.Background()
			if tc.cancelCtx {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}

			_ = srv.tusIngestError(ctx, tc.err)
			assert.Equal(t, tc.wantError, logCapture.countLevel(slog.LevelError))
			assert.Equal(t, tc.wantDebug, logCapture.countLevel(slog.LevelDebug))
		})
	}
}

func TestUpload_StoresRealStatMtimeAfterRename(t *testing.T) {
	srv, _, _ := setupUploadTestArchive(t)

	// Freeze the app clock to a past date far from real wall-clock mtime so
	// any fallback to clock.Now() is immediately caught.
	frozen := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	clock.Freeze(frozen)
	defer clock.Unfreeze()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader([]byte("real mtime payload")))
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", "mtime_check.jpg")

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var resp AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))

	node, err := srv.db.Reader.GetMediaNodeByUUID(context.Background(), resp.NodeUUID)
	require.NoError(t, err)

	info, err := os.Lstat(node.FilePath)
	require.NoError(t, err)
	assert.Equal(t, info.ModTime().Unix(), node.MtimeUnix)
	assert.NotEqual(t, frozen.Unix(), node.MtimeUnix)
}

func TestUpload_ExportNextToIndexedRAWGetsSameStemEdge(t *testing.T) {
	t.Parallel()
	srv, loc, archiveDir := setupUploadTestArchive(t)
	srv.engine = graph.NewEngine(srv.db, nil, graph.FilenameStemResolver{})
	ctx := context.Background()

	// Seed and index a RAW master in 2026/07 using the scan pipeline.
	subDir := filepath.Join(archiveDir, "2026", "07")
	require.NoError(t, os.MkdirAll(subDir, 0o755))
	rawPath := filepath.Join(subDir, "DSC01234.ARW")
	require.NoError(t, os.WriteFile(rawPath, []byte("raw master bytes"), 0o644))
	rawInfo, err := os.Lstat(rawPath)
	require.NoError(t, err)

	storageLoc := storage.Location{
		ID:       loc.ID,
		Name:     loc.Name,
		RootPath: archiveDir,
		Tier:     loc.Tier,
		ReadOnly: false,
	}
	scanDeps := pipeline.ScanDeps{
		DB:     srv.db,
		Guard:  srv.guard,
		Prober: srv.prober,
		Engine: srv.engine,
	}
	rawRes, err := pipeline.ProcessFile(ctx, scanDeps, storageLoc, indexer.Record{
		Path:    rawPath,
		Size:    rawInfo.Size(),
		ModTime: rawInfo.ModTime(),
	})
	require.NoError(t, err)
	_, err = pipeline.Commit(ctx, srv.db, loc.ID, []pipeline.Result{*rawRes}, 0)
	require.NoError(t, err)
	pipeline.ResolveNodeEdges(ctx, scanDeps, rawPath, nil)

	rawNode, err := srv.db.Reader.GetLiveNodeByPath(ctx, rawPath)
	require.NoError(t, err)

	// Upload a same-stem JPG export into the same directory.
	req, _ := createMultipartUploadRequest(t, "DSC01234.jpg", []byte("exported jpeg bytes"), nil)
	q := req.URL.Query()
	q.Set("applyNamingTemplate", "false")
	q.Set("relativePath", "2026/07")
	q.Set("storageLocationId", fmt.Sprintf("%d", loc.ID))
	req.URL.RawQuery = q.Encode()
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var resp WebUploadResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	exportNode, err := srv.db.Reader.GetMediaNodeByUUID(ctx, resp.NodeUUID)
	require.NoError(t, err)

	edges, err := srv.db.Reader.ListEdgesForNodes(ctx, fmt.Sprintf("[%d,%d]", rawNode.ID, exportNode.ID))
	require.NoError(t, err)
	require.NotEmpty(t, edges, "uploaded export next to indexed RAW must get a lineage edge")

	found := false
	for _, e := range edges {
		if e.SourceNodeID == rawNode.ID && e.TargetNodeID == exportNode.ID && e.RelationshipType == "FINAL_EXPORT" && e.Resolver == "filename_stem" {
			found = true
			break
		}
	}
	assert.True(t, found, "expected FINAL_EXPORT edge from RAW %d to uploaded export %d, got %+v", rawNode.ID, exportNode.ID, edges)
}

func TestUpload_ReuploadToArchivedAndTrashedPath_CreatesFreshActiveNode(t *testing.T) {
	t.Parallel()
	srv, loc, _ := setupUploadTestArchive(t)
	ctx := context.Background()

	uploadSamePath := func(filename string, payload []byte) AgentUploadResponse {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(payload))
		req.Header.Set("X-API-Key", routeTestAgentKey)
		req.Header.Set("X-Filename", filename)
		req.Header.Set("X-Storage-Location-Id", fmt.Sprintf("%d", loc.ID))
		req.Header.Set("X-Apply-Naming-Template", "false")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		var resp AgentUploadResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		return resp
	}

	// 1. ARCHIVED at path with unchanged content.
	archivedPayload := []byte("archived unchanged payload")
	first := uploadSamePath("archived_same.jpg", archivedPayload)
	firstNode, err := srv.db.Reader.GetMediaNodeByUUID(ctx, first.NodeUUID)
	require.NoError(t, err)
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.ArchiveMediaNode(ctx, firstNode.ID)
	}))
	require.NoError(t, os.Remove(firstNode.FilePath))

	reArchivedSame := uploadSamePath("archived_same.jpg", archivedPayload)
	assert.NotEqual(t, first.NodeUUID, reArchivedSame.NodeUUID)
	node1, err := srv.db.Reader.GetMediaNodeByUUID(ctx, reArchivedSame.NodeUUID)
	require.NoError(t, err)
	assert.Equal(t, "ACTIVE", node1.LifecycleState)
	assert.Equal(t, firstNode.FilePath, node1.FilePath)

	// 2. ARCHIVED at path with changed content (must still be ACTIVE, not archived successor).
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.ArchiveMediaNode(ctx, node1.ID)
	}))
	require.NoError(t, os.Remove(node1.FilePath))

	reArchivedChanged := uploadSamePath("archived_same.jpg", []byte("archived changed payload"))
	assert.NotEqual(t, node1.NodeUuid, reArchivedChanged.NodeUUID)
	node2, err := srv.db.Reader.GetMediaNodeByUUID(ctx, reArchivedChanged.NodeUUID)
	require.NoError(t, err)
	assert.Equal(t, "ACTIVE", node2.LifecycleState)
	assert.Equal(t, node1.FilePath, node2.FilePath)

	// 3. TRASHED at path, then a different file uploaded to the same path.
	trashedPayload := []byte("trashed unchanged payload")
	trashedFirst := uploadSamePath("trashed_same.jpg", trashedPayload)
	trashedFirstNode, err := srv.db.Reader.GetMediaNodeByUUID(ctx, trashedFirst.NodeUUID)
	require.NoError(t, err)
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.MarkNodeTrashed(ctx, trashedFirstNode.ID)
	}))
	require.NoError(t, os.Remove(trashedFirstNode.FilePath))

	// Re-sending the identical bytes is now answered as deduplicated (a device
	// upload never brings trashed content back, see upload_trashed_dedup_test.go),
	// so the fresh node at the trashed node's path comes from changed content.
	reTrashed := uploadSamePath("trashed_same.jpg", []byte("trashed changed payload"))
	assert.NotEqual(t, trashedFirst.NodeUUID, reTrashed.NodeUUID)
	node3, err := srv.db.Reader.GetMediaNodeByUUID(ctx, reTrashed.NodeUUID)
	require.NoError(t, err)
	assert.Equal(t, "ACTIVE", node3.LifecycleState)
	assert.Equal(t, trashedFirstNode.FilePath, node3.FilePath)

	// Deliberate trade-off: restoring the earlier TRASHED node must fail with
	// ErrAssetPathCollision rather than overwriting the new live upload.
	_, err = pipeline.RestoreTrashedAsset(ctx, srv.db, srv.guard, nil, trashedFirstNode.ID)
	require.ErrorIs(t, err, pipeline.ErrAssetPathCollision)
}

func TestUpload_RejectsPartFilename(t *testing.T) {
	t.Parallel()
	srv, _, archiveDir := setupUploadTestArchive(t)

	for _, name := range []string{"photo.jpg.part", "PHOTO.PART"} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader([]byte("part payload")))
		req.Header.Set("X-API-Key", routeTestAgentKey)
		req.Header.Set("X-Filename", name)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code, "filename %q must be rejected with 400", name)
	}

	var files []string
	require.NoError(t, filepath.WalkDir(archiveDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() {
			files = append(files, path)
		}
		return nil
	}))
	assert.Empty(t, files)
}

func TestUpload_AgentRebaseMissingNodeRecordsCreator(t *testing.T) {
	t.Parallel()
	srv, loc, archiveDir := setupUploadTestArchive(t)
	ctx := context.Background()

	payload := []byte("scan-then-missing-then-agent-upload")
	origPath := filepath.Join(archiveDir, "scanned.jpg")
	require.NoError(t, os.WriteFile(origPath, payload, 0o644))
	info, err := os.Lstat(origPath)
	require.NoError(t, err)

	storageLoc := storage.Location{
		ID:       loc.ID,
		Name:     loc.Name,
		RootPath: archiveDir,
		Tier:     loc.Tier,
	}
	scanDeps := pipeline.ScanDeps{DB: srv.db, Guard: srv.guard}
	res, err := pipeline.ProcessFile(ctx, scanDeps, storageLoc, indexer.Record{
		Path:    origPath,
		Size:    info.Size(),
		ModTime: info.ModTime(),
	})
	require.NoError(t, err)
	_, err = pipeline.Commit(ctx, srv.db, loc.ID, []pipeline.Result{*res}, 0)
	require.NoError(t, err)

	scannedNode, err := srv.db.Reader.GetLiveNodeByPath(ctx, origPath)
	require.NoError(t, err)
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.MarkNodeMissing(ctx, scannedNode.ID)
	}))
	require.NoError(t, os.Remove(origPath))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(payload))
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", "rebased_by_agent.jpg")
	req.Header.Set("X-Storage-Location-Id", fmt.Sprintf("%d", loc.ID))
	req.Header.Set("X-Apply-Naming-Template", "false")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var resp AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, scannedNode.NodeUuid, resp.NodeUUID)

	creator, err := srv.db.Reader.GetNodeCreator(ctx, resp.NodeUUID)
	require.NoError(t, err)
	assert.Equal(t, "test-device", creator)
}

func TestUpload_ConcurrentDestinationDoesNotOverwrite(t *testing.T) {
	t.Parallel()
	srv, loc, archiveDir := setupUploadTestArchive(t)

	targetPath := filepath.Join(archiveDir, "race.jpg")
	concurrentBytes := []byte("concurrent winner bytes")
	uploadBytes := []byte("new upload bytes")

	// Trigger concurrent creation of targetPath after staging begins (while Body is read).
	r := &racingReader{
		data: uploadBytes,
		onFirstRead: func() {
			_ = os.WriteFile(targetPath, concurrentBytes, 0o644)
		},
	}

	res, err := srv.processUploadedStream(context.Background(), UploadParams{
		Filename:            "race.jpg",
		Body:                r,
		StorageLocationID:   loc.ID,
		ApplyNamingTemplate: false,
	})
	require.NoError(t, err)
	assert.Equal(t, "race_1.jpg", res.FileName)

	gotWinner, err := os.ReadFile(targetPath)
	require.NoError(t, err)
	assert.Equal(t, concurrentBytes, gotWinner, "concurrent file at targetPath must not be overwritten")

	gotUpload, err := os.ReadFile(res.FilePath)
	require.NoError(t, err)
	assert.Equal(t, uploadBytes, gotUpload)
}

type racingReader struct {
	data        []byte
	offset      int
	onFirstRead func()
	triggered   bool
}

func (r *racingReader) Read(p []byte) (int, error) {
	if !r.triggered {
		r.triggered = true
		if r.onFirstRead != nil {
			r.onFirstRead()
		}
	}
	if r.offset >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.offset:])
	r.offset += n
	return n, nil
}

func TestUpload_StalePartFileDoesNotCollideFinalName(t *testing.T) {
	t.Parallel()
	srv, loc, archiveDir := setupUploadTestArchive(t)

	// Simulate a leftover .part file from a killed upload process.
	stalePart := filepath.Join(archiveDir, "IMG_1234.jpg.part")
	require.NoError(t, os.WriteFile(stalePart, []byte("truncated"), 0o644))

	res, err := srv.processUploadedStream(context.Background(), UploadParams{
		Filename:            "IMG_1234.jpg",
		Body:                bytes.NewReader([]byte("complete upload bytes")),
		StorageLocationID:   loc.ID,
		ApplyNamingTemplate: false,
	})
	require.NoError(t, err)
	assert.Equal(t, "IMG_1234.jpg", res.FileName, "stale .part file must not force a _1 suffix on a free target path")
}

func TestIsLinkUnsupportedErr(t *testing.T) {
	t.Parallel()
	assert.False(t, isLinkUnsupportedErr(nil))
	assert.False(t, isLinkUnsupportedErr(os.ErrExist))
	assert.False(t, isLinkUnsupportedErr(&storage.ErrReadOnlyTier{Path: "/ro/a", Location: "ro", Tier: "TIER3_MASTER_ARCHIVE"}))
	assert.False(t, isLinkUnsupportedErr(&storage.ErrUnknownLocation{Path: "/unknown/a"}))
	assert.False(t, isLinkUnsupportedErr(fmt.Errorf("wrapped: %w", &storage.ErrReadOnlyTier{Path: "/ro/a"})))

	for _, errno := range []syscall.Errno{syscall.ENOTSUP, syscall.ENOSYS, syscall.EPERM} {
		linkErr := &os.LinkError{Op: "link", Old: "/a", New: "/b", Err: errno}
		assert.True(t, isLinkUnsupportedErr(linkErr), "errno %v should trigger rename fallback", errno)
	}
}

func TestUpload_LongFilenameNearNameMaxSucceeds(t *testing.T) {
	t.Parallel()
	srv, loc, archiveDir := setupUploadTestArchive(t)

	longName := strings.Repeat("a", 246) + ".jpg" // 250 bytes (< 255 NAME_MAX, > 233)
	res, err := srv.processUploadedStream(context.Background(), UploadParams{
		Filename:            longName,
		Body:                bytes.NewReader([]byte("long filename payload")),
		StorageLocationID:   loc.ID,
		ApplyNamingTemplate: false,
	})
	require.NoError(t, err)
	assert.Equal(t, longName, res.FileName)
	_, statErr := os.Stat(filepath.Join(archiveDir, longName))
	assert.NoError(t, statErr)
}

func TestAgentUpload_ResolveNodeEdges_NoStemEdgeOrCycleWarning(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)
	// serverWithGuard builds a bare config, so defaulted-on settings are off here.
	// Setting it this way works because its static provider returns the same pointer.
	srv.cfg().Immich.AutoExport = true

	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, nil))
	srv.engine = graph.NewEngine(srv.db, log, graph.FilenameStemResolver{})

	tmpDir := t.TempDir()
	archiveDir := filepath.Join(tmpDir, "archive")
	exportsDir := filepath.Join(tmpDir, "exports")
	require.NoError(t, os.MkdirAll(archiveDir, 0o755))
	require.NoError(t, os.MkdirAll(exportsDir, 0o755))

	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		if _, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     "MasterArchive",
			RootPath: archiveDir,
			Tier:     "TIER3_MASTER_ARCHIVE",
			ReadOnly: 0,
			Prunable: 0,
		}); err != nil {
			return err
		}
		_, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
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

	data := []byte("JPEG image binary content for testing stem suppression")
	hasher := blake3.New()
	_, err = hasher.Write(data)
	require.NoError(t, err)
	expectedHash := hex.EncodeToString(hasher.Sum(nil))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data))
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", "IMG_2026.JPG")
	req.Header.Set("X-Camera-Model", "Pixel 9 Pro")
	req.Header.Set("X-Capture-Timestamp", "1787998200")
	req.Header.Set("X-Blake3-Hash", expectedHash)

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var resp AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))

	ctx := context.Background()
	archiveFile := filepath.Join(archiveDir, resp.RelativePath)
	exportFile := filepath.Join(exportsDir, "immich", resp.RelativePath)

	archiveNode, err := database.Reader.GetLiveNodeByPath(ctx, archiveFile)
	require.NoError(t, err)
	exportNode, err := database.Reader.GetLiveNodeByPath(ctx, exportFile)
	require.NoError(t, err)

	scanDeps := pipeline.ScanDeps{
		DB:     srv.db,
		Guard:  srv.guard,
		Prober: srv.prober,
		Engine: srv.engine,
		Log:    log,
	}
	pipeline.ResolveNodeEdges(ctx, scanDeps, archiveFile, nil)
	pipeline.ResolveNodeEdges(ctx, scanDeps, exportFile, nil)

	edges, err := database.Reader.ListEdgesForNodes(ctx, fmt.Sprintf("[%d,%d]", archiveNode.ID, exportNode.ID))
	require.NoError(t, err)
	require.Len(t, edges, 1, "expected exactly one edge between archive master and export copy, got %+v", edges)
	assert.Equal(t, archiveNode.ID, edges[0].SourceNodeID)
	assert.Equal(t, exportNode.ID, edges[0].TargetNodeID)
	assert.Equal(t, "FINAL_EXPORT", edges[0].RelationshipType)
	assert.Equal(t, "immich_export", edges[0].Resolver)
	assert.NotContains(t, logBuf.String(), "would close a cycle")
}
