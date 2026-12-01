package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
	srv, _, archiveDir := setupUploadTestArchive(t)

	handlerDone := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(handlerDone)
		srv.Handler().ServeHTTP(w, r)
	}))
	defer ts.Close()

	addr := strings.TrimPrefix(ts.URL, "http://")
	conn, err := net.Dial("tcp", addr)
	require.NoError(t, err)

	// Advertise 10,000 bytes, send only 256, then close the socket mid-body.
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
