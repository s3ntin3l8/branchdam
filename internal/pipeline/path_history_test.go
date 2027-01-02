package pipeline

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func TestScan_MoveDetectionRecordsHistoryAndLinksFCPXML(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	origPath := filepath.Join(resolvedRoot, "inbox", "C0001.MP4")
	movedPath := filepath.Join(resolvedRoot, "2025", "C0001.MP4")
	writeFile(t, origPath, "unique camera clip bytes for move detection")

	// Also add two other live nodes sharing C0001.MP4 so basename fallback is ambiguous.
	writeFile(t, filepath.Join(resolvedRoot, "card1", "C0001.MP4"), "other clip one")
	writeFile(t, filepath.Join(resolvedRoot, "card2", "C0001.MP4"), "other clip two")

	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	loc := storage.Location{ID: locationID, Name: "test-archive", RootPath: resolvedRoot, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: false}

	// Pass 1: index original file.
	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan pass 1: %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("pass 1 state = %q", job.State)
	}
	origNode, err := database.Reader.GetLiveNodeByPath(ctx, origPath)
	if err != nil {
		t.Fatalf("GetLiveNodeByPath orig: %v", err)
	}

	// Remove original so pass 2 marks it MISSING.
	if err := os.Remove(origPath); err != nil {
		t.Fatalf("remove orig: %v", err)
	}
	waitForNextSecond(t)
	jobID2, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan pass 2: %v", err)
	}
	if job := waitJobDone(t, database, jobID2); job.State != "COMPLETED" {
		t.Fatalf("pass 2 state = %q", job.State)
	}

	// Put the same content at the new path; pass 3 detects the move and rebases.
	writeFile(t, movedPath, "unique camera clip bytes for move detection")
	waitForNextSecond(t)
	jobID3, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan pass 3: %v", err)
	}
	if job := waitJobDone(t, database, jobID3); job.State != "COMPLETED" {
		t.Fatalf("pass 3 state = %q", job.State)
	}

	movedNode, err := database.Reader.GetMediaNodeByID(ctx, origNode.ID)
	if err != nil {
		t.Fatalf("GetMediaNodeByID moved: %v", err)
	}
	if movedNode.FilePath != movedPath {
		t.Fatalf("moved node path = %q, want %q", movedNode.FilePath, movedPath)
	}

	// Write an .fcpxml referencing the old path.
	fcpxmlPath := filepath.Join(resolvedRoot, "project.fcpxml")
	fcpxml := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<fcpxml version="1.9">
  <resources>
    <asset id="r1" name="C0001.MP4" src="file://%s"/>
  </resources>
</fcpxml>`, origPath)
	writeFile(t, fcpxmlPath, fcpxml)

	resolver := graph.NewProjectSidecarResolver(nil, storage.NewGuard([]storage.Location{{ID: locationID, Name: "test", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS"}}))
	candidates, err := resolver.Resolve(ctx, graph.Node{
		ID:       origNode.ID + 1000,
		FilePath: fcpxmlPath,
		FileName: "project.fcpxml",
		FileExt:  "fcpxml",
	}, graph.NewLookup(database.Reader))
	if err != nil {
		t.Fatalf("Resolve fcpxml: %v", err)
	}
	if len(candidates) != 1 {
		t.Fatalf("got %d candidates, want 1: %+v", len(candidates), candidates)
	}
	if candidates[0].ParentID != origNode.ID {
		t.Errorf("ParentID = %d, want moved node %d", candidates[0].ParentID, origNode.ID)
	}
	if candidates[0].Rel != "PROJECT_SIDECAR" {
		t.Errorf("Rel = %q, want PROJECT_SIDECAR", candidates[0].Rel)
	}
}
