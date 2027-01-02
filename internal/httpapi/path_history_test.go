package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/users"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

func runRepathAndScanDamJSON(t *testing.T, srv *Server, loc *sqlcgen.StorageLocation, dir string, rawRef string, rewrites []config.PathRewrite) (movedNode sqlcgen.MediaNode, edges []sqlcgen.MediaEdge) {
	t.Helper()
	ctx := context.Background()
	srv.audit = auditPkg.NewService(srv.db, users.NewService(srv.db))

	// Seed the three clips on disk and scan them so they carry real size/mtime/fast_hash
	// (otherwise the post-repath scan sees a version collision and archives the moved row).
	for _, rel := range []string{"inbox/DJI_0001.MP4", "card1/DJI_0001.MP4", "card2/DJI_0001.MP4"} {
		abs := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o755))
		require.NoError(t, os.WriteFile(abs, []byte("bytes-"+rel), 0o644))
	}

	pool := workers.New[string](1, 64)
	poolCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	pool.Run(poolCtx)

	engine := graph.NewEngine(srv.db, nil, graph.NewProjectSidecarResolver(rewrites, srv.guard))
	deps := pipeline.ScanDeps{
		DB:             srv.db,
		Guard:          srv.guard,
		Prober:         probe.New(),
		Pool:           pool,
		Engine:         engine,
		FullHashPolicy: "never",
	}
	storageLoc := storage.Location{
		ID:       loc.ID,
		Name:     loc.Name,
		RootPath: dir,
		Tier:     loc.Tier,
		ReadOnly: loc.ReadOnly != 0,
	}
	runAndWait := func() {
		t.Helper()
		jobID, err := pipeline.RunScan(ctx, deps, storageLoc)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			job, jErr := srv.db.Reader.GetScanJob(ctx, jobID)
			return jErr == nil && (job.State == "COMPLETED" || job.State == "FAILED")
		}, 2*time.Minute, 10*time.Millisecond)
		job, err := srv.db.Reader.GetScanJob(ctx, jobID)
		require.NoError(t, err)
		require.Equal(t, "COMPLETED", job.State)
	}
	runAndWait()

	master, err := srv.db.Reader.GetLiveNodeByPath(ctx, filepath.Join(dir, "inbox", "DJI_0001.MP4"))
	require.NoError(t, err)
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.UpdateMediaNodePromotedColumns(ctx, sqlcgen.UpdateMediaNodePromotedColumnsParams{
			ID:             master.ID,
			CapturedAtUnix: sql.NullInt64{Int64: repathCaptured, Valid: true},
			CameraMake:     sql.NullString{String: "DJI", Valid: true},
			CameraModel:    sql.NullString{String: "Air 3", Valid: true},
		})
	}))

	// Only repath the inbox item.
	items := previewMoves(t, srv, loc.ID)
	var toApply []RepathApplyItemDTO
	for _, it := range items {
		if it.From == "inbox/DJI_0001.MP4" {
			toApply = append(toApply, it)
		}
	}
	require.Len(t, toApply, 1)
	st := applyAndWait(t, srv, loc.ID, toApply)
	require.Equal(t, 1, st.Moved)
	require.Empty(t, st.Error)

	movedNode, err = srv.db.Reader.GetMediaNodeByID(ctx, master.ID)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dir, repathTargetDir, "DJI_0001.MP4"), movedNode.FilePath)
	hist, err := srv.db.Reader.ListLiveNodesByPreviousPath(ctx, sqlcgen.ListLiveNodesByPreviousPathParams{
		FilePath: filepath.Join(dir, "inbox", "DJI_0001.MP4"),
		Limit:    10,
	})
	require.NoError(t, err)
	require.Len(t, hist, 1, "expected pre-repath path in node_path_history")
	assertPathHistory(t, srv.db, master.ID, db.PathOriginRepath, 1)

	// Write a .dam.json referencing rawRef and scan the location with ProjectSidecarResolver.
	damPath := filepath.Join(dir, "edit.dam.json")
	content := fmt.Sprintf(`{"version":"1.0","project_name":"Test","media_references":[{"raw_path":%q,"role":"media"}]}`, rawRef)
	require.NoError(t, os.WriteFile(damPath, []byte(content), 0o600))

	runAndWait()

	damNode, err := srv.db.Reader.GetLiveNodeByPath(ctx, damPath)
	require.NoError(t, err)
	edges, err = srv.db.Reader.ListEdgesByTarget(ctx, damNode.ID)
	require.NoError(t, err)
	return movedNode, edges
}

func TestRepathApply_ProjectFileMatchesPreRepathPath(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupUploadTestArchive(t)
	preRepath := filepath.Join(dir, "inbox", "DJI_0001.MP4")

	movedNode, edges := runRepathAndScanDamJSON(t, srv, loc, dir, preRepath, nil)
	require.Len(t, edges, 1)
	assert.Equal(t, movedNode.ID, edges[0].SourceNodeID)
	assert.Equal(t, "PROJECT_SIDECAR", edges[0].RelationshipType)
}

func TestRepathApply_ProjectFileMatchesPreRepathPathViaRewrites(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupUploadTestArchive(t)
	rawScratch := `D:\scratch\inbox\DJI_0001.MP4`
	rewrites := []config.PathRewrite{
		{From: `D:\scratch\`, To: strings.TrimSuffix(dir, "/") + "/"},
	}

	movedNode, edges := runRepathAndScanDamJSON(t, srv, loc, dir, rawScratch, rewrites)
	require.Len(t, edges, 1)
	assert.Equal(t, movedNode.ID, edges[0].SourceNodeID)
	assert.Equal(t, "PROJECT_SIDECAR", edges[0].RelationshipType)
}

func TestAgentRebase_RecordsPathHistoryAndNoOpSkips(t *testing.T) {
	t.Parallel()
	srv, database, _, staging, exports, _ := serverWithGuard(t)
	ctx := context.Background()

	nodeUUID := "018f0000-0000-7000-8000-000000000901"
	origPath := filepath.Join(staging, "clip.mov")
	targetPath := filepath.Join(exports, "clip.mov")
	var nodeID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          nodeUUID,
			StorageLocationID: 1,
			FilePath:          origPath,
			FileName:          "clip.mov",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		if err != nil {
			return err
		}
		nodeID = n.ID
		return q.SetNodeCreator(ctx, sqlcgen.SetNodeCreatorParams{NodeUuid: nodeUUID, AgentID: "test-device"})
	}))

	// No-op rebase to the same path must not write a history row.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
		"nodeUuid":   nodeUUID,
		"targetPath": origPath,
	}))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	prev, err := database.Reader.ListLiveNodesByPreviousPath(ctx, sqlcgen.ListLiveNodesByPreviousPathParams{
		FilePath: origPath, Limit: 10,
	})
	require.NoError(t, err)
	assert.Empty(t, prev)

	// Rebase to a new path must record origPath in node_path_history.
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
		"nodeUuid":   nodeUUID,
		"targetPath": targetPath,
	}))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-API-Key", routeTestAgentKey)
	rr2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr2, req2)
	require.Equal(t, http.StatusOK, rr2.Code, rr2.Body.String())

	prev, err = database.Reader.ListLiveNodesByPreviousPath(ctx, sqlcgen.ListLiveNodesByPreviousPathParams{
		FilePath: origPath, Limit: 10,
	})
	require.NoError(t, err)
	require.Len(t, prev, 1)
	assert.Equal(t, nodeID, prev[0].ID)
	assertPathHistory(t, database, nodeID, db.PathOriginAgent, 0)
}
