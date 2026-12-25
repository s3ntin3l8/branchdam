package pipeline

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// scannedLocation indexes two files with a clean RunScan and returns their
// paths, both ACTIVE and last seen before the current second.
func scannedLocation(t *testing.T) (ScanDeps, storage.Location, []string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	paths := []string{filepath.Join(root, "a.txt"), filepath.Join(root, "b.txt")}
	writeFile(t, paths[0], "alpha content")
	writeFile(t, paths[1], "bravo content")

	database := openTestDB(t)
	locationID := seedPipelineLocation(t, database, root)
	deps := scanTestDeps(t, database, root, locationID)
	location := storage.Location{ID: locationID, Name: "test-export", RootPath: root, Tier: "TIER2_EXPORTS"}

	jobID, err := RunScan(context.Background(), deps, location)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("first pass state = %q (last_error=%v)", job.State, job.LastError)
	}
	waitForNextSecond(t)
	return deps, location, paths
}

func requireLifecycle(t *testing.T, deps ScanDeps, paths []string, want string) {
	t.Helper()
	for _, p := range paths {
		if got := mustGetLiveNode(t, deps.DB, p); got.LifecycleState != want {
			t.Errorf("%s lifecycle_state = %q, want %q", filepath.Base(p), got.LifecycleState, want)
		}
	}
}

func TestSweepMissingHonoursWalkVerdict(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	deps, location, paths := scannedLocation(t)
	// The first scan may stamp the files in different seconds. Force that case,
	// with paths[0] the earlier one, so a cutoff taken from it alone fails.
	if _, err := deps.DB.ExecInTx(ctx, "UPDATE media_nodes SET last_seen_at = ? WHERE id = ?",
		mustGetLiveNode(t, deps.DB, paths[1]).LastSeenAt-1, mustGetLiveNode(t, deps.DB, paths[0]).ID); err != nil {
		t.Fatalf("backdate %s: %v", filepath.Base(paths[0]), err)
	}
	// A later pass that saw one unrelated file: both nodes are sweepable, so cut
	// off after the latest one.
	var lastSeen int64
	for _, p := range paths {
		lastSeen = max(lastSeen, mustGetLiveNode(t, deps.DB, p).LastSeenAt)
	}
	seen := seenFiles{startedAt: lastSeen + 1, count: 1}

	sweepMissing(ctx, deps, location, seen, newUncertainPaths(), false)
	requireLifecycle(t, deps, paths, "ACTIVE")

	// The same inputs with a clean verdict do sweep, so the check above is not
	// vacuous.
	sweepMissing(ctx, deps, location, seen, newUncertainPaths(), true)
	requireLifecycle(t, deps, paths, "MISSING")
}

// A walk that fails after seeing some files must not sweep the ones it never
// reached.
func TestRunScanWalkErrorLeavesActiveNodesActive(t *testing.T) {
	t.Parallel()
	deps, location, paths := scannedLocation(t)
	deps.WalkFn = func(ctx context.Context, root string, onFile func(indexer.Record) error, onSkip func(string, bool, error)) error {
		if err := indexer.Walk(ctx, root, func(rec indexer.Record) error {
			if rec.Path != paths[0] {
				return nil
			}
			return onFile(rec)
		}, onSkip); err != nil {
			return err
		}
		return errors.New("simulated mid-walk failure")
	}

	jobID, err := RunScan(context.Background(), deps, location)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	job := waitJobDone(t, deps.DB, jobID)
	if job.State != "FAILED" || job.FilesSeen != 1 {
		t.Fatalf("job = %+v, want FAILED with one file seen", job)
	}
	requireLifecycle(t, deps, paths, "ACTIVE")
}
