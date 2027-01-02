package pipeline

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func TestReverseLineageRescanOnMasterIngest(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	deps.Engine = graph.NewEngine(database, nil, graph.FilenameStemResolver{})
	loc := storage.Location{ID: locationID, Name: "reverse-lineage-test", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS"}

	// Step 1: Ingest export child file first: DSC_1000.jpg
	childPath := filepath.Join(resolvedRoot, "DSC_1000.jpg")
	writeFile(t, childPath, "fake jpeg export content")

	jobID1, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan child: %v", err)
	}
	waitJobDone(t, database, jobID1)

	childNode, err := database.Reader.GetLiveNodeByPath(ctx, childPath)
	if err != nil {
		t.Fatalf("child node not found: %v", err)
	}
	if childNode.GraphStatus != "UNLINKED" {
		t.Fatalf("childNode graph_status = %q, want UNLINKED", childNode.GraphStatus)
	}

	// Step 2: Now ingest master camera raw parent: DSC_1000.nef
	parentPath := filepath.Join(resolvedRoot, "DSC_1000.nef")
	writeFile(t, parentPath, "fake raw master content")

	jobID2, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan parent: %v", err)
	}
	waitJobDone(t, database, jobID2)

	parentNode, err := database.Reader.GetLiveNodeByPath(ctx, parentPath)
	if err != nil {
		t.Fatalf("parent node not found: %v", err)
	}

	// Step 3: Verify the lineage edge was created pointing to childNode with parentNode as source!
	edges, err := database.Reader.ListEdgesByTarget(ctx, childNode.ID)
	if err != nil {
		t.Fatalf("ListEdgesByTarget: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("edges count = %d, want 1 edge pointing to child", len(edges))
	}
	if edges[0].SourceNodeID != parentNode.ID {
		t.Errorf("edge source = %d, want parent node ID %d", edges[0].SourceNodeID, parentNode.ID)
	}
	if edges[0].RelationshipType != "FINAL_EXPORT" {
		t.Errorf("relationship = %q, want FINAL_EXPORT", edges[0].RelationshipType)
	}
}

type countingResolver struct {
	mu    sync.Mutex
	calls map[int64]int
}

func (r *countingResolver) Name() string { return "counting" }
func (r *countingResolver) Tier() int    { return 3 }
func (r *countingResolver) Resolve(_ context.Context, child graph.Node, _ graph.Lookup) ([]graph.Candidate, error) {
	r.mu.Lock()
	r.calls[child.ID]++
	r.mu.Unlock()
	return nil, nil
}

// The reverse-lineage pass used to re-resolve every UNLINKED stem sibling once
// per batch member (S files => S resolutions each). Each sibling must now be
// revisited at most once per batch: its own resolution plus one revisit.
func TestReverseLineageRevisitsEachSiblingOncePerBatch(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	counter := &countingResolver{calls: map[int64]int{}}
	deps.Engine = graph.NewEngine(database, nil, counter)
	var buf []Result
	for i, name := range []string{"grp.jpg", "grp.png", "grp.tif", "grp.heic", "grp.webp"} {
		buf = append(buf, Result{
			Path: filepath.Join(resolvedRoot, name), FileName: name, FileExt: filepath.Ext(name)[1:],
			Size: 5, ModTime: time.Now(), FastHash: fmt.Sprintf("%016x", i+1),
		})
	}
	if _, err := Commit(ctx, database, locationID, buf, 0); err != nil {
		t.Fatal(err)
	}
	resolveEdgesForBatch(ctx, deps, buf, slog.New(slog.DiscardHandler))

	counter.mu.Lock()
	defer counter.mu.Unlock()
	if len(counter.calls) != 5 {
		t.Fatalf("resolved %d distinct nodes, want 5: %v", len(counter.calls), counter.calls)
	}
	for id, n := range counter.calls {
		if n > 2 {
			t.Errorf("node %d resolved %d times, want <= 2 (own pass + one revisit)", id, n)
		}
	}
}

func TestManifestScannedBeforeMasterLinkedAcrossPasses(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("eval symlinks root: %v", err)
	}

	exportsDir := filepath.Join(resolvedRoot, "exports")
	archiveDir := filepath.Join(resolvedRoot, "archive")
	if err := os.MkdirAll(exportsDir, 0755); err != nil {
		t.Fatalf("mkdir exports: %v", err)
	}
	if err := os.MkdirAll(archiveDir, 0755); err != nil {
		t.Fatalf("mkdir archive: %v", err)
	}

	damJSONPath := filepath.Join(exportsDir, "edit.dam.json")
	masterPath := filepath.Join(archiveDir, "A001_C001.mov")
	writeFile(t, damJSONPath, `{"version":"1.0","project_name":"LateMaster","media_references":[{"raw_path":"D:\\scratch\\A001_C001.mov","role":"media"}]}`)
	writeFile(t, masterPath, "master video bytes")

	database := openTestDB(t)
	ctx := context.Background()

	var exportsLocID, archiveLocID int64
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		exp, err := q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name:     "exports",
			Tier:     "TIER2_EXPORTS",
			RootPath: exportsDir,
			ReadOnly: 0,
		})
		if err != nil {
			return err
		}
		exportsLocID = exp.ID
		arc, err := q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name:     "archive",
			Tier:     "TIER3_MASTER_ARCHIVE",
			RootPath: archiveDir,
			ReadOnly: 1,
		})
		if err != nil {
			return err
		}
		archiveLocID = arc.ID
		return nil
	}); err != nil {
		t.Fatalf("seed locations: %v", err)
	}

	guard := storage.NewGuard([]storage.Location{
		{ID: exportsLocID, Name: "exports", RootPath: exportsDir, Tier: "TIER2_EXPORTS"},
		{ID: archiveLocID, Name: "archive", RootPath: archiveDir, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true},
	})
	engine := graph.NewEngine(database, nil, graph.NewProjectSidecarResolver(nil, guard))

	// Pass 1: scan exports containing the manifest before its master exists.
	deps1 := scanTestDeps(t, database, exportsDir, exportsLocID)
	deps1.Engine = engine
	job1, err := RunScan(ctx, deps1, storage.Location{
		ID: exportsLocID, Name: "exports", RootPath: exportsDir, Tier: "TIER2_EXPORTS",
	})
	if err != nil {
		t.Fatalf("RunScan pass 1: %v", err)
	}
	if job := waitJobDone(t, database, job1); job.State != "COMPLETED" {
		t.Fatalf("pass 1 state = %q (last_error=%v)", job.State, job.LastError)
	}

	manifest1 := mustGetLiveNode(t, database, damJSONPath)
	if manifest1.GraphStatus != "UNLINKED" {
		t.Fatalf("after pass 1 manifest.GraphStatus = %q, want UNLINKED", manifest1.GraphStatus)
	}

	// Pass 2: scan archive containing the referenced master.
	deps2 := scanTestDeps(t, database, archiveDir, archiveLocID)
	deps2.Engine = engine
	job2, err := RunScan(ctx, deps2, storage.Location{
		ID: archiveLocID, Name: "archive", RootPath: archiveDir, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true,
	})
	if err != nil {
		t.Fatalf("RunScan pass 2: %v", err)
	}
	if job := waitJobDone(t, database, job2); job.State != "COMPLETED" {
		t.Fatalf("pass 2 state = %q (last_error=%v)", job.State, job.LastError)
	}

	manifest2 := mustGetLiveNode(t, database, damJSONPath)
	if manifest2.GraphStatus != "LINKED" {
		t.Fatalf("after pass 2 manifest.GraphStatus = %q, want LINKED", manifest2.GraphStatus)
	}
	master := mustGetLiveNode(t, database, masterPath)
	edges, err := database.Reader.ListEdgesByTarget(ctx, manifest2.ID)
	if err != nil {
		t.Fatalf("ListEdgesByTarget: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("edges count = %d, want 1", len(edges))
	}
	if edges[0].SourceNodeID != master.ID || edges[0].RelationshipType != "PROJECT_SIDECAR" || edges[0].ReviewState != "AUTO_ACCEPTED" {
		t.Fatalf("unexpected edge: %+v", edges[0])
	}
}

func TestResolveNodeEdges_AutoInheritParentOnlyNoErrorLog(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	rawPath := filepath.Join(root, "IMG_0001.ARW")
	jpgPath := filepath.Join(root, "IMG_0001.jpg")
	writeFile(t, rawPath, "raw master bytes")
	writeFile(t, jpgPath, "jpg child bytes")

	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, root)

	// Seed the child export first, then the root master, with matching
	// camera/timestamp so FilenameStemResolver produces an AUTO_ACCEPTED
	// FINAL_EXPORT edge where the root master is only the SourceNodeID (parent)
	// and has no parent of its own.
	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	deps := scanTestDeps(t, database, root, locationID)
	deps.Engine = graph.NewEngine(database, log, graph.FilenameStemResolver{})
	deps.AutoInheritMetadata = true
	deps.Log = log

	loc := storage.Location{ID: locationID, Name: "test", RootPath: root, Tier: "TIER2_EXPORTS"}
	capturedAt := time.Unix(1700000000, 0).UTC()
	for _, p := range []string{jpgPath, rawPath} {
		info, err := os.Lstat(p)
		if err != nil {
			t.Fatalf("lstat %s: %v", p, err)
		}
		res, err := ProcessFile(ctx, deps, loc, indexer.Record{Path: p, Size: info.Size(), ModTime: info.ModTime()})
		if err != nil {
			t.Fatalf("ProcessFile %s: %v", p, err)
		}
		res.CameraModel = "TestCam"
		// Five seconds apart: not one in-camera shot (CAMERA_PAIR edges are
		// not inheritance edges), so the stem edge stays a FINAL_EXPORT.
		at := capturedAt
		if p == jpgPath {
			at = capturedAt.Add(5 * time.Second)
		}
		res.CapturedAt = &at
		if _, err := Commit(ctx, database, locationID, []Result{*res}, 0); err != nil {
			t.Fatalf("Commit %s: %v", p, err)
		}
	}

	ResolveNodeEdges(ctx, deps, rawPath, nil)

	logs := logBuf.String()
	if strings.Contains(logs, "level=ERROR") {
		t.Fatalf("expected no ERROR logs for root master auto-inherit skip, got:\n%s", logs)
	}
	if !strings.Contains(logs, "pipeline: auto-inherit metadata skipped") {
		t.Errorf("expected debug log for expected auto-inherit skip, got:\n%s", logs)
	}
}

// TestResolveStemChangedNodes: a node stored with the stem from before an
// editor suffix was recognised is corrected by the startup backfill, and
// resolving it again links it to its source.
func TestResolveStemChangedNodes(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, "/archive")
	insert := func(i int, name, stem, ext string) {
		t.Helper()
		if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
			_, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("00000000-0000-7000-8000-%012d", i), StorageLocationID: locationID,
				FileName: name, FilePath: "/archive/" + name, FilenameStem: sql.NullString{String: stem, Valid: true},
				FileExt: ext, IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			return err
		}); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
	}
	insert(1, "X_0008_D.JPG", "x_0008_d", "JPG")
	insert(2, "X_0008_D_PANORAMA.tiff", "x_0008_d_panorama", "tiff")
	insert(3, "unrelated.jpg", "unrelated", "jpg")

	ids, err := database.BackfillFilenameStemsChanged(ctx)
	if err != nil || len(ids) != 1 {
		t.Fatalf("backfill = %v, %v, want exactly the panorama", ids, err)
	}
	pano, err := database.Reader.GetLiveNodeByPath(ctx, "/archive/X_0008_D_PANORAMA.tiff")
	if err != nil || pano.ID != ids[0] || pano.FilenameStem.String != "x_0008_d" {
		t.Fatalf("panorama = %+v, %v, want stem x_0008_d and id %v", pano, err, ids)
	}
	if edges, err := database.Reader.ListEdgesByMultipleTargets(ctx, fmt.Sprintf("[%d]", pano.ID)); err != nil || len(edges) != 0 {
		t.Fatalf("edges before re-resolve = %v, %v, want none", edges, err)
	}

	deps := ScanDeps{DB: database, Engine: graph.NewEngine(database, nil, graph.FilenameStemResolver{})}
	if n := ResolveStemChangedNodes(ctx, deps, ids); n != 1 {
		t.Fatalf("ResolveStemChangedNodes created %d edges, want 1", n)
	}
	jpg, err := database.Reader.GetLiveNodeByPath(ctx, "/archive/X_0008_D.JPG")
	if err != nil {
		t.Fatal(err)
	}
	edges, err := database.Reader.ListEdgesByMultipleTargets(ctx, fmt.Sprintf("[%d]", pano.ID))
	if err != nil || len(edges) != 1 {
		t.Fatalf("edges after re-resolve = %v, %v, want one", edges, err)
	}
	if e := edges[0]; e.SourceNodeID != jpg.ID || e.TargetNodeID != pano.ID || e.RelationshipType != "DERIVED_FROM" {
		t.Errorf("edge = %+v, want DERIVED_FROM %d -> %d", e, jpg.ID, pano.ID)
	}
}
