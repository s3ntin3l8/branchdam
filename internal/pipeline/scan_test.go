package pipeline

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

// TestRunScanEndToEnd exercises the full pipeline against real files on
// disk: indexer.Walk finds them, storage.Guard gates the reads, a
// workers.Pool hashes them concurrently, and drainAndCommit writes the
// resulting nodes -- proving the pieces built across PR 2 through PR 6
// actually compose, not just that each passes in isolation.
func TestRunScanEndToEnd(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.txt"), "alpha content")
	writeFile(t, filepath.Join(root, "sub", "b.txt"), "bravo content")
	writeFile(t, filepath.Join(root, "sub", "c.txt"), "charlie content")

	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	database := openTestDB(t)
	ctx := context.Background()

	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	location := storage.Location{ID: locationID, Name: "test-export", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	if jobID == 0 {
		t.Fatal("RunScan returned job id 0")
	}

	job := waitJobDone(t, database, jobID)
	if job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q, want COMPLETED (last_error=%v)", job.State, job.LastError)
	}
	if job.FilesSeen != 3 {
		t.Errorf("FilesSeen = %d, want 3", job.FilesSeen)
	}
	if job.FilesHashed != 3 {
		t.Errorf("FilesHashed = %d, want 3", job.FilesHashed)
	}
	if job.FilesFailed != 0 {
		t.Errorf("FilesFailed = %d, want 0", job.FilesFailed)
	}

	for _, name := range []string{"a.txt", filepath.Join("sub", "b.txt"), filepath.Join("sub", "c.txt")} {
		path := filepath.Join(resolvedRoot, name)
		node, err := database.Reader.GetLiveNodeByPath(ctx, path)
		if err != nil {
			t.Errorf("node for %s not found: %v", name, err)
			continue
		}
		if node.FastHash == nil || len(*node.FastHash) != 16 {
			t.Errorf("node for %s has fast_hash = %v, want a 16-char hash", name, node.FastHash)
		}
		if node.IndexingStatus != "INDEXED_SHALLOW" {
			t.Errorf("node for %s indexing_status = %q, want INDEXED_SHALLOW (FullHashPolicy=never)", name, node.IndexingStatus)
		}
	}
}

func TestScanRecordsAndReusesDuplicateCopy(t *testing.T) {
	clock.Freeze(time.Unix(1000, 0))
	t.Cleanup(clock.Unfreeze)
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	originalPath := filepath.Join(root, "a-original.jpg")
	copyPath := filepath.Join(root, "b-copy.jpg")
	writeFile(t, originalPath, "identical media")
	writeFile(t, copyPath, "identical media")

	database := openTestDB(t)
	locationID := seedPipelineLocation(t, database, root)
	location := storage.Location{ID: locationID, RootPath: root, Tier: "TIER2_EXPORTS"}
	deps := scanTestDepsN(t, database, root, locationID, 1, 16)
	deps.FullHashPolicy = "always"
	var copyHashes atomic.Int32
	deps.fullHash = func(r io.Reader) (string, error) {
		if r.(*os.File).Name() == copyPath {
			copyHashes.Add(1)
		}
		return hashing.FullHash(r)
	}

	run := func(deps ScanDeps, start func(context.Context, ScanDeps, storage.Location) (int64, error)) sqlcgen.ScanJob {
		t.Helper()
		id, err := start(ctx, deps, location)
		if err != nil {
			t.Fatal(err)
		}
		return waitJobDone(t, database, id)
	}
	presentCopies := func() []sqlcgen.DuplicateCopy {
		t.Helper()
		copies, err := database.Reader.ListPresentDuplicateCopiesForLocation(ctx, locationID)
		if err != nil {
			t.Fatal(err)
		}
		return copies
	}
	assertDuplicateJob := func(job sqlcgen.ScanJob) {
		t.Helper()
		if job.State != "COMPLETED" || job.FilesSeen != 2 || job.FilesDuplicate != 1 || job.FilesFailed != 0 {
			t.Fatalf("scan job = %+v, want completed with two files seen, one duplicate and no failures", job)
		}
	}

	first := run(deps, RunScan)
	assertDuplicateJob(first)
	if first.FilesHashed != 1 || copyHashes.Load() != 1 {
		t.Fatalf("scan counters = %+v, copy full-hash calls = %d", first, copyHashes.Load())
	}
	node, err := database.Reader.GetLiveNodeByPath(ctx, originalPath)
	if err != nil || node.FullHash == nil {
		t.Fatalf("holder: %+v, %v", node, err)
	}
	if _, err := database.Reader.GetLiveNodeByPath(ctx, copyPath); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("duplicate unexpectedly has a node, err = %v", err)
	}
	copies := presentCopies()
	if len(copies) != 1 || copies[0].FilePath != copyPath || copies[0].HolderNodeID != node.ID || copies[0].FullHash != *node.FullHash {
		t.Fatalf("duplicate copies = %+v, want the copy at %s held by node %d", copies, copyPath, node.ID)
	}
	copyID := copies[0].ID
	if _, err := database.ExecInTx(ctx, "UPDATE duplicate_copies SET last_seen_unix = 1 WHERE id = ?", copyID); err != nil {
		t.Fatal(err)
	}
	staleSweep := duplicateSweep{copyPath: copies[0]}
	assertDuplicateJob(run(deps, RunScan))
	if marked, err := staleSweep.markMissing(ctx, database); err != nil || marked != 0 {
		t.Fatalf("older walk must not mark a freshly seen copy missing: marked %d, err = %v", marked, err)
	}
	assertDuplicateJob(run(deps, RunSweep))
	if copyHashes.Load() != 1 {
		t.Fatalf("copy was hashed again, full-hash calls = %d", copyHashes.Load())
	}
	if copies := presentCopies(); len(copies) != 1 || copies[0].LastSeenUnix <= 1 {
		t.Fatalf("last_seen_unix was not refreshed: %+v", copies)
	}

	if err := os.Remove(copyPath); err != nil {
		t.Fatal(err)
	}
	failedDeps := deps
	failedDeps.WalkFn = func(context.Context, string, func(indexer.Record) error) error {
		return errors.New("walk failed")
	}
	if job := run(failedDeps, RunSweep); job.State != "FAILED" || len(presentCopies()) != 1 {
		t.Fatalf("failed sweep should preserve copy: job = %+v, copies = %+v", job, presentCopies())
	}
	if job := run(deps, RunSweep); job.State != "COMPLETED" || job.FilesDuplicate != 0 || len(presentCopies()) != 0 {
		t.Fatalf("clean sweep should mark removed copy missing: job = %+v, copies = %+v", job, presentCopies())
	}

	writeFile(t, copyPath, "identical media")
	assertDuplicateJob(run(deps, RunSweep))
	if copies := presentCopies(); len(copies) != 1 || copies[0].ID != copyID || copyHashes.Load() != 2 {
		t.Fatalf("returning copy should be hashed and revive its old row: copies = %+v, hashes = %d", copies, copyHashes.Load())
	}

	writeFile(t, copyPath, "different contents")
	if job := run(deps, RunSweep); job.State != "COMPLETED" || job.FilesDuplicate != 0 || len(presentCopies()) != 0 {
		t.Fatalf("replaced copy should no longer count: job = %+v, copies = %+v", job, presentCopies())
	}
	if replacement, err := database.Reader.GetLiveNodeByPath(ctx, copyPath); err != nil || replacement.ID == node.ID {
		t.Fatalf("replacement should be indexed at its own path: %+v, %v", replacement, err)
	}
}

func TestScanReusesDuplicateCopyAtAnExistingShallowNode(t *testing.T) {
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	originalPath, copyPath := filepath.Join(root, "a.jpg"), filepath.Join(root, "b.jpg")
	writeFile(t, originalPath, "identical media")
	writeFile(t, copyPath, "identical media")

	database := openTestDB(t)
	locationID := seedPipelineLocation(t, database, root)
	location := storage.Location{ID: locationID, RootPath: root, Tier: "TIER2_EXPORTS"}
	deps := scanTestDepsN(t, database, root, locationID, 1, 16)
	var copyHashes atomic.Int32
	deps.fullHash = func(r io.Reader) (string, error) {
		if r.(*os.File).Name() == copyPath {
			copyHashes.Add(1)
		}
		return hashing.FullHash(r)
	}
	run := func(wantDuplicates int64) {
		t.Helper()
		id, err := RunScan(ctx, deps, location)
		if err != nil {
			t.Fatal(err)
		}
		job := waitJobDone(t, database, id)
		if job.State != "COMPLETED" || job.FilesDuplicate != wantDuplicates || job.FilesFailed != 0 {
			t.Fatalf("scan job = %+v, want %d duplicates and no failures", job, wantDuplicates)
		}
	}

	run(0) // Both files begin as shallow nodes.
	deps.FullHashPolicy = "tier3_and_collision"
	run(1) // The collision verifies the copy and leaves its existing node shallow.
	if node, err := database.Reader.GetLiveNodeByPath(ctx, copyPath); err != nil || node.FullHash != nil {
		t.Fatalf("copy's existing node should remain shallow: %+v, %v", node, err)
	}
	run(1)
	if copyHashes.Load() != 1 {
		t.Fatalf("the shallow node's copy was hashed %d times, want one", copyHashes.Load())
	}
}

// TestRunScanRejectsDuplicateRunningFullScan backs #163: a second RunScan
// call against a location that already has a RUNNING FULL_SCAN job must be
// rejected outright, not silently create a second job that starves on
// workers.Pool.Submit's per-path dedup.
func TestRunScanRejectsDuplicateRunningFullScan(t *testing.T) {
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	location := storage.Location{ID: locationID, Name: "test-export", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	var runningJob sqlcgen.ScanJob
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		j, err := q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{
			StorageLocationID: sql.NullInt64{Int64: locationID, Valid: true},
			Kind:              "FULL_SCAN",
		})
		runningJob = j
		return err
	})
	if err != nil {
		t.Fatalf("seed running scan job: %v", err)
	}

	if _, err := RunScan(ctx, deps, location); !errors.Is(err, ErrScanAlreadyRunning) {
		t.Fatalf("RunScan while a FULL_SCAN is RUNNING: err = %v, want ErrScanAlreadyRunning", err)
	}

	jobs, err := database.Reader.ListScanJobsFiltered(ctx, sqlcgen.ListScanJobsFilteredParams{
		Limit: 10,
	})
	if err != nil {
		t.Fatalf("ListScanJobsFiltered: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("scan_jobs row count = %d, want 1 (no second job created)", len(jobs))
	}

	// Terminalize the seeded job -- a following RunScan must now succeed.
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.CompleteScanJob(ctx, runningJob.ID)
	}); err != nil {
		t.Fatalf("complete seeded job: %v", err)
	}

	jobID, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan after prior job terminalized: %v", err)
	}
	waitJobDone(t, database, jobID)
}

func writeFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func seedPipelineLocation(t *testing.T, database *db.DB, rootPath string) int64 {
	t.Helper()
	var id int64
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "scan-test-" + t.Name(), RootPath: rootPath,
			Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		id = loc.ID
		return nil
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}
	return id
}

func scanTestDeps(t *testing.T, database *db.DB, rootPath string, locationID int64) ScanDeps {
	t.Helper()
	return scanTestDepsN(t, database, rootPath, locationID, 2, 16)
}

// scanTestDepsN is scanTestDeps with the worker count and queue depth
// exposed, for tests that need to control the pool's capacity directly --
// e.g. TestDrainAndCommitRunsConcurrentlyWithWalk, which needs a generous
// queue depth so queue capacity itself is never the limiting factor and
// the test exercises only the property it's named for.
func scanTestDepsN(t *testing.T, database *db.DB, rootPath string, locationID int64, workerCount, queueDepth int) ScanDeps {
	t.Helper()
	pool := workers.New[string](workerCount, queueDepth)
	poolCtx, cancelPool := context.WithCancel(context.Background())
	t.Cleanup(cancelPool)
	pool.Run(poolCtx)
	return ScanDeps{
		DB:             database,
		Guard:          storage.NewGuard([]storage.Location{{ID: locationID, Name: "test-export", RootPath: rootPath, Tier: "TIER2_EXPORTS", ReadOnly: false}}),
		Prober:         probe.New(),
		Pool:           pool,
		FullHashPolicy: "never",
	}
}

func waitJobDone(t *testing.T, database *db.DB, jobID int64) sqlcgen.ScanJob {
	t.Helper()
	return waitJobDoneWithin(t, database, jobID, 10*time.Second)
}

func waitJobDoneWithin(t *testing.T, database *db.DB, jobID int64, timeout time.Duration) sqlcgen.ScanJob {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(timeout)
	var job sqlcgen.ScanJob
	var err error
	for time.Now().Before(deadline) {
		job, err = database.Reader.GetScanJob(ctx, jobID)
		if err != nil {
			t.Fatalf("GetScanJob: %v", err)
		}
		if job.State != "RUNNING" {
			return job
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("job %d did not reach a terminal state within %s (state=%s)", jobID, timeout, job.State)
	return job
}

// waitForNextSecond blocks until the current wall-clock second is strictly
// over. The MISSING sweep's before_unix is the scan's started_at, stored via
// unixepoch() -- 1s granularity. A node inserted in the SAME second as the
// next scan's start has last_seen_at == before_unix, so the sweep skips it
// (delayed-not-wrong in production). Tests that need the sweep to fire
// deterministically cross a second boundary between scans.
func waitForNextSecond(t *testing.T) {
	t.Helper()
	now := time.Now()
	next := now.Truncate(time.Second).Add(time.Second)
	time.Sleep(time.Until(next) + 50*time.Millisecond)
}

// TestScanSweepMarksDeletedFileMissing is the headline behavior of #31: a
// full scan whose walk no longer sees a previously-indexed file must mark
// that node MISSING so Pillar 5 move detection (RebaseMissingNodePath) can
// fire on a later scan.
func TestScanSweepMarksDeletedFileMissing(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.txt"), "alpha content")
	writeFile(t, filepath.Join(root, "b.txt"), "bravo content")
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	loc := storage.Location{ID: locationID, Name: "test-export", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan (pass 1): %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("pass 1 state = %q (last_error=%v)", job.State, job.LastError)
	}

	if err := os.Remove(filepath.Join(resolvedRoot, "a.txt")); err != nil {
		t.Fatalf("remove a.txt: %v", err)
	}
	waitForNextSecond(t)

	jobID2, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan (pass 2): %v", err)
	}
	if job := waitJobDone(t, database, jobID2); job.State != "COMPLETED" {
		t.Fatalf("pass 2 state = %q (last_error=%v)", job.State, job.LastError)
	}

	// GetLiveNodeByPath includes MISSING rows (only ARCHIVED is excluded).
	a, err := database.Reader.GetLiveNodeByPath(ctx, filepath.Join(resolvedRoot, "a.txt"))
	if err != nil {
		t.Fatalf("GetLiveNodeByPath(a.txt): %v", err)
	}
	if a.LifecycleState != "MISSING" {
		t.Errorf("a.txt lifecycle_state = %q, want MISSING", a.LifecycleState)
	}
	b, err := database.Reader.GetLiveNodeByPath(ctx, filepath.Join(resolvedRoot, "b.txt"))
	if err != nil {
		t.Fatalf("GetLiveNodeByPath(b.txt): %v", err)
	}
	if b.LifecycleState != "ACTIVE" {
		t.Errorf("b.txt lifecycle_state = %q, want ACTIVE", b.LifecycleState)
	}
}

// TestScanSweepPreservesExistingHousekeepingNodes verifies that an already-
// indexed housekeeping row (e.g. X.SCR) stays ACTIVE after a scan whose walk
// skips housekeeping files, while genuinely deleted non-housekeeping files still
// become MISSING.
func TestScanSweepPreservesExistingHousekeepingNodes(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "keep.jpg"), "photo content")
	writeFile(t, filepath.Join(root, "X.SCR"), "screen preview")
	writeFile(t, filepath.Join(root, "PP-101.db"), "camera db")
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	loc := storage.Location{ID: locationID, Name: "test-export", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	scrPath := filepath.Join(resolvedRoot, "X.SCR")
	dbPath := filepath.Join(resolvedRoot, "PP-101.db")
	gonePath := filepath.Join(resolvedRoot, "gone.jpg")
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, item := range []struct {
			path, name, ext string
		}{
			{scrPath, "X.SCR", ".SCR"},
			{dbPath, "PP-101.db", ".db"},
			{gonePath, "gone.jpg", ".jpg"},
		} {
			nodeUUID, err := clock.NewV7()
			if err != nil {
				return err
			}
			if _, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          nodeUUID.String(),
				StorageLocationID: locationID,
				FilePath:          item.path,
				FileName:          item.name,
				FileExt:           item.ext,
				IndexingStatus:    "INDEXED_SHALLOW",
				GraphStatus:       "UNLINKED",
				LifecycleState:    "ACTIVE",
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	waitForNextSecond(t)

	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("scan state = %q (last_error=%v)", job.State, job.LastError)
	}

	for _, p := range []string{scrPath, dbPath} {
		got, err := database.Reader.GetLiveNodeByPath(ctx, p)
		if err != nil {
			t.Fatalf("GetLiveNodeByPath(%s): %v", p, err)
		}
		if got.LifecycleState != "ACTIVE" {
			t.Errorf("%s lifecycle_state = %q, want ACTIVE", filepath.Base(p), got.LifecycleState)
		}
	}

	gone, err := database.Reader.GetLiveNodeByPath(ctx, gonePath)
	if err != nil {
		t.Fatalf("GetLiveNodeByPath(gone.jpg): %v", err)
	}
	if gone.LifecycleState != "MISSING" {
		t.Errorf("gone.jpg lifecycle_state = %q, want MISSING", gone.LifecycleState)
	}
}

// TestScanSweepTriggersMoveDetectionRebase is Pillar 5 wired end to end: the
// MISSING sweep (#31) flags a deleted file, then a later scan finding the
// same content at a new path rebases the original node in place -- same id,
// same node_uuid, edges untouched.
func TestScanSweepTriggersMoveDetectionRebase(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.txt"), "alpha content")
	// keepalive.txt stays on disk through every pass below -- #225's
	// zero-only sweep guard means a pass where a.txt is the ONLY file on
	// disk and gets removed would see filesSeen == 0 and (correctly, by
	// that fix's own design) skip the sweep rather than mark a.txt MISSING.
	// This test is about move-detection rebase after a real sweep, not
	// about the zero-files guard itself (that's
	// TestScanSkipsSweepWhenWalkSeesZeroFiles), so keepalive.txt keeps
	// filesSeen > 0 on every pass and lets the ordinary per-path sweep
	// logic run as before.
	writeFile(t, filepath.Join(root, "keepalive.txt"), "keepalive content")
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	loc := storage.Location{ID: locationID, Name: "test-export", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan (pass 1): %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("pass 1 state = %q", job.State)
	}
	a := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "a.txt"))

	// Child node + edge on the original node -- must survive the rebase.
	childStats, err := Commit(ctx, database, locationID, []Result{
		{Path: filepath.Join(resolvedRoot, "a_proxy.txt"), FileName: "a_proxy.txt", FileExt: "txt", Size: 5, ModTime: time.Now(), FastHash: "cccccccccccccccc"},
	}, 0)
	if err != nil || childStats.Inserted != 1 {
		t.Fatalf("Commit child: stats=%+v err=%v", childStats, err)
	}
	child := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "a_proxy.txt"))
	var edgeID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		e, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: a.ID, TargetNodeID: child.ID, RelationshipType: "PROXY_OF",
			Confidence: 0.9, Tier: 2, Resolver: "test-fixture", EvidenceJson: "{}",
			ReviewState: "AUTO_ACCEPTED",
		})
		edgeID = e.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed edge: %v", err)
	}

	if err := os.Remove(filepath.Join(resolvedRoot, "a.txt")); err != nil {
		t.Fatalf("remove a.txt: %v", err)
	}
	waitForNextSecond(t)
	jobID2, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan (pass 2): %v", err)
	}
	if job := waitJobDone(t, database, jobID2); job.State != "COMPLETED" {
		t.Fatalf("pass 2 state = %q", job.State)
	}
	if got := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "a.txt")); got.LifecycleState != "MISSING" {
		t.Fatalf("pass 2 a.txt = %q, want MISSING", got.LifecycleState)
	}

	moved := filepath.Join(resolvedRoot, "moved")
	writeFile(t, filepath.Join(moved, "a.txt"), "alpha content")
	jobID3, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan (pass 3): %v", err)
	}
	if job := waitJobDone(t, database, jobID3); job.State != "COMPLETED" {
		t.Fatalf("pass 3 state = %q", job.State)
	}

	rebased := mustGetLiveNode(t, database, filepath.Join(moved, "a.txt"))
	if rebased.ID != a.ID {
		t.Errorf("rebased id = %d, want %d (same row)", rebased.ID, a.ID)
	}
	if rebased.NodeUuid != a.NodeUuid {
		t.Errorf("rebased node_uuid = %q, want %q (identity survives a move)", rebased.NodeUuid, a.NodeUuid)
	}
	if rebased.LifecycleState != "ACTIVE" {
		t.Errorf("rebased lifecycle_state = %q, want ACTIVE", rebased.LifecycleState)
	}
	if edge, err := database.Reader.GetMediaEdge(ctx, edgeID); err != nil || edge.SourceNodeID != a.ID {
		t.Errorf("edge %d on the moved node broken: err=%v src=%d want %d", edgeID, err, edge.SourceNodeID, a.ID)
	}
}

// TestScanSkipsSweepWhenWalkSeesZeroFiles is #225's regression guard: a walk
// that completes without error but observes zero files (a stale NFS handle
// recovered as an empty directory, a remount at the wrong subpath, ...) must
// not be treated as proof every previously-known file under the location
// vanished. Unlike TestScanAbortedPartwayLeavesAllNodesActive (a walk
// *error*, which the pre-existing guard already handled), this is a walk
// that succeeds cleanly with filesSeen == 0 -- the case #225 reports nothing
// ever guarded against. Both nodes previously indexed must stay ACTIVE, the
// duplicate copy must stay present, and the job must land COMPLETED with a
// distinguishing last_error so an operator can tell "swept nothing because
// the location looked genuinely empty" apart from "swept nothing because the
// walk itself errored."
func TestScanSkipsSweepWhenWalkSeesZeroFiles(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.txt"), "alpha content")
	writeFile(t, filepath.Join(root, "b.txt"), "bravo content")
	writeFile(t, filepath.Join(root, "c.txt"), "alpha content")
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDepsN(t, database, resolvedRoot, locationID, 1, 16)
	deps.FullHashPolicy = "always"
	loc := storage.Location{ID: locationID, Name: "test-export", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan (pass 1): %v", err)
	}
	job1 := waitJobDone(t, database, jobID)
	if job1.State != "COMPLETED" {
		t.Fatalf("pass 1 state = %q (last_error=%v)", job1.State, job1.LastError)
	}
	if job1.LastError.Valid {
		t.Errorf("pass 1 last_error = %q, want unset on an ordinary clean scan", job1.LastError.String)
	}
	copyPath := filepath.Join(resolvedRoot, "c.txt")
	assertCopyPresent := func() {
		t.Helper()
		copies, err := database.Reader.ListPresentDuplicateCopiesForLocation(ctx, locationID)
		if err != nil || len(copies) != 1 || copies[0].FilePath != copyPath {
			t.Fatalf("present copies = %+v, err = %v, want the copy at %s", copies, err, copyPath)
		}
	}
	assertCopyPresent()

	// Simulate a vanished/stale mount recovered as an empty directory: the
	// files are gone but the root itself still exists and walks
	// successfully, so this is NOT the walkErr path -- indexer.Walk returns
	// nil with zero files observed.
	if err := os.Remove(filepath.Join(resolvedRoot, "a.txt")); err != nil {
		t.Fatalf("remove a.txt: %v", err)
	}
	if err := os.Remove(filepath.Join(resolvedRoot, "b.txt")); err != nil {
		t.Fatalf("remove b.txt: %v", err)
	}
	if err := os.Remove(copyPath); err != nil {
		t.Fatalf("remove c.txt: %v", err)
	}
	waitForNextSecond(t)

	jobID2, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan (pass 2): %v", err)
	}
	job2 := waitJobDone(t, database, jobID2)

	// Distinct from a walk-error abort: this scan genuinely completed, it
	// just chose not to sweep.
	if job2.State != "COMPLETED" {
		t.Fatalf("pass 2 state = %q, want COMPLETED (zero-files is not a walk error)", job2.State)
	}
	if job2.FilesSeen != 0 {
		t.Fatalf("pass 2 files_seen = %d, want 0", job2.FilesSeen)
	}
	if !job2.LastError.Valid || job2.LastError.String == "" {
		t.Fatalf("pass 2 last_error unset, want a warning distinguishing the skipped sweep from an ordinary clean pass")
	}
	if !strings.Contains(job2.LastError.String, "zero files") {
		t.Errorf("pass 2 last_error = %q, want it to mention the zero-files skip", job2.LastError.String)
	}

	// The headline assertion: neither previously-known node was swept to
	// MISSING just because this pass saw nothing.
	a, err := database.Reader.GetLiveNodeByPath(ctx, filepath.Join(resolvedRoot, "a.txt"))
	if err != nil {
		t.Fatalf("GetLiveNodeByPath(a.txt): %v", err)
	}
	if a.LifecycleState != "ACTIVE" {
		t.Errorf("a.txt lifecycle_state = %q, want ACTIVE (zero-files walk must not sweep)", a.LifecycleState)
	}
	b, err := database.Reader.GetLiveNodeByPath(ctx, filepath.Join(resolvedRoot, "b.txt"))
	if err != nil {
		t.Fatalf("GetLiveNodeByPath(b.txt): %v", err)
	}
	if b.LifecycleState != "ACTIVE" {
		t.Errorf("b.txt lifecycle_state = %q, want ACTIVE (zero-files walk must not sweep)", b.LifecycleState)
	}
	assertCopyPresent()
}

// TestScanEmptyFirstScanOfNewLocationHasNoSweepWarning is #225's
// false-positive guard: a genuinely brand-new, empty storage location (its
// very first scan, zero previously-known nodes) must not be misreported as a
// "possible vanished mount." MarkUnseenNodesMissing is still skipped
// unconditionally on filesSeen == 0 (a correctness no-op here, since it would
// have affected zero rows regardless), but the warning itself -- both the log
// line and the job's last_error -- is gated on CountMediaNodesFiltered
// finding at least one prior ACTIVE node for this location (an existing
// query, reused rather than adding a new one). Zero prior ACTIVE nodes means
// there was nothing this pass could have wrongly swept, so the job completes
// with last_error left unset, same as any other ordinary clean scan.
func TestScanEmptyFirstScanOfNewLocationHasNoSweepWarning(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir() // genuinely empty from the start
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	loc := storage.Location{ID: locationID, Name: "test-export", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	job := waitJobDone(t, database, jobID)
	if job.State != "COMPLETED" {
		t.Fatalf("state = %q (last_error=%v)", job.State, job.LastError)
	}
	if job.FilesSeen != 0 {
		t.Fatalf("files_seen = %d, want 0", job.FilesSeen)
	}
	// The headline assertion: no prior ACTIVE nodes existed for this
	// location, so the warning must not fire -- last_error stays unset, same
	// as any other clean scan.
	if job.LastError.Valid {
		t.Fatalf("last_error = %q, want unset for a brand-new location with no prior ACTIVE nodes to lose", job.LastError.String)
	}
}

// TestScanZeroFilesWarningFailsOpenWhenPriorCountErrors covers the
// CountMediaNodesFiltered error branch in runScan's zero-files sweep-skip
// path: if the "were there prior ACTIVE nodes" count itself can't be
// answered, the code must assume the warning applies (fail open) rather than
// silently completing as an ordinary clean scan -- a possible vanished mount
// is exactly the kind of signal that must never go silently missing just
// because a secondary lookup failed.
//
// The error is forced by renaming media_nodes out from under the query
// between pass 1 (which needs the real table to create a node) and pass 2
// (the zero-files pass, where the count lookup then hits "no such table").
// The table is renamed back before the test ends so database.Close (via
// t.Cleanup) and any later assertions see a normal schema.
func TestScanZeroFilesWarningFailsOpenWhenPriorCountErrors(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.txt"), "alpha content")
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	loc := storage.Location{ID: locationID, Name: "test-export", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan (pass 1): %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("pass 1 state = %q (last_error=%v)", job.State, job.LastError)
	}

	if err := os.Remove(filepath.Join(resolvedRoot, "a.txt")); err != nil {
		t.Fatalf("remove a.txt: %v", err)
	}
	waitForNextSecond(t)

	if _, err := database.ExecInTx(ctx, `ALTER TABLE media_nodes RENAME TO media_nodes_hidden_for_test`); err != nil {
		t.Fatalf("rename media_nodes away: %v", err)
	}
	restored := false
	restore := func() {
		if restored {
			return
		}
		if _, err := database.ExecInTx(ctx, `ALTER TABLE media_nodes_hidden_for_test RENAME TO media_nodes`); err != nil {
			t.Fatalf("restore media_nodes: %v", err)
		}
		restored = true
	}
	t.Cleanup(restore)

	jobID2, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan (pass 2): %v", err)
	}
	job2 := waitJobDoneWithin(t, database, jobID2, 10*time.Second)
	restore() // put the table back before any further DB reads in this test

	if job2.State != "COMPLETED" {
		t.Fatalf("pass 2 state = %q, want COMPLETED (a count error must not fail the scan itself)", job2.State)
	}
	if job2.FilesSeen != 0 {
		t.Fatalf("pass 2 files_seen = %d, want 0", job2.FilesSeen)
	}
	// The headline assertion: fail open. CountMediaNodesFiltered erroring
	// must still produce the warning, not silently swallow it.
	if !job2.LastError.Valid || job2.LastError.String == "" {
		t.Fatalf("pass 2 last_error unset, want the zero-files warning even when the prior-count lookup itself errored (fail open, not fail silent)")
	}
	if !strings.Contains(job2.LastError.String, "zero files") {
		t.Errorf("pass 2 last_error = %q, want it to mention the zero-files skip", job2.LastError.String)
	}
}

// TestScanAbortedPartwayLeavesAllNodesActive is the data-loss regression
// guard for the whole #31 design: the MISSING sweep must NEVER fire on a
// failed walk. A walk error (here: forced via the WalkFn seam) marks the
// job FAILED and must leave every previously-live node ACTIVE -- otherwise a
// transient read error on one mount would silently sweep an entire location.
func TestScanAbortedPartwayLeavesAllNodesActive(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.txt"), "alpha content")
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	loc := storage.Location{ID: locationID, Name: "test-export", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan (pass 1): %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("pass 1 state = %q (last_error=%v)", job.State, job.LastError)
	}
	if got := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "a.txt")); got.LifecycleState != "ACTIVE" {
		t.Fatalf("pre-conditions broken: a.txt = %q, want ACTIVE", got.LifecycleState)
	}

	deps.WalkFn = func(ctx context.Context, root string, onFile func(indexer.Record) error) error {
		return fmt.Errorf("simulated mid-walk failure")
	}
	jobID2, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan (pass 2): %v", err)
	}
	job := waitJobDone(t, database, jobID2)
	if job.State != "FAILED" {
		t.Fatalf("state = %q, want FAILED (last_error=%v)", job.State, job.LastError)
	}
	if !job.LastError.Valid || !strings.Contains(job.LastError.String, "simulated mid-walk failure") {
		t.Errorf("last_error = %v, want it to contain the walk error", job.LastError)
	}
	if got := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "a.txt")); got.LifecycleState != "ACTIVE" {
		t.Errorf("a.txt lifecycle_state = %q, want ACTIVE (MISSING sweep must not run on a failed walk)", got.LifecycleState)
	}
}

// TestScanSweepExcludesFailedPaths guards the false-MISSING bug: a file the
// walk SAW but failed to commit (processFile error) never gets last_seen_at
// bumped, so the sweep must exclude exactly those paths -- not skip the whole
// location -- or a live file gets flipped to MISSING and can feed a spurious
// RebaseMissingNodePath steal. Mutation-sensitive by construction: pass 2
// "sees" a.txt (a real, existing node) but fails to hash it, so its
// last_seen_at stays stale; b.txt is on disk but genuinely absent from pass
// 2's walk. With the exclusion, a.txt survives as ACTIVE while b.txt is swept
// MISSING; without it, both would be swept.
func TestScanSweepExcludesFailedPaths(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.txt"), "alpha content")
	writeFile(t, filepath.Join(root, "b.txt"), "bravo content")
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	loc := storage.Location{ID: locationID, Name: "test-export", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan (pass 1): %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("pass 1 state = %q (last_error=%v)", job.State, job.LastError)
	}
	for _, name := range []string{"a.txt", "b.txt"} {
		if got := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, name)); got.LifecycleState != "ACTIVE" {
			t.Fatalf("pre-conditions broken: %s = %q, want ACTIVE", name, got.LifecycleState)
		}
	}

	// Pass 2 must start in a strictly later wall-clock second than pass 1's
	// insert (unixepoch() is 1s-granular), so both nodes' last_seen_at -- set
	// in pass 1, never bumped since -- are stale relative to pass 2's
	// started_at and the sweep would catch them.
	waitForNextSecond(t)

	// Pass 2: emit a SINGLE record at a.txt's real path with an inflated
	// Size, and nothing for b.txt. The walk "sees" a.txt, but
	// hashing.FastHash's ReadAt hits a short-EOF read (hashing.go:43-44:
	// read != n with io.EOF) and errors, so processFile fails -- a.txt joins
	// the seen-but-uncertain set -- while the walk itself returns nil. b.txt
	// is genuinely absent from this pass's walk, so its stale last_seen_at is
	// exactly what the sweep is supposed to catch.
	aPath := filepath.Join(resolvedRoot, "a.txt")
	deps.WalkFn = func(ctx context.Context, root string, onFile func(indexer.Record) error) error {
		return onFile(indexer.Record{Path: aPath, Size: 1 << 30, ModTime: time.Now()})
	}
	jobID2, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan (pass 2): %v", err)
	}
	if job := waitJobDone(t, database, jobID2); job.State != "COMPLETED" {
		t.Fatalf("pass 2 state = %q (last_error=%v)", job.State, job.LastError)
	}

	if got := mustGetLiveNode(t, database, aPath); got.LifecycleState != "ACTIVE" {
		t.Errorf("a.txt lifecycle_state = %q, want ACTIVE (seen-but-uncertain path must be excluded from the sweep)", got.LifecycleState)
	}
	if got := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "b.txt")); got.LifecycleState != "MISSING" {
		t.Errorf("b.txt lifecycle_state = %q, want MISSING (genuinely unseen node must still be swept)", got.LifecycleState)
	}
}

// TestSamePathRecreationReactivates: a file deleted then re-created at the
// SAME path with identical content hits commitOne's same-fast_hash branch.
// #31's TouchMediaNode change must reactivate that node in place rather than
// leaving a live file marked MISSING forever.
func TestSamePathRecreationReactivates(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.txt"), "alpha content")
	// keepalive.txt stays on disk through every pass -- #225's zero-only
	// sweep guard skips MarkUnseenNodesMissing entirely when a pass sees
	// zero files, so a.txt being the ONLY file on disk and getting removed
	// would otherwise never reach MISSING at all. This test is about
	// same-path reactivation after a real sweep, not the zero-files guard
	// itself (that's TestScanSkipsSweepWhenWalkSeesZeroFiles), so keep
	// filesSeen > 0 throughout.
	writeFile(t, filepath.Join(root, "keepalive.txt"), "keepalive content")
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	loc := storage.Location{ID: locationID, Name: "test-export", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan (pass 1): %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("pass 1 state = %q", job.State)
	}
	original := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "a.txt"))

	if err := os.Remove(filepath.Join(resolvedRoot, "a.txt")); err != nil {
		t.Fatalf("remove a.txt: %v", err)
	}
	waitForNextSecond(t)
	jobID2, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan (pass 2): %v", err)
	}
	if job := waitJobDone(t, database, jobID2); job.State != "COMPLETED" {
		t.Fatalf("pass 2 state = %q", job.State)
	}
	if got := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "a.txt")); got.LifecycleState != "MISSING" {
		t.Fatalf("pass 2 = %q, want MISSING", got.LifecycleState)
	}

	writeFile(t, filepath.Join(resolvedRoot, "a.txt"), "alpha content") // same content, same path
	jobID3, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan (pass 3): %v", err)
	}
	if job := waitJobDone(t, database, jobID3); job.State != "COMPLETED" {
		t.Fatalf("pass 3 state = %q", job.State)
	}
	got := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "a.txt"))
	if got.ID != original.ID {
		t.Errorf("id = %d, want %d (reactivated in place, no new row)", got.ID, original.ID)
	}
	if got.LifecycleState != "ACTIVE" {
		t.Errorf("lifecycle_state = %q, want ACTIVE", got.LifecycleState)
	}
}

// requireTool skips the test when the named binary isn't installed, mirroring
// internal/probe's own helper -- neither ffmpeg nor exiftool is present on
// every machine that runs `go test ./...` (CI installs both through
// .github/ci-probe-tools.sh), matching the graceful-degradation requirement of
// the spec.
//
// When BRANCHDAM_REQUIRE_PROBE_TOOLS is set (the CI Go job exports it after
// the install), a missing binary fails the test instead of skipping, so a tool
// that vanishes between install and `go test` cannot silently restore the SKIP.
func requireTool(t *testing.T, name string) string {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		if os.Getenv("BRANCHDAM_REQUIRE_PROBE_TOOLS") != "" {
			t.Fatalf("%s not installed but BRANCHDAM_REQUIRE_PROBE_TOOLS is set (installed by .github/ci-probe-tools.sh in CI)", name)
		}
		t.Skipf("%s not installed, skipping (the e2e EXIF test needs it)", name)
	}
	return path
}

// makeTaggedFixtureJPEG generates a tiny real JPEG via ffmpeg and tags it
// with exiftool, so the e2e test exercises the actual probe subprocess path
// end to end rather than a canned fixture checked into the repo.
func makeTaggedFixtureJPEG(t *testing.T, dir string) string {
	t.Helper()
	requireTool(t, "ffmpeg")
	exiftoolPath := requireTool(t, "exiftool")

	path := filepath.Join(dir, "fixture.jpg")
	ffmpeg := exec.Command("ffmpeg", "-y", "-f", "lavfi", "-i", "color=c=blue:s=64x64", "-frames:v", "1", path)
	if out, err := ffmpeg.CombinedOutput(); err != nil {
		t.Fatalf("generate fixture jpeg: %v\n%s", err, out)
	}

	tagArgs := []string{
		"-overwrite_original",
		"-EXIF:Make=SONY", "-EXIF:Model=ILCE-7M4", "-EXIF:LensModel=FE 24-70mm F2.8 GM",
		"-EXIF:SerialNumber=1234567",
		"-EXIF:DateTimeOriginal=2026:07:15 14:30:00", "-EXIF:OffsetTimeOriginal=+02:00",
		"-GPSLatitude=33.9", "-GPSLatitudeRef=S", "-GPSLongitude=18.4", "-GPSLongitudeRef=W",
		"-XMP-xmpMM:DocumentID=doc-abc-123", "-XMP-xmpMM:OriginalDocumentID=orig-doc-xyz",
		path,
	}
	tagCmd := exec.Command(exiftoolPath, tagArgs...)
	if out, err := tagCmd.CombinedOutput(); err != nil {
		t.Fatalf("tag fixture jpeg: %v\n%s", err, out)
	}
	return path
}

// TestExifFixtureProducesExpectedNodeMetadata is the #33 e2e: a real tagged
// JPEG walked and scanned by the full pipeline (indexer.Walk -> workers.Pool
// -> processFile's probe.Exif -> Commit) must land its EXIF fields in
// node_metadata under source='exiftool'.
func TestExifFixtureProducesExpectedNodeMetadata(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir()
	imgPath := makeTaggedFixtureJPEG(t, root)
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	loc := storage.Location{ID: locationID, Name: "test-export", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q (last_error=%v)", job.State, job.LastError)
	}

	node := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, filepath.Base(imgPath)))
	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	var makeVal string
	for _, r := range rows {
		if r.Source == "exiftool" && r.Key == "EXIF:Make" {
			makeVal = r.Value
		}
	}
	if makeVal != "SONY" {
		t.Errorf("EXIF:Make = %q, want SONY (all rows: %+v)", makeVal, rows)
	}
}

// makeFixtureMP4 generates a tiny real H.264/AAC video via ffmpeg, so the
// e2e test exercises the actual probe subprocess path rather than a canned
// fixture file checked into the repo. Mirrors internal/probe's fixture.
func makeFixtureMP4(t *testing.T, dir string) string {
	t.Helper()
	requireTool(t, "ffmpeg")

	path := filepath.Join(dir, "fixture.mp4")
	cmd := exec.Command("ffmpeg", "-y",
		"-f", "lavfi", "-i", "testsrc=size=320x240:duration=1",
		"-f", "lavfi", "-i", "sine=frequency=1000:duration=1",
		"-c:v", "libx264", "-c:a", "aac", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate fixture mp4: %v\n%s", err, out)
	}
	return path
}

// TestFFProbeVideoFixturePersistsThroughScan is the #34 e2e: a real video
// walked and scanned by the full pipeline (indexer.Walk -> workers.Pool ->
// processFile's probe.FFProbe -> Commit) must land its ffprobe stream
// fields in node_metadata under source='ffprobe'.
func TestFFProbeVideoFixturePersistsThroughScan(t *testing.T) {
	requireTool(t, "ffprobe")
	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir()
	vidPath := makeFixtureMP4(t, root)
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	loc := storage.Location{ID: locationID, Name: "test-export", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q (last_error=%v)", job.State, job.LastError)
	}

	node := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, filepath.Base(vidPath)))
	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	var codecVal string
	for _, r := range rows {
		if r.Source == "ffprobe" && r.Key == "video_codec" {
			codecVal = r.Value
		}
	}
	if codecVal != "h264" {
		t.Errorf("video_codec = %q, want h264 (all rows: %+v)", codecVal, rows)
	}
}

func TestScanPersistsAudioDuration(t *testing.T) {
	binDir := t.TempDir()
	t.Setenv("PATH", binDir)
	writeProbe := []byte(`#!/bin/sh
printf '%s\n' '{"format":{"format_name":"wav","duration":"90.25"},"streams":[{"codec_type":"audio","codec_name":"pcm_s16le"}]}'
`)
	if err := os.WriteFile(filepath.Join(binDir, "ffprobe"), writeProbe, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "recorder.wav")
	writeFile(t, path, "audio fixture")
	database := openTestDB(t)
	locationID := seedPipelineLocation(t, database, root)
	deps := scanTestDeps(t, database, root, locationID)
	loc := storage.Location{ID: locationID, Name: "test-export", RootPath: root, Tier: "TIER2_EXPORTS"}

	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatal(err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q (last_error=%v)", job.State, job.LastError)
	}
	node := mustGetLiveNode(t, database, path)
	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Source == "ffprobe" && row.Key == "duration_seconds" && row.Value == "90.25" {
			return
		}
	}
	t.Fatalf("audio duration was not persisted: %+v", rows)
}

func TestScanAudioCoverArtSkipsVideoFields(t *testing.T) {
	binDir := t.TempDir()
	t.Setenv("PATH", binDir)
	// The cover is a video stream that ffprobe did not flag as an attached
	// picture, which is how some embedded art is reported. It must not become
	// dimensions or video production rows.
	const probeJSON = `{"format":{"format_name":"mov,mp4,m4a","duration":"12.5","tags":{"timecode":"01:00:00:00"}},"streams":[{"codec_type":"video","codec_name":"mjpeg","width":640,"height":480,"pix_fmt":"yuvj420p","color_transfer":"bt709","bits_per_raw_sample":"8","r_frame_rate":"25/1","avg_frame_rate":"25/1","disposition":{"attached_pic":0}},{"codec_type":"audio","codec_name":"aac","channels":2,"sample_rate":"48000"}]}`
	if err := os.WriteFile(filepath.Join(binDir, "ffprobe"), []byte("#!/bin/sh\nprintf '%s\\n' '"+probeJSON+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// exiftool reports the cover's pixel size plus a make, so a successful
	// probe is visible even after the size is dropped.
	if err := os.WriteFile(filepath.Join(binDir, "exiftool"), []byte("#!/bin/sh\nprintf '%s\\n' '[{\"File:ImageWidth\":640,\"File:ImageHeight\":480,\"EXIF:Make\":\"Zoom\"}]'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "voice.m4a")
	writeFile(t, path, "audio with embedded cover")
	database := openTestDB(t)
	locationID := seedPipelineLocation(t, database, root)
	deps := scanTestDeps(t, database, root, locationID)
	loc := storage.Location{ID: locationID, Name: "test-export", RootPath: root, Tier: "TIER2_EXPORTS"}

	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatal(err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q (last_error=%v)", job.State, job.LastError)
	}
	node := mustGetLiveNode(t, database, path)
	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, row := range rows {
		if row.Source == "ffprobe" {
			got[row.Key] = row.Value
		}
	}
	want := map[string]string{
		"format_name": "mov,mp4,m4a", "duration_seconds": "12.5", "audio_codec": "aac",
		"ffprobe:audio_channels": "2", "ffprobe:audio_sample_rate": "48000",
		"ffprobe:start_timecode": "01:00:00:00",
	}
	if len(got) != len(want) {
		t.Fatalf("ffprobe rows = %+v, want %+v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("metadata[%q] = %q, want %q", k, got[k], v)
		}
	}
	sawMake := false
	for _, row := range rows {
		if row.Source == "exiftool" && (row.Key == "width" || row.Key == "height") {
			t.Errorf("exiftool stored cover %s=%s", row.Key, row.Value)
		}
		if row.Source == "exiftool" && row.Key == "EXIF:Make" && row.Value == "Zoom" {
			sawMake = true
		}
	}
	if !sawMake {
		t.Fatalf("exiftool did not run: %+v", rows)
	}
}

func TestScanProbesMXF(t *testing.T) {
	binDir := t.TempDir()
	callLog := filepath.Join(binDir, "ffprobe-call")
	t.Setenv("PATH", binDir)
	t.Setenv("FFPROBE_CALL_LOG", callLog)
	if err := os.WriteFile(filepath.Join(binDir, "ffprobe"), []byte(`#!/bin/sh
for arg do path="$arg"; done
printf '%s' "$path" > "$FFPROBE_CALL_LOG"
printf '%s\n' '{"format":{"format_name":"mxf"}}'
`), 0o755); err != nil {
		t.Fatal(err)
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "camera.MXF")
	writeFile(t, path, "camera original video fixture")

	database := openTestDB(t)
	locationID := seedPipelineLocation(t, database, root)
	deps := scanTestDeps(t, database, root, locationID)
	loc := storage.Location{ID: locationID, Name: "test-export", RootPath: root, Tier: "TIER2_EXPORTS"}

	jobID, err := RunScan(context.Background(), deps, loc)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q (last_error=%v)", job.State, job.LastError)
	}

	call, err := os.ReadFile(callLog)
	if err != nil {
		t.Fatalf("read fake ffprobe call: %v", err)
	}
	if string(call) != path {
		t.Errorf("ffprobe path = %q, want %q", call, path)
	}
}

func TestPerceptualHashExtractionInScan(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir()
	path := filepath.Join(root, "sample.png")
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create sample.png: %v", err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatalf("encode sample.png: %v", err)
	}
	_ = f.Close()

	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	loc := storage.Location{ID: locationID, Name: "test-phash", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q (last_error=%v)", job.State, job.LastError)
	}

	node := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "sample.png"))
	if !node.Phash.Valid {
		t.Errorf("node.Phash.Valid = false, want valid pHash")
	}
}

func TestPerceptualHashDisabledInScan(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir()
	path := filepath.Join(root, "sample.png")
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create sample.png: %v", err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatalf("encode sample.png: %v", err)
	}
	_ = f.Close()

	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	deps.DisablePerceptualHash = true
	loc := storage.Location{ID: locationID, Name: "test-phash-disabled", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q (last_error=%v)", job.State, job.LastError)
	}

	node := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "sample.png"))
	if node.Phash.Valid {
		t.Errorf("node.Phash.Valid = true, want false when DisablePerceptualHash is true")
	}
}

// TestDrainAndCommitRunsConcurrentlyWithWalk is the #93 regression: before
// this fix, runScan ran the entire walk to completion before drainAndCommit
// started consuming `results`. Once the results channel (cap batchSize*2)
// filled, every pool worker blocked sending its result, the pool's own
// queue then filled behind them, and Submit started refusing -- silently
// capping a scan at roughly the first
// `cap(results) + queue depth + worker count` files and reporting the rest
// as failed instead of indexing them.
//
// An earlier version of this test tried to reproduce that capacity ceiling
// directly (many files, a small queueDepth, asserting FilesFailed == 0).
// That approach doesn't work: on a warm temp directory, os.Lstat is so much
// faster than one worker's hash-plus-DB-check that the entire walk can
// enumerate hundreds of files before a single job completes, regardless of
// whether draining is concurrent -- queueDepth alone then decides the
// outcome, and old and new code failed or passed identically depending
// only on queueDepth, never distinguishing the fix (confirmed empirically
// by reverting this fix locally and re-running the same test). Production
// hits the real ceiling at ~1150 files because real filesystem enumeration
// has enough per-entry latency for worker throughput to matter within one
// walk; a fast unit test can't reproduce that latency without an
// artificial delay, and an artificial delay just moves the flakiness from
// "how many files" to "how many milliseconds," which proved just as
// sensitive to `-race`/coverage instrumentation overhead.
//
// This test instead proves the actual property directly: it gates the walk
// mid-flight (via WalkFn) and polls, from inside the still-running walk
// callback, for evidence that drainAndCommit has already committed at
// least one batch. That is only possible if drainAndCommit is running
// concurrently with the walk -- under the pre-fix code, drainAndCommit is
// never even invoked until walkFn returns, and walkFn is blocked in this
// very poll, so the poll would time out deterministically every time, not
// as a matter of relative speed. The bound is generous (15s) specifically
// so this is a correctness assertion, not a race.
func TestDrainAndCommitRunsConcurrentlyWithWalk(t *testing.T) {
	const workerCount = 4
	const queueDepth = 300 // generous: queue capacity isn't what this test exercises
	const preGateCount = 5 // enough for flush() to have something to commit; batchInterval's ticker doesn't need a full batch
	const postGateCount = 20
	const total = preGateCount + postGateCount

	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	paths := make([]string, total)
	for i := 0; i < total; i++ {
		p := filepath.Join(resolvedRoot, fmt.Sprintf("file-%04d.txt", i))
		writeFile(t, p, fmt.Sprintf("content-%d", i))
		paths[i] = p
	}

	database := openTestDB(t)
	ctx := context.Background()

	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDepsN(t, database, resolvedRoot, locationID, workerCount, queueDepth)

	// RunScan (below) creates the scan_jobs row and returns its id
	// synchronously, before this WalkFn is ever invoked (it only runs
	// inside runScan's background goroutine) -- so by the time the gate
	// below needs jobID, it's already been sent.
	jobIDCh := make(chan int64, 1)
	deps.WalkFn = func(_ context.Context, _ string, onFile func(indexer.Record) error) error {
		for i, p := range paths {
			info, err := os.Lstat(p)
			if err != nil {
				return err
			}
			if err := onFile(indexer.Record{Path: p, Size: info.Size(), ModTime: info.ModTime()}); err != nil {
				return err
			}
			if i != preGateCount-1 {
				continue
			}
			// Everything needed for at least one commit has now been
			// submitted to the pool. Block this walk goroutine here --
			// walkFn has therefore NOT returned -- and poll for proof
			// that a batch was already committed.
			jobID := <-jobIDCh
			deadline := time.Now().Add(15 * time.Second)
			committed := false
			for time.Now().Before(deadline) {
				if job, err := database.Reader.GetScanJob(context.Background(), jobID); err == nil && job.FilesHashed > 0 {
					committed = true
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if !committed {
				return fmt.Errorf("no batch was committed within 15s while the walk was still in progress -- drainAndCommit is not running concurrently with the walk")
			}
		}
		return nil
	}
	location := storage.Location{ID: locationID, Name: "test-concurrent-drain", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	jobIDCh <- jobID

	job := waitJobDoneWithin(t, database, jobID, 30*time.Second)
	if job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q, want COMPLETED (last_error=%v) -- a FAILED state here with the gate's own message means drainAndCommit did not run concurrently with the walk", job.State, job.LastError)
	}
	if job.FilesSeen != int64(total) {
		t.Errorf("FilesSeen = %d, want %d", job.FilesSeen, total)
	}
	if job.FilesFailed != 0 {
		t.Errorf("FilesFailed = %d, want 0", job.FilesFailed)
	}
	if job.FilesHashed != int64(total) {
		t.Errorf("FilesHashed = %d, want %d", job.FilesHashed, total)
	}

	// Every file must actually be committed, not just counted.
	for i := 0; i < total; i++ {
		name := fmt.Sprintf("file-%04d.txt", i)
		path := filepath.Join(resolvedRoot, name)
		if _, err := database.Reader.GetLiveNodeByPath(ctx, path); err != nil {
			t.Errorf("node for %s not found: %v", name, err)
		}
	}
}

// TestScanFinishesWhenPoolShutsDownMidWalk is the #92 end-to-end regression:
// cmd/branchdam's shutdown sequence cancels the pool's Run context and then
// joins ScanTracker.Wait() before the deferred db.Close() -- this test
// simulates exactly that against a scan that's still mid-walk when shutdown
// begins, and asserts the join actually terminates (not a hang) with the
// job in a terminal state, rather than trusting the ordering by inspection
// alone.
//
// Like TestDrainAndCommitRunsConcurrentlyWithWalk (#93), this uses a gated
// WalkFn instead of real timing: the walk cancels the pool's context after
// submitting a handful of files, which is a real mid-walk shutdown, not a
// simulated race. Its termination is genuinely deterministic (bounded, not
// just "usually fast") because Pool.Submit and the pool's own shutdown-drain
// are serialized through the same mutex -- see
// internal/workers/pool.go's Submit/closeOnDone doc comments, and
// internal/workers/pool_test.go's
// TestPoolSubmitNeverOrphansAJobUnderConcurrentShutdown, which reproduces
// (against an intentionally-reverted Submit) the TOCTOU race that would
// otherwise make this test's outcome depend on goroutine-scheduling luck.
func TestScanFinishesWhenPoolShutsDownMidWalk(t *testing.T) {
	const workerCount = 2
	const queueDepth = 300 // generous: this test is about shutdown termination, not queue capacity
	const preGateCount = 5
	const postGateCount = 20
	const total = preGateCount + postGateCount

	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	paths := make([]string, total)
	for i := 0; i < total; i++ {
		p := filepath.Join(resolvedRoot, fmt.Sprintf("file-%04d.txt", i))
		writeFile(t, p, fmt.Sprintf("content-%d", i))
		paths[i] = p
	}

	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, resolvedRoot)

	poolCtx, cancelPool := context.WithCancel(context.Background())
	pool := workers.New[string](workerCount, queueDepth)
	pool.Run(poolCtx)
	t.Cleanup(func() {
		cancelPool()
		pool.Drain()
	})

	// Wired to close alongside cancelPool below, mirroring production
	// (main.go passes the same ctx.Done() to both Pool.Run and
	// ScanDeps.Shutdown). This is what makes the CANCELLED assertion below
	// deterministic by construction via isClosed(deps.Shutdown), rather than
	// resting entirely on `interrupted` -- which depends on which of
	// `results <- *result` / `<-jobCtx.Done()` a dequeued post-gate job's
	// select happens to pick, an outcome the runtime doesn't guarantee.
	shutdown := make(chan struct{})

	tracker := &ScanTracker{}
	deps := ScanDeps{
		DB:             database,
		Guard:          storage.NewGuard([]storage.Location{{ID: locationID, Name: "test-shutdown", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}}),
		Prober:         probe.New(),
		Pool:           pool,
		FullHashPolicy: "never",
		Tracker:        tracker,
		Shutdown:       shutdown,
	}
	deps.WalkFn = func(_ context.Context, _ string, onFile func(indexer.Record) error) error {
		for i, p := range paths {
			info, err := os.Lstat(p)
			if err != nil {
				return err
			}
			if err := onFile(indexer.Record{Path: p, Size: info.Size(), ModTime: info.ModTime()}); err != nil {
				return err
			}
			if i == preGateCount-1 {
				// Simulate cmd/branchdam's shutdown starting here, mid-walk:
				// the pool's Run context is cancelled while the walk still
				// has postGateCount files left to enumerate.
				cancelPool()
				close(shutdown)
			}
		}
		return nil
	}
	location := storage.Location{ID: locationID, Name: "test-shutdown", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}

	// Mirrors cmd/branchdam/main.go's shutdown ordering: join the tracker
	// before anything that could touch a closed DB. The database here is
	// never actually closed early -- what this asserts is that the join
	// itself terminates, which is the property a closed-DB write or a
	// permanent hang would both violate.
	trackerDone := make(chan struct{})
	go func() {
		tracker.Wait()
		close(trackerDone)
	}()
	select {
	case <-trackerDone:
	case <-time.After(10 * time.Second):
		t.Fatal("ScanTracker.Wait() did not return within 10s after a mid-walk pool shutdown -- the scan is hung")
	}

	pool.Drain() // should return promptly: tracker.Wait() already implies every job this scan submitted has resolved

	job, err := database.Reader.GetScanJob(ctx, jobID)
	if err != nil {
		t.Fatalf("GetScanJob: %v", err)
	}
	// #99: a mid-walk pool shutdown must terminalize CANCELLED, not
	// COMPLETED-with-inflated-files_failed. This is deterministic by
	// construction, not by luck: close(shutdown) above (mirroring
	// cmd/branchdam's ctx.Done() being passed to both Pool.Run and
	// ScanDeps.Shutdown) guarantees isClosed(deps.Shutdown) is true by the
	// time terminalization runs, regardless of how any individual post-gate
	// job's OnAbandon-vs-jobCtx.Done()-vs-submit-refused outcome shakes out
	// -- flagged by hermes review as a real gap in an earlier revision that
	// left Shutdown nil and relied solely on `interrupted`, whose select
	// between a ready results-send and a closed jobCtx.Done() is not
	// guaranteed to pick the latter.
	if job.State != "CANCELLED" {
		t.Fatalf("scan job state = %q, want CANCELLED (shutdown-interrupted, not a clean completion)", job.State)
	}
	if job.FilesSeen != int64(total) {
		t.Errorf("FilesSeen = %d, want %d -- the walk itself always completes (it observes cancelPool but doesn't stop), only Submit outcomes change at shutdown", job.FilesSeen, total)
	}
	if got := job.FilesHashed + job.FilesFailed; got != int64(total) {
		t.Errorf("FilesHashed(%d) + FilesFailed(%d) = %d, want %d -- every file the walk saw must resolve to exactly one outcome; a mismatch means a file was lost during the mid-walk shutdown", job.FilesHashed, job.FilesFailed, got, total)
	}
}

// TestQueueFullBackpressureStillCompletes: a tiny pool (1 worker, queue of 1)
// fed by a walk that is far faster than hashing must apply backpressure --
// the walk waits for queue room (Pool.SubmitWait) -- so EVERY file is indexed
// and files_failed stays 0. (This test used to assert files_failed > 0: the
// walk used non-blocking Submit and counted each queue-full refusal as a
// failed file, so a large first scan silently indexed only the first
// ~queue-depth files and still reported COMPLETED -- see #99 for the
// shutdown-vs-backpressure distinction, which still holds.) The pool's Run
// context is never cancelled and deps.Shutdown is never set.
func TestQueueFullBackpressureStillCompletes(t *testing.T) {
	const fileCount = 40 // real disk I/O per file vs. an in-memory Submit loop: backpressure is all but certain

	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	paths := make([]string, fileCount)
	for i := 0; i < fileCount; i++ {
		p := filepath.Join(resolvedRoot, fmt.Sprintf("bp-%04d.txt", i))
		writeFile(t, p, fmt.Sprintf("backpressure content %d", i))
		paths[i] = p
	}

	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, resolvedRoot)

	poolCtx, cancelPool := context.WithCancel(context.Background())
	pool := workers.New[string](1, 1) // deliberately tiny -- see doc comment
	pool.Run(poolCtx)
	t.Cleanup(func() {
		cancelPool()
		pool.Drain()
	})

	tracker := &ScanTracker{}
	deps := ScanDeps{
		DB:    database,
		Guard: storage.NewGuard([]storage.Location{{ID: locationID, Name: "test-backpressure", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}}),
		// Zero-value Prober: no exiftool/ffprobe subprocess. This test is about
		// queue backpressure, and one real exiftool spawn per file on a single
		// worker (~80ms each) made a 40-file scan take ~3s unloaded and blow
		// the 10s wait under CPU contention.
		Prober:         &probe.Prober{},
		Pool:           pool,
		FullHashPolicy: "never",
		Tracker:        tracker,
		// Shutdown deliberately left nil: this scenario is pure backpressure,
		// never shutdown.
	}
	deps.WalkFn = func(_ context.Context, _ string, onFile func(indexer.Record) error) error {
		for _, p := range paths {
			info, err := os.Lstat(p)
			if err != nil {
				return err
			}
			if err := onFile(indexer.Record{Path: p, Size: info.Size(), ModTime: info.ModTime()}); err != nil {
				return err
			}
		}
		return nil
	}
	location := storage.Location{ID: locationID, Name: "test-backpressure", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	job := waitJobDone(t, database, jobID)

	if job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q, want COMPLETED (backpressure without shutdown must never be CANCELLED, last_error=%v)", job.State, job.LastError)
	}
	if job.FilesFailed != 0 {
		t.Fatalf("FilesFailed = %d, want 0: queue-full must make the walk wait, not drop files", job.FilesFailed)
	}
	indexed, err := database.Reader.CountMediaNodes(ctx)
	if err != nil {
		t.Fatalf("count nodes: %v", err)
	}
	if indexed != fileCount {
		t.Fatalf("indexed %d of %d files; the rest were silently skipped", indexed, fileCount)
	}
}

// TestCleanScanCompletesEvenIfShutdownSignalsAtTheEnd pins the
// clean-completion semantics when filesFailed == 0: shutdown
// signaling AFTER a scan has already finished all its work (files_failed
// still 0) must not mark it CANCELLED.
func TestCleanScanCompletesEvenIfShutdownSignalsAtTheEnd(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "clean.txt"), "no failures here")
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)

	shutdown := make(chan struct{})
	close(shutdown) // shutdown "already signaled" by the time the scan runs -- simulates a race where it fires right at the end
	deps.Shutdown = shutdown

	location := storage.Location{ID: locationID, Name: "test-clean-despite-shutdown-signal", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}
	jobID, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	job := waitJobDone(t, database, jobID)

	if job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q, want COMPLETED (files_failed=0 despite deps.Shutdown being closed -- must read as COMPLETED)", job.State)
	}
	if job.FilesFailed != 0 {
		t.Fatalf("FilesFailed = %d, want 0", job.FilesFailed)
	}
}

// TestScanWithFailedFileCompletesEvenIfShutdownSignalsAtTheEnd is #353's
// primary discriminator: a scan that completed all its batches and finished
// all in-flight work with genuine file failures (files_failed > 0) must
// terminalize COMPLETED, not CANCELLED, even if deps.Shutdown is signaled
// around the same time. Only scans that were actually interrupted mid-flight
// before completion should be CANCELLED.
func TestScanWithFailedFileCompletesEvenIfShutdownSignalsAtTheEnd(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "good.txt"), "good content")
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)

	deps.WalkFn = func(_ context.Context, _ string, onFile func(indexer.Record) error) error {
		// Emit a good file that succeeds
		goodPath := filepath.Join(resolvedRoot, "good.txt")
		info, err := os.Lstat(goodPath)
		if err != nil {
			return err
		}
		if err := onFile(indexer.Record{Path: goodPath, Size: info.Size(), ModTime: info.ModTime()}); err != nil {
			return err
		}
		// Emit a missing file that fails during processFile (Guard.OpenRead)
		if err := onFile(indexer.Record{Path: filepath.Join(resolvedRoot, "missing.txt"), Size: 10, ModTime: time.Now()}); err != nil {
			return err
		}
		return nil
	}

	shutdown := make(chan struct{})
	close(shutdown) // shutdown already signaled, but the pool is live and all batches run to completion
	deps.Shutdown = shutdown

	location := storage.Location{ID: locationID, Name: "test-failed-file-despite-shutdown-signal", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}
	jobID, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	job := waitJobDone(t, database, jobID)

	if job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q, want COMPLETED (files_failed > 0 but scan ran to completion; must not be marked CANCELLED)", job.State)
	}
	if job.FilesFailed != 1 {
		t.Fatalf("FilesFailed = %d, want 1", job.FilesFailed)
	}
	if job.FilesHashed != 1 {
		t.Fatalf("FilesHashed = %d, want 1", job.FilesHashed)
	}
}

// TestScanInterruptedMidScanWithPriorFailedFileCancels verifies that if a
// scan encounters a failed file and is THEN interrupted mid-scan by shutdown,
// the state is CANCELLED (not COMPLETED).
func TestScanInterruptedMidScanWithPriorFailedFileCancels(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "good1.txt"), "first good")
	writeFile(t, filepath.Join(root, "good2.txt"), "second good")
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, resolvedRoot)

	poolCtx, cancelPool := context.WithCancel(context.Background())
	pool := workers.New[string](2, 16)
	pool.Run(poolCtx)
	t.Cleanup(func() {
		cancelPool()
		pool.Drain()
	})

	shutdown := make(chan struct{})
	tracker := &ScanTracker{}
	deps := ScanDeps{
		DB:             database,
		Guard:          storage.NewGuard([]storage.Location{{ID: locationID, Name: "test-failed-then-shutdown", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}}),
		Prober:         probe.New(),
		Pool:           pool,
		FullHashPolicy: "never",
		Tracker:        tracker,
		Shutdown:       shutdown,
	}

	deps.WalkFn = func(_ context.Context, _ string, onFile func(indexer.Record) error) error {
		// 1. A missing file that fails indexing
		if err := onFile(indexer.Record{Path: filepath.Join(resolvedRoot, "missing.txt"), Size: 10, ModTime: time.Now()}); err != nil {
			return err
		}
		// 2. A good file
		good1Path := filepath.Join(resolvedRoot, "good1.txt")
		info1, err := os.Lstat(good1Path)
		if err != nil {
			return err
		}
		if err := onFile(indexer.Record{Path: good1Path, Size: info1.Size(), ModTime: info1.ModTime()}); err != nil {
			return err
		}
		// 3. Trigger shutdown mid-scan
		cancelPool()
		close(shutdown)

		// 4. A file submitted after shutdown started
		good2Path := filepath.Join(resolvedRoot, "good2.txt")
		info2, err := os.Lstat(good2Path)
		if err != nil {
			return err
		}
		if err := onFile(indexer.Record{Path: good2Path, Size: info2.Size(), ModTime: info2.ModTime()}); err != nil {
			return err
		}
		return nil
	}

	location := storage.Location{ID: locationID, Name: "test-failed-then-shutdown", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}
	jobID, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}

	trackerDone := make(chan struct{})
	go func() {
		tracker.Wait()
		close(trackerDone)
	}()
	select {
	case <-trackerDone:
	case <-time.After(10 * time.Second):
		t.Fatal("ScanTracker.Wait() timed out")
	}

	pool.Drain()

	job, err := database.Reader.GetScanJob(ctx, jobID)
	if err != nil {
		t.Fatalf("GetScanJob: %v", err)
	}
	if job.State != "CANCELLED" {
		t.Fatalf("scan job state = %q, want CANCELLED (interrupted mid-scan by shutdown)", job.State)
	}
	if job.FilesFailed < 2 {
		t.Fatalf("FilesFailed = %d, want >= 2 (1 failed file + at least 1 interrupted/refused file)", job.FilesFailed)
	}
}

// TestScanCancelledWhenPoolAlreadyClosedReliesOnShutdownFallback is the
// second hermes-flagged gap: a scan whose pool is ALREADY fully closed and
// drained before the walk even starts never has a single job queued or
// abandoned -- every Submit call hits the ambiguous "submit refused" branch,
// so `interrupted` (set only by OnAbandon and the jobCtx.Done() results
// race) stays false for the entire scan. Without isClosed(deps.Shutdown) as
// a fallback, this scan would misclassify as COMPLETED despite being purely
// shutdown-caused. This test exercises that fallback in isolation: it is
// the ONLY signal available here, not a supplement to `interrupted`.
func TestScanCancelledWhenPoolAlreadyClosedReliesOnShutdownFallback(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.txt"), "alpha")
	writeFile(t, filepath.Join(root, "b.txt"), "bravo")
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, resolvedRoot)

	poolCtx, cancelPool := context.WithCancel(context.Background())
	pool := workers.New[string](2, 16)
	pool.Run(poolCtx)
	cancelPool()
	pool.Drain() // the pool is fully closed BEFORE RunScan is even called -- every Submit below hits Pool.closed, not a live worker

	shutdown := make(chan struct{})
	close(shutdown)

	deps := ScanDeps{
		DB:             database,
		Guard:          storage.NewGuard([]storage.Location{{ID: locationID, Name: "test-already-closed", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}}),
		Prober:         probe.New(),
		Pool:           pool,
		FullHashPolicy: "never",
		Shutdown:       shutdown,
	}
	location := storage.Location{ID: locationID, Name: "test-already-closed", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	job := waitJobDone(t, database, jobID)

	if job.State != "CANCELLED" {
		t.Fatalf("scan job state = %q, want CANCELLED -- every submit was refused by an already-closed pool, so `interrupted` was never set; only isClosed(deps.Shutdown) can catch this", job.State)
	}
	if job.FilesFailed != 2 {
		t.Fatalf("FilesFailed = %d, want 2 (both files refused -- the pool never ran anything)", job.FilesFailed)
	}
}

// seedScanJob creates a bare scan_jobs row directly, for tests that drive
// drainAndCommit itself rather than going through RunScan.
func seedScanJob(t *testing.T, database *db.DB, locationID int64) int64 {
	t.Helper()
	ctx := context.Background()
	var jobID int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		job, err := q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{
			StorageLocationID: sql.NullInt64{Int64: locationID, Valid: true},
			Kind:              "FULL_SCAN",
		})
		jobID = job.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed scan job: %v", err)
	}
	return jobID
}

// TestDrainAndCommitReportsFilesSeenOnEmptyTick backs #90 cause A: with
// hashWorkers capped and a single video's probes able to run for tens of
// seconds, a scan can go a long stretch between committed batches even
// while the walk itself keeps advancing -- filesSeen (incremented by the
// walk callback, independent of hashing) must still reach scan_jobs on the
// batchInterval ticker, not only when a batch actually commits. Drives
// drainAndCommit directly (same package) with a results channel nothing is
// ever sent on, so every observed progress write can only have come from an
// empty-buffer ticker tick, not a commit.
func TestDrainAndCommitReportsFilesSeenOnEmptyTick(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, t.TempDir())
	jobID := seedScanJob(t, database, locationID)

	results := make(chan Result)
	var filesSeen, filesFailed atomic.Int32
	filesSeen.Store(7) // the walk has "seen" 7 files; none have been hashed or committed yet
	uncertain := newUncertainPaths()

	var nudges atomic.Int32
	deps := ScanDeps{DB: database, Nudge: func() { nudges.Add(1) }}

	done := make(chan Stats, 1)
	go func() {
		s, _ := drainAndCommit(ctx, deps, locationID, jobID, results, &filesSeen, &filesFailed, new(atomic.Int32), uncertain, deps.logOrDiscard())
		done <- s
	}()

	// Poll for both the DB write and the nudge together -- flush() does the
	// InTx commit and then calls Nudge as two sequential, unsynchronized
	// steps in the producer goroutine, so breaking on FilesSeen alone and
	// only then reading nudges could observe the write before Nudge has
	// run yet, even though it always follows shortly after.
	deadline := time.Now().Add(5 * time.Second)
	var job sqlcgen.ScanJob
	var err error
	for time.Now().Before(deadline) {
		job, err = database.Reader.GetScanJob(ctx, jobID)
		if err == nil && job.FilesSeen == 7 && nudges.Load() > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job.FilesSeen != 7 {
		t.Fatalf("files_seen was never persisted from an empty-buffer ticker tick (last read: %d)", job.FilesSeen)
	}
	if nudges.Load() == 0 {
		t.Error("Nudge was never called for a files_seen-only progress report")
	}

	// A further tick with nothing new (filesSeen unchanged, still no
	// results) must not write or nudge again -- only advancing state
	// warrants a report.
	nudgesAfterFirstReport := nudges.Load()
	time.Sleep(3 * batchInterval)
	if got := nudges.Load(); got != nudgesAfterFirstReport {
		t.Errorf("nudges = %d after idle ticks, want %d (no new state to report)", got, nudgesAfterFirstReport)
	}

	close(results)
	<-done
}

// TestDrainAndCommitAggregatesMetadataWritten backs #105's hermes-review
// follow-up: drainAndCommit's returned Stats must roll up MetadataWritten
// across every committed batch the same way it already does for
// Inserted/Touched/VersionCollisions/Moved/EdgesCreated, not silently drop
// it -- the aggregate is what runScan's completion log line reports.
func TestDrainAndCommitAggregatesMetadataWritten(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, t.TempDir())

	// Seed a node with one metadata key already stored, so the batch below
	// takes the touched (reconcile) branch, not insert.
	seeded := Result{
		Path: "/seeded.jpg", FileName: "seeded.jpg", FileExt: "jpg",
		Size: 10, ModTime: time.Now(), FastHash: "cccccccccccccccc",
		ExifRaw: map[string]string{"EXIF:ISO": "100"},
	}
	if _, err := Commit(ctx, database, locationID, []Result{seeded}, 0); err != nil {
		t.Fatalf("seed Commit: %v", err)
	}

	jobID := seedScanJob(t, database, locationID)
	results := make(chan Result, 1)
	var filesSeen, filesFailed atomic.Int32
	uncertain := newUncertainPaths()
	deps := ScanDeps{DB: database}

	done := make(chan Stats, 1)
	go func() {
		s, _ := drainAndCommit(ctx, deps, locationID, jobID, results, &filesSeen, &filesFailed, new(atomic.Int32), uncertain, deps.logOrDiscard())
		done <- s
	}()

	changed := seeded
	changed.ExifRaw = map[string]string{"EXIF:ISO": "200"} // the one key that actually changed
	filesSeen.Add(1)
	results <- changed
	close(results)

	total := <-done
	if total.Touched != 1 {
		t.Fatalf("total = %+v, want Touched=1", total)
	}
	if total.MetadataWritten != 1 {
		t.Errorf("total.MetadataWritten = %d, want 1 (drainAndCommit must aggregate it, not drop it)", total.MetadataWritten)
	}
}

// testFixedParentResolver is a test-only graph.Resolver that always
// proposes parentPath as the parent of any other node in the same scan --
// used to force a real edge through the real graph.Engine (not a fake),
// so TestScanPersistsEdgesCreated exercises the actual
// resolveEdgesForBatch/ResolveAndCommit path #90 wires scan_jobs.edges_created
// through, not just drainAndCommit's bookkeeping in isolation.
type testFixedParentResolver struct{ parentPath string }

func (testFixedParentResolver) Name() string { return "test-fixed-parent" }
func (testFixedParentResolver) Tier() int    { return 1 }
func (r testFixedParentResolver) Resolve(ctx context.Context, child graph.Node, lookup graph.Lookup) ([]graph.Candidate, error) {
	if child.FilePath == r.parentPath {
		return nil, nil // don't propose the parent as its own parent
	}
	parent, err := lookup.ByPath(ctx, r.parentPath)
	if err != nil || parent == nil {
		return nil, nil
	}
	return []graph.Candidate{{
		ParentID: parent.ID, ChildID: child.ID, Rel: "DERIVED_FROM",
		Confidence: 0.95, Tier: 1, Resolver: "test-fixed-parent", Evidence: map[string]any{},
	}}, nil
}

// TestScanPersistsEdgesCreated backs #90's third fix: edges_created must
// reflect real edges the scan's graph.Engine pass creates, not stay
// permanently 0. Runs two scans over the same two files: the first creates
// the edge (edges_created == 1), the second re-resolves the same pair --
// UpsertMediaEdge refreshes the existing row rather than inserting a new
// one, so edges_created on the second scan must be 0, not another 1.
func TestScanPersistsEdgesCreated(t *testing.T) {
	root := t.TempDir()
	parentPath := filepath.Join(root, "01_parent.jpg")
	childPath := filepath.Join(root, "02_child.jpg")
	writeFile(t, parentPath, "parent content")
	writeFile(t, childPath, "child content")

	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	resolvedParentPath, err := filepath.EvalSymlinks(parentPath)
	if err != nil {
		t.Fatalf("resolve parent path: %v", err)
	}

	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDepsN(t, database, resolvedRoot, locationID, 1, 16)
	deps.Engine = graph.NewEngine(database, nil, testFixedParentResolver{parentPath: resolvedParentPath})
	location := storage.Location{ID: locationID, Name: "test-edges-created", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan (first): %v", err)
	}
	job := waitJobDone(t, database, jobID)
	if job.State != "COMPLETED" {
		t.Fatalf("first scan state = %q, want COMPLETED (last_error=%v)", job.State, job.LastError)
	}
	if job.EdgesCreated != 1 {
		t.Errorf("first scan EdgesCreated = %d, want 1", job.EdgesCreated)
	}

	jobID2, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan (second): %v", err)
	}
	job2 := waitJobDone(t, database, jobID2)
	if job2.State != "COMPLETED" {
		t.Fatalf("second scan state = %q, want COMPLETED (last_error=%v)", job2.State, job2.LastError)
	}
	if job2.EdgesCreated != 0 {
		t.Errorf("second scan EdgesCreated = %d, want 0 (the edge already existed from the first scan)", job2.EdgesCreated)
	}
}

// TestProjectSidecarScanIntegration verifies end-to-end scanner pipeline
// integration with ProjectSidecarResolver, ensuring that scanning a storage
// location containing project sidecars (.dam.json, .edl) automatically resolves
// and persists PROJECT_SIDECAR edges into the database.
func TestProjectSidecarScanIntegration(t *testing.T) {
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("eval symlinks root: %v", err)
	}

	mediaDir := filepath.Join(resolvedRoot, "01_media")
	projDir := filepath.Join(resolvedRoot, "projects")

	if err := os.MkdirAll(mediaDir, 0755); err != nil {
		t.Fatalf("mkdir media: %v", err)
	}
	if err := os.MkdirAll(projDir, 0755); err != nil {
		t.Fatalf("mkdir projects: %v", err)
	}

	mediaPath := filepath.Join(mediaDir, "A001_C001.mov")
	damJsonPath := filepath.Join(projDir, "project.dam.json")
	edlPath := filepath.Join(projDir, "timeline.edl")

	writeFile(t, mediaPath, "raw video payload")
	damJsonContent := `{"version":"1.0","project_name":"Test","media_references":[{"raw_path":"../01_media/A001_C001.mov","role":"media"}]}`
	writeFile(t, damJsonPath, damJsonContent)

	edlContent := "TITLE: TEST\n* FROM CLIP WITH TRANSFER: ../01_media/A001_C001.mov\n"
	writeFile(t, edlPath, edlContent)

	database := openTestDB(t)
	ctx := context.Background()

	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)

	sidecarResolver := graph.NewProjectSidecarResolver(nil)
	deps.Engine = graph.NewEngine(database, nil, sidecarResolver)

	location := storage.Location{
		ID:       locationID,
		Name:     "test-sidecar-scan",
		RootPath: resolvedRoot,
		Tier:     "PROJECTS",
		ReadOnly: false,
	}

	jobID, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}

	job := waitJobDone(t, database, jobID)
	if job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q, want COMPLETED (last_error=%v)", job.State, job.LastError)
	}
	if job.EdgesCreated != 2 {
		t.Fatalf("job.EdgesCreated = %d, want 2 PROJECT_SIDECAR edges (.dam.json and .edl)", job.EdgesCreated)
	}

	// Verify edges in database
	mediaNode, err := database.Reader.GetLiveNodeByPath(ctx, filepath.Join(resolvedRoot, "01_media", "A001_C001.mov"))
	if err != nil {
		t.Fatalf("GetLiveNodeByPath media: %v", err)
	}

	children, err := database.Reader.ListEdgesBySource(ctx, mediaNode.ID)
	if err != nil {
		t.Fatalf("ListEdgesBySource: %v", err)
	}

	if len(children) != 2 {
		t.Fatalf("expected 2 child edges for media node, got %d", len(children))
	}

	for _, edge := range children {
		if edge.RelationshipType != "PROJECT_SIDECAR" || edge.Confidence != 1.00 {
			t.Errorf("unexpected edge properties: %+v", edge)
		}
	}
}

// TestSidecarEdgeRetriedAfterLateMediaCommit backs #169: a project-sidecar
// node committed in an earlier batch than the media node it references
// can't resolve that reference within its own batch -- the target genuinely
// isn't in the DB yet, so ProjectSidecarResolver.resolveReference's lookup
// fails and the candidate is silently dropped (see resolvers.go). Real
// ticker-driven batch timing doesn't reliably reproduce this split (that's
// exactly why TestProjectSidecarScanIntegration alone never pinned it
// down), so this test forces it deterministically: deps.WalkFn emits the
// sidecar record, blocks until it's actually visible in the DB (proof its
// batch's Commit, and so its own first-attempt resolveEdgesForBatch call,
// already ran and already failed to resolve the reference), and only then
// emits the media record. The two can then never land in the same
// drainAndCommit batch. runScan's end-of-scan sidecar retry is what's
// expected to catch the edge that first attempt missed; deleting that
// retry block makes this test fail (job.EdgesCreated stays 0), which is
// what actually distinguishes this test from one that merely re-tests
// resolveNodeEdges/resolveEdgesForBatch's own correctness.
func TestSidecarEdgeRetriedAfterLateMediaCommit(t *testing.T) {
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("eval symlinks root: %v", err)
	}

	mediaDir := filepath.Join(resolvedRoot, "01_media")
	projDir := filepath.Join(resolvedRoot, "projects")
	if err := os.MkdirAll(mediaDir, 0755); err != nil {
		t.Fatalf("mkdir media: %v", err)
	}
	if err := os.MkdirAll(projDir, 0755); err != nil {
		t.Fatalf("mkdir projects: %v", err)
	}

	mediaPath := filepath.Join(mediaDir, "A001_C001.mov")
	damJSONPath := filepath.Join(projDir, "project.dam.json")
	writeFile(t, mediaPath, "raw video payload")
	writeFile(t, damJSONPath, `{"version":"1.0","project_name":"Test","media_references":[{"raw_path":"../01_media/A001_C001.mov","role":"media"}]}`)

	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	deps.Engine = graph.NewEngine(database, nil, graph.NewProjectSidecarResolver(nil))

	deps.WalkFn = func(ctx context.Context, root string, onFile func(indexer.Record) error) error {
		sidecarInfo, err := os.Stat(damJSONPath)
		if err != nil {
			return err
		}
		if err := onFile(indexer.Record{Path: damJSONPath, Size: sidecarInfo.Size(), ModTime: sidecarInfo.ModTime()}); err != nil {
			return err
		}

		deadline := time.Now().Add(5 * time.Second)
		visible := false
		for time.Now().Before(deadline) {
			if _, err := database.Reader.GetLiveNodeByPath(ctx, damJSONPath); err == nil {
				visible = true
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !visible {
			// Fail loudly rather than falling through to emit the media
			// record anyway: silently proceeding here would let both
			// records land in the same drainAndCommit batch, same-batch
			// resolution would succeed independent of the #169 retry fix,
			// and the test would pass without ever forcing the two-batch
			// split it exists to force.
			return fmt.Errorf("sidecar node never became visible in the DB; the two-batch split was not forced")
		}

		mediaInfo, err := os.Stat(mediaPath)
		if err != nil {
			return err
		}
		return onFile(indexer.Record{Path: mediaPath, Size: mediaInfo.Size(), ModTime: mediaInfo.ModTime()})
	}

	location := storage.Location{
		ID: locationID, Name: "test-sidecar-race", RootPath: resolvedRoot,
		Tier: "PROJECTS", ReadOnly: false,
	}

	jobID, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}

	job := waitJobDone(t, database, jobID)
	if job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q, want COMPLETED (last_error=%v)", job.State, job.LastError)
	}
	if job.EdgesCreated != 1 {
		t.Fatalf("job.EdgesCreated = %d, want 1 (the sidecar was committed in an earlier batch than the media node it references)", job.EdgesCreated)
	}

	mediaNode, err := database.Reader.GetLiveNodeByPath(ctx, mediaPath)
	if err != nil {
		t.Fatalf("GetLiveNodeByPath media: %v", err)
	}
	children, err := database.Reader.ListEdgesBySource(ctx, mediaNode.ID)
	if err != nil {
		t.Fatalf("ListEdgesBySource: %v", err)
	}
	if len(children) != 1 || children[0].RelationshipType != "PROJECT_SIDECAR" {
		t.Fatalf("children = %+v, want exactly one PROJECT_SIDECAR edge", children)
	}

	// The sidecar's WalkFn-forced wait shouldn't cost it its liveness: the
	// MISSING sweep compares last_seen_at against the job's startedAt, not
	// against wall-clock time elapsed mid-scan, so the sidecar node (seen
	// and committed well before this scan's sweep runs) must still be
	// ACTIVE, not swept -- GetLiveNodeByPath returns an error for a MISSING
	// node, so this would fail loudly rather than silently passing on a
	// stale edge row (edges are never deleted, so ListEdgesBySource above
	// can't distinguish "live sidecar" from "sidecar swept to MISSING").
	if _, err := database.Reader.GetLiveNodeByPath(ctx, damJSONPath); err != nil {
		t.Errorf("GetLiveNodeByPath sidecar: %v (sidecar should still be ACTIVE, not swept to MISSING)", err)
	}
}

// TestSidecarPartialResolutionRetriedWithoutDoubleCounting backs #169's
// design choice to retry every sidecar path unconditionally, not just the
// ones whose first attempt resolved zero edges (see the comment at the
// runScan retry block in scan.go): a sidecar can reference more than one
// media node, and only some of those references may still be unresolved
// when its own batch runs. This drives a sidecar with two references
// through three forced batches -- media A, then the sidecar (which can
// resolve only the media-A reference), then media B, later -- and asserts
// exactly 2 edges land with no double count of the one that already
// resolved in-batch (ResolveAndCommit's MediaEdgeExists-gated created++ is
// what's supposed to prevent that).
func TestSidecarPartialResolutionRetriedWithoutDoubleCounting(t *testing.T) {
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("eval symlinks root: %v", err)
	}

	mediaDir := filepath.Join(resolvedRoot, "01_media")
	projDir := filepath.Join(resolvedRoot, "projects")
	if err := os.MkdirAll(mediaDir, 0755); err != nil {
		t.Fatalf("mkdir media: %v", err)
	}
	if err := os.MkdirAll(projDir, 0755); err != nil {
		t.Fatalf("mkdir projects: %v", err)
	}

	mediaAPath := filepath.Join(mediaDir, "A001_C001.mov")
	mediaBPath := filepath.Join(mediaDir, "A001_C002.mov")
	damJSONPath := filepath.Join(projDir, "project.dam.json")
	writeFile(t, mediaAPath, "raw video payload A")
	writeFile(t, mediaBPath, "raw video payload B")
	writeFile(t, damJSONPath, `{"version":"1.0","project_name":"Test","media_references":[{"raw_path":"../01_media/A001_C001.mov","role":"media"},{"raw_path":"../01_media/A001_C002.mov","role":"media"}]}`)

	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	deps.Engine = graph.NewEngine(database, nil, graph.NewProjectSidecarResolver(nil))

	waitVisible := func(path string) error {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := database.Reader.GetLiveNodeByPath(ctx, path); err == nil {
				return nil
			}
			time.Sleep(10 * time.Millisecond)
		}
		return fmt.Errorf("%s never became visible in the DB", path)
	}
	emit := func(onFile func(indexer.Record) error, path string) error {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		return onFile(indexer.Record{Path: path, Size: info.Size(), ModTime: info.ModTime()})
	}

	deps.WalkFn = func(ctx context.Context, root string, onFile func(indexer.Record) error) error {
		// Batch 1: media A alone.
		if err := emit(onFile, mediaAPath); err != nil {
			return err
		}
		if err := waitVisible(mediaAPath); err != nil {
			return err
		}

		// Batch 2: the sidecar. Its first-pass resolution can find media A
		// (already committed) but not media B (not committed yet) --
		// resolving exactly one of its two references.
		if err := emit(onFile, damJSONPath); err != nil {
			return err
		}
		if err := waitVisible(damJSONPath); err != nil {
			return err
		}

		// Batch 3: media B, later. Only the end-of-scan retry can resolve
		// the sidecar's second reference against it.
		return emit(onFile, mediaBPath)
	}

	location := storage.Location{
		ID: locationID, Name: "test-sidecar-partial-race", RootPath: resolvedRoot,
		Tier: "PROJECTS", ReadOnly: false,
	}

	jobID, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}

	job := waitJobDone(t, database, jobID)
	if job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q, want COMPLETED (last_error=%v)", job.State, job.LastError)
	}
	if job.EdgesCreated != 2 {
		t.Fatalf("job.EdgesCreated = %d, want 2 (one resolved in-batch against media A, one only via the #169 retry against media B -- no double count of the first)", job.EdgesCreated)
	}

	sidecarNode, err := database.Reader.GetLiveNodeByPath(ctx, damJSONPath)
	if err != nil {
		t.Fatalf("GetLiveNodeByPath sidecar: %v", err)
	}
	parents, err := database.Reader.ListEdgesByTarget(ctx, sidecarNode.ID)
	if err != nil {
		t.Fatalf("ListEdgesByTarget: %v", err)
	}
	if len(parents) != 2 {
		t.Fatalf("parents = %+v, want exactly 2 PROJECT_SIDECAR edges (one per media reference)", parents)
	}
	for _, edge := range parents {
		if edge.RelationshipType != "PROJECT_SIDECAR" || edge.Confidence != 1.00 {
			t.Errorf("unexpected edge properties: %+v", edge)
		}
	}
}

func TestRunScanResolvesXMPSidecar(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	rawPath := filepath.Join(resolvedRoot, "photo.arw")
	if err := os.WriteFile(rawPath, []byte("raw image data"), 0o644); err != nil {
		t.Fatalf("write raw: %v", err)
	}

	xmpPath := filepath.Join(resolvedRoot, "photo.xmp")
	xmpContent := `<x:xmpmeta xmlns:x="adobe:ns:meta/">
		<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
			<rdf:Description rdf:about="" xmlns:crs="http://ns.adobe.com/camera-raw-settings/1.0/"/>
		</rdf:RDF>
	</x:xmpmeta>`
	if err := os.WriteFile(xmpPath, []byte(xmpContent), 0o644); err != nil {
		t.Fatalf("write xmp: %v", err)
	}

	database := openTestDB(t)
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	deps.Engine = graph.NewEngine(database, nil, graph.NewProjectSidecarResolver(nil))

	location := storage.Location{
		ID: locationID, Name: "test-xmp-scan", RootPath: resolvedRoot,
		Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: false,
	}

	jobID, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}

	job := waitJobDone(t, database, jobID)
	if job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q, want COMPLETED (last_error=%v)", job.State, job.LastError)
	}

	rawNode, err := database.Reader.GetLiveNodeByPath(ctx, rawPath)
	if err != nil {
		t.Fatalf("GetLiveNodeByPath raw: %v", err)
	}
	xmpNode, err := database.Reader.GetLiveNodeByPath(ctx, xmpPath)
	if err != nil {
		t.Fatalf("GetLiveNodeByPath xmp: %v", err)
	}

	edges, err := database.Reader.ListEdgesByTarget(ctx, xmpNode.ID)
	if err != nil {
		t.Fatalf("ListEdgesByTarget: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("edges = %+v, want exactly 1 edge pointing to xmp", edges)
	}
	if edges[0].SourceNodeID != rawNode.ID || edges[0].RelationshipType != "PROJECT_SIDECAR" || edges[0].Confidence != 1.00 {
		t.Fatalf("unexpected edge: %+v", edges[0])
	}
}

func TestScanJobCancellation(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.txt"), "alpha")
	writeFile(t, filepath.Join(root, "b.txt"), "bravo")
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	tracker := &ScanTracker{}
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	deps.Tracker = tracker

	started := make(chan struct{})
	deps.WalkFn = func(walkCtx context.Context, _ string, _ func(indexer.Record) error) error {
		close(started)
		<-walkCtx.Done()
		return walkCtx.Err()
	}

	loc := storage.Location{ID: locationID, Name: "cancel-test", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS"}
	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}

	<-started
	if !tracker.Cancel(jobID) {
		t.Fatalf("tracker.Cancel(%d) returned false, want true", jobID)
	}

	job := waitJobDone(t, database, jobID)
	if job.State != "CANCELLED" {
		t.Fatalf("scan job state = %q, want CANCELLED", job.State)
	}
}

func TestReverseLineageRescanOnMasterIngest(t *testing.T) {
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

// A FULL_SCAN used to re-read every byte of every Tier-3 file just to throw
// the result away on the touched branch. With a stored full_hash and an
// unchanged size+mtime the BLAKE3 pass is skipped; a changed mtime still
// recomputes it.
func TestProcessFileSkipsFullHashForUnchangedNodeWithStoredHash(t *testing.T) {
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(resolvedRoot, "master.raw")
	writeFile(t, path, "master bytes for full hash skipping")
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}

	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	deps.FullHashPolicy = "tier3_and_collision"
	location := storage.Location{ID: locationID, Name: "t3", RootPath: resolvedRoot, Tier: "TIER3_MASTER_ARCHIVE"}
	rec := indexer.Record{Path: path, Size: info.Size(), ModTime: info.ModTime()}

	// First pass: nothing indexed yet -> the full hash is computed.
	first, err := processFile(ctx, deps, location, rec, false)
	if err != nil {
		t.Fatal(err)
	}
	if first.FullHash == "" {
		t.Fatal("first pass did not compute a full hash for a Tier-3 file")
	}
	if _, err := Commit(ctx, database, locationID, []Result{*first}, 0); err != nil {
		t.Fatal(err)
	}

	// Second pass: node has a full hash and size+mtime are unchanged.
	second, err := processFile(ctx, deps, location, rec, false)
	if err != nil {
		t.Fatal(err)
	}
	if second.FullHash != "" {
		t.Fatalf("unchanged file was re-hashed (FullHash=%q); the stored hash is still valid", second.FullHash)
	}

	// mtime moved (on disk, and in the fresh record): recompute.
	rec.ModTime = rec.ModTime.Add(time.Hour)
	if err := os.Chtimes(path, rec.ModTime, rec.ModTime); err != nil {
		t.Fatal(err)
	}
	third, err := processFile(ctx, deps, location, rec, false)
	if err != nil {
		t.Fatal(err)
	}
	if third.FullHash == "" {
		t.Fatal("file with a changed mtime must be re-hashed")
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

// A file that grew (or was rewritten) after the walk/watch recorded its
// size+mtime is still being written: its hashes would be for stale bytes, so
// processFile must refuse rather than index them.
func TestProcessFileRefusesFileChangedSinceRecord(t *testing.T) {
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(resolvedRoot, "growing.mov")
	writeFile(t, path, "first chunk")
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	rec := indexer.Record{Path: path, Size: info.Size(), ModTime: info.ModTime()}

	database := openTestDB(t)
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	loc := storage.Location{ID: locationID, Name: "grow", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS"}

	if _, err := processFile(context.Background(), deps, loc, rec, false); err != nil {
		t.Fatalf("stable file: %v", err)
	}
	// The copy continues after the record was taken.
	writeFile(t, path, "first chunk plus a lot more bytes")
	if _, err := processFile(context.Background(), deps, loc, rec, false); !errors.Is(err, ErrFileChangedDuringHash) {
		t.Fatalf("grown file: err = %v, want ErrFileChangedDuringHash", err)
	}
}

// TestScanVideoCaptureTimeAndOverwriteOnDiffer covers both pipeline acceptance
// criteria for video capture time:
//  1. Scanning a video through RunScan -> Commit with a fake exiftool row sets
//     media_nodes.captured_at_unix and persists internal:capture_time_source
//     under source='internal' in node_metadata.
//  2. A node scanned earlier with NULL captured_at_unix gets it filled (along
//     with internal:capture_time_source) on the next scan pass via
//     overwrite-on-differ.
func TestScanVideoCaptureTimeAndOverwriteOnDiffer(t *testing.T) {
	binDir := t.TempDir()
	jsonPath := filepath.Join(binDir, "exiftool.json")
	exiftoolScript := filepath.Join(binDir, "exiftool")
	scriptBody := "#!/bin/sh\ncat \"" + jsonPath + "\"\n"
	if err := os.WriteFile(exiftoolScript, []byte(scriptBody), 0o755); err != nil {
		t.Fatalf("write fake exiftool: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	videoPath := filepath.Join(resolvedRoot, "DJI_20260812162000_0038_D.MP4")
	writeFile(t, videoPath, "fake mp4 payload")

	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	deps.Prober = probe.New()
	if !deps.Prober.HasExiftool() {
		t.Fatal("expected fake exiftool on PATH")
	}
	location := storage.Location{ID: locationID, Name: "video-scan", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	// Pass 1: zero QuickTime:CreateDate -> captured_at_unix must remain NULL.
	if err := os.WriteFile(jsonPath, []byte(`[{"QuickTime:CreateDate":"0000:00:00 00:00:00"}]`), 0o644); err != nil {
		t.Fatalf("write pass-1 exiftool json: %v", err)
	}
	job1, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan pass 1: %v", err)
	}
	if res := waitJobDone(t, database, job1); res.State != "COMPLETED" {
		t.Fatalf("pass 1 state = %q, want COMPLETED (err=%v)", res.State, res.LastError)
	}

	node, err := database.Reader.GetLiveNodeByPath(ctx, videoPath)
	if err != nil {
		t.Fatalf("GetLiveNodeByPath pass 1: %v", err)
	}
	if node.CapturedAtUnix.Valid {
		t.Fatalf("pass 1 captured_at_unix = %+v, want NULL", node.CapturedAtUnix)
	}

	// Pass 2: valid QuickTime:CreateDate -> overwrite-on-differ fills both
	// captured_at_unix and node_metadata(internal:capture_time_source).
	if err := os.WriteFile(jsonPath, []byte(`[{"QuickTime:CreateDate":"2026:08:12 08:20:00","QuickTime:Encoder":"DJI NEO2"}]`), 0o644); err != nil {
		t.Fatalf("write pass-2 exiftool json: %v", err)
	}
	job2, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan pass 2: %v", err)
	}
	if res := waitJobDone(t, database, job2); res.State != "COMPLETED" {
		t.Fatalf("pass 2 state = %q, want COMPLETED (err=%v)", res.State, res.LastError)
	}

	node, err = database.Reader.GetLiveNodeByPath(ctx, videoPath)
	if err != nil {
		t.Fatalf("GetLiveNodeByPath pass 2: %v", err)
	}
	wantUnix := time.Date(2026, 8, 12, 8, 20, 0, 0, time.UTC).Unix()
	if !node.CapturedAtUnix.Valid || node.CapturedAtUnix.Int64 != wantUnix {
		t.Fatalf("pass 2 captured_at_unix = %+v, want %d", node.CapturedAtUnix, wantUnix)
	}

	meta, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	foundSource := ""
	for _, m := range meta {
		if m.Source == "internal" && m.Key == "internal:capture_time_source" {
			foundSource = m.Value
		}
	}
	if foundSource != probe.CaptureSourceQuickTimeUTC {
		t.Errorf("internal:capture_time_source = %q, want %q", foundSource, probe.CaptureSourceQuickTimeUTC)
	}
}

func TestVideoPerceptualHashInScan(t *testing.T) {
	ffmpeg := requireTool(t, "ffmpeg")
	requireTool(t, "ffprobe")

	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir()
	origPath := filepath.Join(root, "clip.mp4")
	reencPath := filepath.Join(root, "clip_reencoded.mp4")

	gen := exec.Command(ffmpeg, "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=size=320x240:rate=10:duration=2",
		"-pix_fmt", "yuv420p", origPath,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg generate clip.mp4: %v (%s)", err, string(out))
	}

	reenc := exec.Command(ffmpeg, "-v", "error", "-y",
		"-i", origPath,
		"-c:v", "libx264", "-crf", "28", "-preset", "ultrafast",
		"-pix_fmt", "yuv420p", reencPath,
	)
	if out, err := reenc.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg re-encode clip_reencoded.mp4: %v (%s)", err, string(out))
	}

	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	loc := storage.Location{ID: locationID, Name: "test-video-phash", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q (last_error=%v)", job.State, job.LastError)
	}

	origNode := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "clip.mp4"))
	reencNode := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "clip_reencoded.mp4"))
	if !origNode.Phash.Valid || origNode.Phash.Int64 == 0 {
		t.Fatalf("origNode.Phash = %+v, want valid non-zero pHash", origNode.Phash)
	}
	if !reencNode.Phash.Valid || reencNode.Phash.Int64 == 0 {
		t.Fatalf("reencNode.Phash = %+v, want valid non-zero pHash", reencNode.Phash)
	}

	dist := hashing.HammingDistance(origNode.Phash.Int64, reencNode.Phash.Int64)
	if dist > 10 {
		t.Errorf("HammingDistance(orig, reencoded) = %d, want <= 10", dist)
	}

	meta, err := database.Reader.ListNodeMetadata(ctx, origNode.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	var phashSource string
	for _, m := range meta {
		if m.Source == "internal" && m.Key == probe.PHashSourceMetadataKey {
			phashSource = m.Value
		}
	}
	if !strings.HasPrefix(phashSource, "video_frame@") {
		t.Errorf("%s = %q, want prefix video_frame@", probe.PHashSourceMetadataKey, phashSource)
	}
}

func TestVideoPerceptualHashSkipsUnchangedOnRescan(t *testing.T) {
	ffmpeg := requireTool(t, "ffmpeg")

	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir()
	videoPath := filepath.Join(root, "clip.mp4")
	gen := exec.Command(ffmpeg, "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=size=320x240:rate=10:duration=2",
		"-pix_fmt", "yuv420p", videoPath,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg generate clip.mp4: %v (%s)", err, string(out))
	}

	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	loc := storage.Location{ID: locationID, Name: "test-video-phash-rescan", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	// Pass 1: initial full scan computes the video pHash.
	job1, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan pass 1: %v", err)
	}
	if job := waitJobDone(t, database, job1); job.State != "COMPLETED" {
		t.Fatalf("pass 1 state = %q (last_error=%v)", job.State, job.LastError)
	}

	node1 := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "clip.mp4"))
	if !node1.Phash.Valid {
		t.Fatal("pass 1 node.Phash.Valid = false, want true")
	}

	// Pass 2: full scan with a fake ffmpeg on PATH that records any invocation.
	// Because the file is unchanged, processFile must skip ExtractVideoPHash.
	fakeBin := t.TempDir()
	marker := filepath.Join(fakeBin, "ffmpeg-called")
	fakeFFmpeg := filepath.Join(fakeBin, "ffmpeg")
	script := fmt.Sprintf("#!/bin/sh\ntouch %q\nexit 1\n", marker)
	if err := os.WriteFile(fakeFFmpeg, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("PATH", fakeBin)
	deps.Prober = probe.New()

	job2, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan pass 2: %v", err)
	}
	if job := waitJobDone(t, database, job2); job.State != "COMPLETED" {
		t.Fatalf("pass 2 state = %q (last_error=%v)", job.State, job.LastError)
	}

	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("fake ffmpeg was invoked on unchanged video rescan (marker stat err=%v)", err)
	}

	node2 := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "clip.mp4"))
	if !node2.Phash.Valid || node2.Phash.Int64 != node1.Phash.Int64 {
		t.Errorf("pass 2 Phash = %+v, want %+v", node2.Phash, node1.Phash)
	}
}

func TestVideoPerceptualHashUnavailableSkipsRescan(t *testing.T) {
	ffmpeg := requireTool(t, "ffmpeg")

	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir()
	videoPath := filepath.Join(root, "black.mp4")
	gen := exec.Command(ffmpeg, "-v", "error", "-y",
		"-f", "lavfi", "-i", "color=c=black:size=64x64:rate=10:duration=2",
		"-pix_fmt", "yuv420p", videoPath,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg generate black.mp4: %v (%s)", err, string(out))
	}

	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	loc := storage.Location{ID: locationID, Name: "test-video-phash-unavail", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	// Pass 1: uniform-only video yields no pHash and records unavailable marker.
	job1, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan pass 1: %v", err)
	}
	if job := waitJobDone(t, database, job1); job.State != "COMPLETED" {
		t.Fatalf("pass 1 state = %q (last_error=%v)", job.State, job.LastError)
	}

	node1 := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "black.mp4"))
	if node1.Phash.Valid {
		t.Fatalf("pass 1 node.Phash.Valid = true (%d), want false for uniform black video", node1.Phash.Int64)
	}
	src, err := database.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{
		NodeID: node1.ID,
		Source: "internal",
		Key:    probe.PHashSourceMetadataKey,
	})
	if err != nil {
		t.Fatalf("GetNodeMetadataValue: %v", err)
	}
	if src != probe.PHashSourceUnavailable {
		t.Errorf("%s = %q, want %q", probe.PHashSourceMetadataKey, src, probe.PHashSourceUnavailable)
	}

	// Pass 2: unchanged size/mtime must not re-invoke ffmpeg.
	fakeBin := t.TempDir()
	marker := filepath.Join(fakeBin, "ffmpeg-called")
	fakeFFmpeg := filepath.Join(fakeBin, "ffmpeg")
	script := fmt.Sprintf("#!/bin/sh\ntouch %q\nexit 1\n", marker)
	if err := os.WriteFile(fakeFFmpeg, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("PATH", fakeBin)
	deps.Prober = probe.New()

	job2, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan pass 2: %v", err)
	}
	if job := waitJobDone(t, database, job2); job.State != "COMPLETED" {
		t.Fatalf("pass 2 state = %q (last_error=%v)", job.State, job.LastError)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("fake ffmpeg was invoked on unchanged unavailable video rescan (marker stat err=%v)", err)
	}
}

func TestManifestScannedBeforeMasterLinkedAcrossPasses(t *testing.T) {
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

	engine := graph.NewEngine(database, nil, graph.NewProjectSidecarResolver(nil))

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
		res.CapturedAt = &capturedAt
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
