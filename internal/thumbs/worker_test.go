package thumbs

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

func openWorkerTestDB(t *testing.T) *db.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "thumbs-worker.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return database
}

func seedTestLocation(t *testing.T, database *db.DB, rootPath string) int64 {
	t.Helper()
	return seedTestLocationTier(t, database, rootPath, "PROJECTS")
}

func seedTestLocationTier(t *testing.T, database *db.DB, rootPath, tier string) int64 {
	t.Helper()
	var id int64
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "worker-test-" + tier, RootPath: rootPath, Tier: tier,
		})
		id = loc.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}
	return id
}

func seedTestNode(t *testing.T, database *db.DB, locationID int64, uuidSuffix, path string) sqlcgen.MediaNode {
	t.Helper()
	var node sqlcgen.MediaNode
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		node, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          "0198abcd-1234-7000-8000-0000000000" + uuidSuffix,
			StorageLocationID: locationID,
			FilePath:          path,
			FileName:          filepath.Base(path),
			FileExt:           "png",
			IndexingStatus:    "INDEXED_SHALLOW",
			GraphStatus:       "UNLINKED",
			LifecycleState:    "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed node %s: %v", path, err)
	}
	return node
}

func writeWorkerTestPNG(t *testing.T, path string) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 200, 100))
	for x := 0; x < 200; x++ {
		for y := 0; y < 100; y++ {
			img.Set(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 100, A: 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	defer func() { _ = f.Close() }()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
}

func TestWorkerProcessPendingGeneratesReady(t *testing.T) {
	database := openWorkerTestDB(t)
	locDir := t.TempDir()
	locationID := seedTestLocation(t, database, locDir)

	imgPath := filepath.Join(locDir, "photo.png")
	writeWorkerTestPNG(t, imgPath)
	node := seedTestNode(t, database, locationID, "01", imgPath)

	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	w := NewWorker(database, cache, nil)

	stats, err := w.ProcessPending(context.Background())
	if err != nil {
		t.Fatalf("ProcessPending: %v", err)
	}
	if stats.Generated != 1 {
		t.Errorf("stats.Generated = %d, want 1", stats.Generated)
	}

	got, err := database.Reader.GetMediaNodeByID(context.Background(), node.ID)
	if err != nil {
		t.Fatalf("GetMediaNodeByID: %v", err)
	}
	if got.ThumbState != "READY" {
		t.Errorf("thumb_state = %q, want READY", got.ThumbState)
	}
	if got.ThumbAttempts != 0 {
		t.Errorf("thumb_attempts = %d, want 0", got.ThumbAttempts)
	}
	if _, err := os.Stat(cache.Path(node.NodeUuid)); err != nil {
		t.Errorf("thumbnail file not written: %v", err)
	}
}

// TestWorkerProcessPendingSkipsTier0LocalStaging is the regression test for
// #231: ListPendingThumbnails must never claim a PENDING node on a
// TIER0_LOCAL_STAGING location, since the server has no guarantee those
// bytes are locally readable (a future offline-ingest agent may record such
// a node before its bytes have synced anywhere server-visible). An
// equivalent node on a normal (server-readable) tier in the same pass must
// still be claimed, so this also proves the exclusion is tier-scoped, not a
// global regression that stops the worker from claiming anything.
func TestWorkerProcessPendingSkipsTier0LocalStaging(t *testing.T) {
	database := openWorkerTestDB(t)

	stagingDir := t.TempDir()
	stagingLocationID := seedTestLocationTier(t, database, stagingDir, "TIER0_LOCAL_STAGING")
	stagingImgPath := filepath.Join(stagingDir, "staging.png")
	writeWorkerTestPNG(t, stagingImgPath)
	stagingNode := seedTestNode(t, database, stagingLocationID, "06", stagingImgPath)

	activeDir := t.TempDir()
	activeLocationID := seedTestLocation(t, database, activeDir) // PROJECTS tier
	activeImgPath := filepath.Join(activeDir, "active.png")
	writeWorkerTestPNG(t, activeImgPath)
	activeNode := seedTestNode(t, database, activeLocationID, "07", activeImgPath)

	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	w := NewWorker(database, cache, nil)

	stats, err := w.ProcessPending(context.Background())
	if err != nil {
		t.Fatalf("ProcessPending: %v", err)
	}
	// Only the non-staging node should have been claimed and generated.
	if stats.Generated != 1 {
		t.Errorf("stats.Generated = %d, want 1 (only the non-TIER0 node claimed)", stats.Generated)
	}

	gotStaging, err := database.Reader.GetMediaNodeByID(context.Background(), stagingNode.ID)
	if err != nil {
		t.Fatalf("GetMediaNodeByID(staging): %v", err)
	}
	if gotStaging.ThumbState != "PENDING" {
		t.Errorf("staging node thumb_state = %q, want unchanged PENDING (must never be claimed)", gotStaging.ThumbState)
	}
	if gotStaging.ThumbAttempts != 0 {
		t.Errorf("staging node thumb_attempts = %d, want 0 (never attempted)", gotStaging.ThumbAttempts)
	}
	if _, err := os.Stat(cache.Path(stagingNode.NodeUuid)); err == nil {
		t.Error("thumbnail file was written for a TIER0_LOCAL_STAGING node")
	}

	gotActive, err := database.Reader.GetMediaNodeByID(context.Background(), activeNode.ID)
	if err != nil {
		t.Fatalf("GetMediaNodeByID(active): %v", err)
	}
	if gotActive.ThumbState != "READY" {
		t.Errorf("active node thumb_state = %q, want READY", gotActive.ThumbState)
	}

	// A second pass must still leave the staging node untouched -- proving
	// this isn't a one-time ordering fluke but a durable exclusion (the
	// node's thumb_attempts never advances toward the retry bound at all,
	// unlike TestWorkerProcessPendingFailedIncrementsAttempts).
	if _, err := w.ProcessPending(context.Background()); err != nil {
		t.Fatalf("ProcessPending (second pass): %v", err)
	}
	gotStagingAgain, err := database.Reader.GetMediaNodeByID(context.Background(), stagingNode.ID)
	if err != nil {
		t.Fatalf("GetMediaNodeByID(staging, second pass): %v", err)
	}
	if gotStagingAgain.ThumbState != "PENDING" || gotStagingAgain.ThumbAttempts != 0 {
		t.Errorf("staging node after second pass = state %q attempts %d, want PENDING/0 (never claimed or retried)",
			gotStagingAgain.ThumbState, gotStagingAgain.ThumbAttempts)
	}
}

func TestWorkerProcessPendingUnsupported(t *testing.T) {
	database := openWorkerTestDB(t)
	locDir := t.TempDir()
	locationID := seedTestLocation(t, database, locDir)

	textPath := filepath.Join(locDir, "notes.txt")
	if err := os.WriteFile(textPath, []byte("not an image"), 0o644); err != nil {
		t.Fatalf("write text file: %v", err)
	}
	node := seedTestNode(t, database, locationID, "02", textPath)

	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	w := NewWorker(database, cache, nil)

	stats, err := w.ProcessPending(context.Background())
	if err != nil {
		t.Fatalf("ProcessPending: %v", err)
	}
	if stats.Unsupported != 1 {
		t.Errorf("stats.Unsupported = %d, want 1", stats.Unsupported)
	}

	got, err := database.Reader.GetMediaNodeByID(context.Background(), node.ID)
	if err != nil {
		t.Fatalf("GetMediaNodeByID: %v", err)
	}
	if got.ThumbState != "UNSUPPORTED" {
		t.Errorf("thumb_state = %q, want UNSUPPORTED", got.ThumbState)
	}
}

// A failed generation must be RETRIED up to the attempt bound, not become
// terminal after one transient I/O error: the claim query only selects
// PENDING rows, so a node parked in FAILED on its first failure never reached
// the retry bound at all. Failures below the bound go back to PENDING with the
// count incremented; only the bound-reaching failure is terminal FAILED.
func TestWorkerProcessPendingFailedRetriesUntilBound(t *testing.T) {
	database := openWorkerTestDB(t)
	locDir := t.TempDir()
	locationID := seedTestLocation(t, database, locDir)

	// A path under the seeded location that never actually exists on disk --
	// Generate's guard.OpenRead fails with a real I/O error, distinct from
	// ErrUnsupported (see cache_test.go's TestCacheGenerateMissingFile).
	missingPath := filepath.Join(locDir, "vanished.png")
	node := seedTestNode(t, database, locationID, "03", missingPath)

	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	w := NewWorker(database, cache, nil)

	get := func() sqlcgen.MediaNode {
		t.Helper()
		got, err := database.Reader.GetMediaNodeByID(context.Background(), node.ID)
		if err != nil {
			t.Fatalf("GetMediaNodeByID: %v", err)
		}
		return got
	}

	for attempt := 1; attempt < DefaultMaxAttempts; attempt++ {
		stats, err := w.ProcessPending(context.Background())
		if err != nil {
			t.Fatalf("ProcessPending (attempt %d): %v", attempt, err)
		}
		if stats.Failed != 1 {
			t.Fatalf("attempt %d: stats.Failed = %d, want 1", attempt, stats.Failed)
		}
		got := get()
		if got.ThumbState != "PENDING" || got.ThumbAttempts != int64(attempt) {
			t.Fatalf("after attempt %d: thumb_state=%q attempts=%d, want PENDING/%d (still retryable)", attempt, got.ThumbState, got.ThumbAttempts, attempt)
		}
	}

	// The bound-reaching failure is terminal.
	if _, err := w.ProcessPending(context.Background()); err != nil {
		t.Fatalf("ProcessPending (final attempt): %v", err)
	}
	got := get()
	if got.ThumbState != "FAILED" || got.ThumbAttempts != int64(DefaultMaxAttempts) {
		t.Fatalf("after final attempt: thumb_state=%q attempts=%d, want FAILED/%d", got.ThumbState, got.ThumbAttempts, DefaultMaxAttempts)
	}
	stats, err := w.ProcessPending(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Generated+stats.Unsupported+stats.Failed != 0 {
		t.Fatalf("a terminally FAILED node was claimed again: %+v", stats)
	}
}

func TestWorkerProcessPendingRespectsMaxAttempts(t *testing.T) {
	database := openWorkerTestDB(t)
	locDir := t.TempDir()
	locationID := seedTestLocation(t, database, locDir)

	missingPath := filepath.Join(locDir, "vanished.png")
	node := seedTestNode(t, database, locationID, "04", missingPath)

	// Push thumb_attempts to the bound directly via SetThumbState -- what a
	// prior FAILED pass would have left behind.
	if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.SetThumbState(context.Background(), sqlcgen.SetThumbStateParams{
			ID: node.ID, ThumbState: "PENDING", ThumbAttempts: DefaultMaxAttempts,
		})
	}); err != nil {
		t.Fatalf("pre-set thumb_attempts: %v", err)
	}

	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	w := NewWorker(database, cache, nil)

	stats, err := w.ProcessPending(context.Background())
	if err != nil {
		t.Fatalf("ProcessPending: %v", err)
	}
	if stats.Generated+stats.Unsupported+stats.Failed != 0 {
		t.Errorf("stats = %+v, want a node at the retry bound to be excluded entirely", stats)
	}

	got, err := database.Reader.GetMediaNodeByID(context.Background(), node.ID)
	if err != nil {
		t.Fatalf("GetMediaNodeByID: %v", err)
	}
	if got.ThumbState != "PENDING" {
		t.Errorf("thumb_state = %q, want unchanged PENDING", got.ThumbState)
	}
}

func TestWorkerProcessPendingBatchConcurrent(t *testing.T) {
	database := openWorkerTestDB(t)
	locDir := t.TempDir()
	locationID := seedTestLocation(t, database, locDir)

	const n = 12
	for i := 0; i < n; i++ {
		imgPath := filepath.Join(locDir, fmt.Sprintf("photo-%02d.png", i))
		writeWorkerTestPNG(t, imgPath)
		seedTestNode(t, database, locationID, fmt.Sprintf("%02d", 10+i), imgPath)
	}

	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	// Deliberately fewer goroutines than nodes, so the semaphore actually
	// bounds concurrency rather than every node running at once.
	w := NewWorker(database, cache, nil, WithConcurrency(3), WithBatchSize(n))

	stats, err := w.ProcessPending(context.Background())
	if err != nil {
		t.Fatalf("ProcessPending: %v", err)
	}
	if stats.Generated != n {
		t.Errorf("stats.Generated = %d, want %d (no result lost across concurrent goroutines)", stats.Generated, n)
	}
}

func TestWorkerNudgeCalledOnChange(t *testing.T) {
	database := openWorkerTestDB(t)
	locDir := t.TempDir()
	locationID := seedTestLocation(t, database, locDir)

	imgPath := filepath.Join(locDir, "photo.png")
	writeWorkerTestPNG(t, imgPath)
	seedTestNode(t, database, locationID, "05", imgPath)

	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	nudged := false
	w := NewWorker(database, cache, nil, WithNudge(func() { nudged = true }))

	if _, err := w.ProcessPending(context.Background()); err != nil {
		t.Fatalf("ProcessPending: %v", err)
	}
	if !nudged {
		t.Error("nudge was not called after a pass that changed thumb_state")
	}
}

func TestWorkerNudgeNotCalledWhenNothingPending(t *testing.T) {
	database := openWorkerTestDB(t)
	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	nudged := false
	w := NewWorker(database, cache, nil, WithNudge(func() { nudged = true }))

	if _, err := w.ProcessPending(context.Background()); err != nil {
		t.Fatalf("ProcessPending: %v", err)
	}
	if nudged {
		t.Error("nudge was called even though nothing was pending")
	}
}

func TestWorkerStartWait(t *testing.T) {
	database := openWorkerTestDB(t)
	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	w := NewWorker(database, cache, nil)

	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx, 10*time.Millisecond)
	cancel()

	done := make(chan struct{})
	go func() {
		w.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Wait() did not return within 5s of ctx cancellation")
	}
}

// neverTicker is a newTicker seam whose channel never fires, so any work a
// test observes through Start/run happened without waiting for a tick.
func neverTicker(time.Duration) (<-chan time.Time, func()) {
	return make(chan time.Time), func() {}
}

// TestWorkerRunDrainsBacklogWithoutTick is the regression test for #728:
// a full batch must be followed straight away by the next pass, not by an
// idle interval, so a backlog larger than one batch drains on its own.
func TestWorkerRunDrainsBacklogWithoutTick(t *testing.T) {
	database := openWorkerTestDB(t)
	locDir := t.TempDir()
	locationID := seedTestLocation(t, database, locDir)

	const n = 50
	nodes := make([]sqlcgen.MediaNode, 0, n)
	for i := 0; i < n; i++ {
		imgPath := filepath.Join(locDir, fmt.Sprintf("photo-%02d.png", i))
		writeWorkerTestPNG(t, imgPath)
		nodes = append(nodes, seedTestNode(t, database, locationID, fmt.Sprintf("%02d", i), imgPath))
	}

	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	w := NewWorker(database, cache, nil, WithBatchSize(20))
	w.newTicker = neverTicker
	var mu sync.Mutex
	var claimed []int
	w.pass = func(ctx context.Context) (Stats, error) {
		stats, err := w.ProcessPending(ctx)
		mu.Lock()
		claimed = append(claimed, stats.Claimed)
		mu.Unlock()
		return stats, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx, time.Hour)
	t.Cleanup(func() { cancel(); w.Wait() })

	deadline := time.Now().Add(30 * time.Second)
	for {
		mu.Lock()
		passes := len(claimed)
		mu.Unlock()
		if passes >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d passes ran within 30s with no tick; want 3 back to back", passes)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	w.Wait()

	if want := []int{20, 20, 10}; fmt.Sprint(claimed) != fmt.Sprint(want) {
		t.Errorf("claimed per pass = %v, want %v (a short batch ends the drain)", claimed, want)
	}
	for _, node := range nodes {
		got, err := database.Reader.GetMediaNodeByID(context.Background(), node.ID)
		if err != nil {
			t.Fatalf("GetMediaNodeByID: %v", err)
		}
		if got.ThumbState != "READY" {
			t.Errorf("node %d thumb_state = %q, want READY", node.ID, got.ThumbState)
		}
	}
}

// TestWorkerRunErrorWaitsForTick: a pass that errors must not be retried
// until the next tick, even when it reports a full batch, so a persistent
// DB error never turns into a hot loop.
func TestWorkerRunErrorWaitsForTick(t *testing.T) {
	database := openWorkerTestDB(t)
	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	w := NewWorker(database, cache, nil, WithBatchSize(20))

	tick := make(chan time.Time)
	w.newTicker = func(time.Duration) (<-chan time.Time, func()) { return tick, func() {} }
	calls := make(chan struct{}, 10)
	w.pass = func(context.Context) (Stats, error) {
		calls <- struct{}{}
		return Stats{Claimed: 20}, errors.New("database is locked")
	}

	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx, time.Hour)
	t.Cleanup(func() { cancel(); w.Wait() })

	waitCall := func(what string) {
		t.Helper()
		select {
		case <-calls:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: pass did not run", what)
		}
	}
	expectNoCall := func(what string) {
		t.Helper()
		select {
		case <-calls:
			t.Fatalf("%s: pass ran again without a tick", what)
		case <-time.After(100 * time.Millisecond):
		}
	}

	waitCall("startup")
	expectNoCall("after the failed startup pass")
	tick <- time.Now()
	waitCall("first tick")
	expectNoCall("after the failed tick pass")
}

// TestWorkerRunCancelStopsBetweenPasses: cancelling ctx during a pass that
// claimed a full batch stops the drain before the next back-to-back pass.
func TestWorkerRunCancelStopsBetweenPasses(t *testing.T) {
	database := openWorkerTestDB(t)
	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	w := NewWorker(database, cache, nil, WithBatchSize(20))
	w.newTicker = neverTicker

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	w.pass = func(context.Context) (Stats, error) {
		calls.Add(1)
		cancel()
		return Stats{Claimed: 20, Generated: 20}, nil
	}

	w.Start(ctx, time.Hour)
	done := make(chan struct{})
	go func() {
		w.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("run did not return within 5s of ctx cancellation")
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("passes = %d, want 1 (no pass after cancellation)", got)
	}
}

// TestWorkerRunNoProgressWaitsForTick: a full batch in which no node
// changed state (every DB write failed) would be claimed again unchanged,
// so it must wait for the next tick rather than loop straight back.
func TestWorkerRunNoProgressWaitsForTick(t *testing.T) {
	database := openWorkerTestDB(t)
	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	w := NewWorker(database, cache, nil, WithBatchSize(20))
	w.newTicker = neverTicker

	var calls atomic.Int32
	w.pass = func(context.Context) (Stats, error) {
		calls.Add(1)
		return Stats{Claimed: 20}, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx, time.Hour)
	time.Sleep(100 * time.Millisecond)
	cancel()
	w.Wait()
	if got := calls.Load(); got != 1 {
		t.Errorf("passes = %d, want 1 (a pass that changed nothing ends the drain)", got)
	}
}

// TestWorkerRunRetryableFailuresWaitForTick: a full batch whose nodes all
// failed below the retry bound went back to PENDING and would be claimed
// again unchanged, so the drain must wait for the next tick rather than
// spend every attempt back to back and make a transient error terminal.
func TestWorkerRunRetryableFailuresWaitForTick(t *testing.T) {
	database := openWorkerTestDB(t)
	locDir := t.TempDir()
	locationID := seedTestLocation(t, database, locDir)

	const n = 20
	nodes := make([]sqlcgen.MediaNode, 0, n)
	for i := 0; i < n; i++ {
		// Never written: every Generate fails with a not-exist error.
		missing := filepath.Join(locDir, fmt.Sprintf("missing-%02d.png", i))
		nodes = append(nodes, seedTestNode(t, database, locationID, fmt.Sprintf("%02d", i), missing))
	}

	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	w := NewWorker(database, cache, nil, WithBatchSize(n))
	w.newTicker = neverTicker
	var mu sync.Mutex
	var passes []Stats
	w.pass = func(ctx context.Context) (Stats, error) {
		stats, err := w.ProcessPending(ctx)
		mu.Lock()
		passes = append(passes, stats)
		mu.Unlock()
		return stats, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx, time.Hour)
	t.Cleanup(func() { cancel(); w.Wait() })

	deadline := time.Now().Add(30 * time.Second)
	for {
		mu.Lock()
		got := len(passes)
		mu.Unlock()
		if got >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("startup pass did not run within 30s")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Give a (wrong) back-to-back pass time to show up before stopping.
	time.Sleep(200 * time.Millisecond)
	cancel()
	w.Wait()

	if len(passes) != 1 {
		t.Fatalf("passes = %d, want 1 (retryable failures wait for the tick)", len(passes))
	}
	if s := passes[0]; s.Claimed != n || s.Failed != n || s.Retrying != n {
		t.Errorf("stats = %+v, want Claimed/Failed/Retrying = %d", s, n)
	}
	for _, node := range nodes {
		got, err := database.Reader.GetMediaNodeByID(context.Background(), node.ID)
		if err != nil {
			t.Fatalf("GetMediaNodeByID: %v", err)
		}
		if got.ThumbState != "PENDING" || got.ThumbAttempts != 1 {
			t.Errorf("node %d = %s/%d attempts, want PENDING/1", node.ID, got.ThumbState, got.ThumbAttempts)
		}
	}
}

// TestWorkerRunMixedRetryableFailureWaitsForTick: a full batch that is
// mostly healthy but holds one failure below the retry bound must still end
// the drain. That node went back to PENDING with the lowest id, so the next
// back-to-back pass would claim it again straight away and burn every
// attempt within one drain.
func TestWorkerRunMixedRetryableFailureWaitsForTick(t *testing.T) {
	database := openWorkerTestDB(t)
	locDir := t.TempDir()
	locationID := seedTestLocation(t, database, locDir)

	// Seeded first, so it has the lowest id and sorts into every batch.
	missing := seedTestNode(t, database, locationID, "00", filepath.Join(locDir, "missing.png"))
	const healthy = 24
	nodes := make([]sqlcgen.MediaNode, 0, healthy)
	for i := 1; i <= healthy; i++ {
		imgPath := filepath.Join(locDir, fmt.Sprintf("photo-%02d.png", i))
		writeWorkerTestPNG(t, imgPath)
		nodes = append(nodes, seedTestNode(t, database, locationID, fmt.Sprintf("%02d", i), imgPath))
	}

	const batch = 20
	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	w := NewWorker(database, cache, nil, WithBatchSize(batch))
	w.newTicker = neverTicker
	var mu sync.Mutex
	var passes []Stats
	w.pass = func(ctx context.Context) (Stats, error) {
		stats, err := w.ProcessPending(ctx)
		mu.Lock()
		passes = append(passes, stats)
		mu.Unlock()
		return stats, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx, time.Hour)
	t.Cleanup(func() { cancel(); w.Wait() })

	deadline := time.Now().Add(30 * time.Second)
	for {
		mu.Lock()
		got := len(passes)
		mu.Unlock()
		if got >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("startup pass did not run within 30s")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Give a (wrong) back-to-back pass time to show up before stopping.
	time.Sleep(200 * time.Millisecond)
	cancel()
	w.Wait()

	if len(passes) != 1 {
		t.Fatalf("passes = %d, want 1 (a retryable failure ends the drain)", len(passes))
	}
	if s := passes[0]; s.Claimed != batch || s.Generated != batch-1 || s.Retrying != 1 {
		t.Errorf("stats = %+v, want Claimed %d, Generated %d, Retrying 1", s, batch, batch-1)
	}
	got, err := database.Reader.GetMediaNodeByID(context.Background(), missing.ID)
	if err != nil {
		t.Fatalf("GetMediaNodeByID: %v", err)
	}
	if got.ThumbState != "PENDING" || got.ThumbAttempts != 1 {
		t.Errorf("failing node = %s/%d attempts, want PENDING/1", got.ThumbState, got.ThumbAttempts)
	}
	ready := 0
	for _, node := range nodes {
		got, err := database.Reader.GetMediaNodeByID(context.Background(), node.ID)
		if err != nil {
			t.Fatalf("GetMediaNodeByID: %v", err)
		}
		if got.ThumbState == "READY" {
			ready++
		}
	}
	if ready != batch-1 {
		t.Errorf("READY nodes = %d, want %d (only the first batch ran)", ready, batch-1)
	}
}
