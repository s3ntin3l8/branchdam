package pipeline

import (
	"context"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/decodebudget"
	"github.com/s3ntin3l8/branchdam/internal/probe/probetest"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

// budgetScan writes n rotated photos and returns what a scan of them needs.
func budgetScan(t *testing.T, n int) (ScanDeps, storage.Location) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i := range n {
		src := image.NewYCbCr(image.Rect(0, 0, 1200, 800+8*i), image.YCbCrSubsampleRatio420)
		for j := range src.Y {
			src.Y[j] = uint8(j * (i + 1))
		}
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("%d.jpg", i)), probetest.OrientedJPEG(t, src, 6), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	database := openTestDB(t)
	id := seedPipelineLocation(t, database, root)
	return scanTestDepsN(t, database, root, id, 4, 16),
		storage.Location{ID: id, Name: "test-export", RootPath: root, Tier: "TIER2_EXPORTS"}
}

// The hash pool has more workers than the budget has room for. Not parallel:
// the budget is process-wide.
func TestScanDecodesWithinTheBudget(t *testing.T) {
	// Room for one of these photos' perceptual hashes and a bit more.
	budget, restore := decodebudget.SetForTest(10 << 20)
	t.Cleanup(restore)
	deps, location := budgetScan(t, 8)
	jobID, err := RunScan(context.Background(), deps, location)
	if err != nil {
		t.Fatal(err)
	}
	if job := waitJobDone(t, deps.DB, jobID); job.State != "COMPLETED" || job.FilesFailed != 0 {
		t.Fatalf("job = %+v", job)
	}
	for i := range 8 {
		node, err := deps.DB.Reader.GetLiveNodeByPath(context.Background(), filepath.Join(location.RootPath, fmt.Sprintf("%d.jpg", i)))
		if err != nil || !node.Phash.Valid {
			t.Errorf("node %d has no phash: %v", i, err)
		}
	}
	got := budget.Stats()
	if got.Peak == 0 || got.Peak > got.Capacity || got.Used != 0 {
		t.Errorf("budget = %+v", got)
	}
}

// An ingest waiting for its share holds no database writer: other writes go
// through. Not parallel: the budget is process-wide.
func TestIngestWaitingForBudgetLeavesTheWriterFree(t *testing.T) {
	budget, restore := decodebudget.SetForTest(1)
	t.Cleanup(restore)
	held, err := budget.Acquire(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	deps, location := budgetScan(t, 2)
	jobID, err := RunScan(context.Background(), deps, location)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(testutil.Timeout(t, 30*time.Second))
	for budget.Stats().Waiting == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the scan never waited for the budget")
		}
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testutil.Timeout(t, 10*time.Second))
	defer cancel()
	if err := deps.DB.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "other", RootPath: "/other", Tier: "TIER2_EXPORTS"})
		return err
	}); err != nil {
		t.Fatalf("write while ingest waits: %v", err)
	}
	held.Release()
	if job := waitJobDone(t, deps.DB, jobID); job.State != "COMPLETED" || job.FilesFailed != 0 {
		t.Fatalf("job = %+v", job)
	}
}
