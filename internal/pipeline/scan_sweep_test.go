package pipeline

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	job2 := waitJobDone(t, database, jobID2)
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
	t.Parallel()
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

	deps.WalkFn = func(ctx context.Context, root string, onFile func(indexer.Record) error, _ func(string, bool, error)) error {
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
	t.Parallel()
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
	deps.WalkFn = func(ctx context.Context, root string, onFile func(indexer.Record) error, _ func(string, bool, error)) error {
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
	t.Parallel()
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
