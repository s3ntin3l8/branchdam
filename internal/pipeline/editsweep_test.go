package pipeline

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// A pass over a tree a full scan has indexed reads no file, byte-identical
// copies (which have no node of their own) included.
func TestEditSweepReadsNoUnchangedFile(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "a.jpg"), "same")
	writeFile(t, filepath.Join(dir, "b.jpg"), "same")
	writeFile(t, filepath.Join(dir, "a.xmp"), "sidecar")
	locationID := seedPipelineLocation(t, database, dir)
	deps := scanTestDeps(t, database, dir, locationID)
	deps.FullHashPolicy = "always"
	loc := storage.Location{ID: locationID, Name: "edit-sweep", RootPath: dir, Tier: "TIER2_EXPORTS"}
	jobID, err := RunScan(context.Background(), deps, loc)
	if err != nil {
		t.Fatal(err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("scan state = %q", job.State)
	}

	var reads atomic.Int32
	deps.hashFn = func(ctx context.Context, d ScanDeps, l storage.Location, rec indexer.Record) (*Result, error) {
		reads.Add(1)
		return hashFile(ctx, d, l, rec, false)
	}
	sweeper := NewEditSweeper(deps, loc)
	sweeper.Pass(context.Background())
	sweeper.Pass(context.Background())
	if n := reads.Load(); n != 0 {
		t.Errorf("reads = %d, want 0", n)
	}

	writeFile(t, filepath.Join(dir, "c.jpg"), "new")
	for range 3 {
		sweeper.Pass(context.Background())
	}
	if n := reads.Load(); n != 1 {
		t.Errorf("reads after one new file = %d, want 1", n)
	}
}
