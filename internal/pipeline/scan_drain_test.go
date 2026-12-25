package pipeline

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/testutil"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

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
	// Serial: relies on sleeps and wall-clock limits.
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
	// Taken here: Timeout may call t.Fatal, which the walk goroutine must not.
	gateTimeout := testutil.Timeout(t, 15*time.Second)
	deps.WalkFn = func(_ context.Context, _ string, onFile func(indexer.Record) error, _ func(string, bool, error)) error {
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
			deadline := time.Now().Add(gateTimeout)
			committed := false
			for time.Now().Before(deadline) {
				if job, err := database.Reader.GetScanJob(context.Background(), jobID); err == nil && job.FilesHashed > 0 {
					committed = true
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if !committed {
				return fmt.Errorf("no batch was committed within %s while the walk was still in progress -- drainAndCommit is not running concurrently with the walk", gateTimeout)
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

	job := waitJobDoneWithin(t, database, jobID, testutil.Timeout(t, 30*time.Second))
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
	// Serial: asserts against a wall-clock limit.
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
	deps.WalkFn = func(_ context.Context, _ string, onFile func(indexer.Record) error, _ func(string, bool, error)) error {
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
	t.Parallel()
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
	deps.WalkFn = func(_ context.Context, _ string, onFile func(indexer.Record) error, _ func(string, bool, error)) error {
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
	t.Parallel()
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
	t.Parallel()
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

	deps.WalkFn = func(_ context.Context, _ string, onFile func(indexer.Record) error, _ func(string, bool, error)) error {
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
	// Serial: asserts against a wall-clock limit.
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

	deps.WalkFn = func(_ context.Context, _ string, onFile func(indexer.Record) error, _ func(string, bool, error)) error {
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
	t.Parallel()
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
	// Serial: relies on sleeps and wall-clock limits.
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
	t.Parallel()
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
