package thumbs

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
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
	if got.ThumbState != "UNSUPPORTED" || got.ThumbCapability != w.capability {
		t.Errorf("state=%q capability=%q, want UNSUPPORTED/%s", got.ThumbState, got.ThumbCapability, w.capability)
	}
}

// A failed generation must be RETRIED up to the attempt bound, not become
// terminal after one transient I/O error: the claim query only selects
// PENDING rows, so a node parked in FAILED on its first failure never reached
// the retry bound at all. Failures below the bound go back to PENDING with the
// count incremented; only the bound-reaching failure is terminal FAILED.
func TestWorkerProcessPendingFailedRetriesUntilBound(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	clock.Freeze(now)
	t.Cleanup(clock.Unfreeze)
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
		if stats.Failed != 1 || stats.Retrying != 1 {
			t.Fatalf("attempt %d: stats = %+v, want one retryable failure", attempt, stats)
		}
		delay := 30 * time.Second << (attempt - 1)
		got := get()
		if got.ThumbState != "PENDING" || got.ThumbAttempts != int64(attempt) || got.ThumbNextAttemptUnix != now.Add(delay).Unix() {
			t.Fatalf("after attempt %d: state=%q attempts=%d next=%d, want PENDING/%d/%d",
				attempt, got.ThumbState, got.ThumbAttempts, got.ThumbNextAttemptUnix, attempt, now.Add(delay).Unix())
		}
		clock.Freeze(now.Add(DefaultInterval))
		if stats, err := w.ProcessPending(context.Background()); err != nil || stats.Claimed != 0 {
			t.Fatalf("next tick claimed a delayed retry: stats=%+v err=%v", stats, err)
		}
		now = now.Add(delay)
		clock.Freeze(now)
	}

	// The bound-reaching failure is terminal.
	if _, err := w.ProcessPending(context.Background()); err != nil {
		t.Fatalf("ProcessPending (final attempt): %v", err)
	}
	got := get()
	if got.ThumbState != "FAILED" || got.ThumbAttempts != int64(DefaultMaxAttempts) ||
		got.ThumbNextAttemptUnix != 0 || got.ThumbCapability != w.capability {
		t.Fatalf("terminal attempt did not record FAILED with the current capability: %+v", got)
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

func TestWorkerDrainsHealthyBacklogPastDelayedRetry(t *testing.T) {
	clock.Freeze(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	t.Cleanup(clock.Unfreeze)
	database := openWorkerTestDB(t)
	locDir := t.TempDir()
	locationID := seedTestLocation(t, database, locDir)
	missing := seedTestNode(t, database, locationID, "00", filepath.Join(locDir, "missing.png"))
	var healthy []sqlcgen.MediaNode
	for i := 1; i <= 3; i++ {
		imgPath := filepath.Join(locDir, fmt.Sprintf("photo-%02d.png", i))
		writeWorkerTestPNG(t, imgPath)
		healthy = append(healthy, seedTestNode(t, database, locationID, fmt.Sprintf("%02d", i), imgPath))
	}
	w := NewWorker(database, New(t.TempDir(), tempDirGuard(t), nil, 0), nil, WithBatchSize(2))
	ctx := context.Background()
	w.drain(ctx)

	got, err := database.Reader.GetMediaNodeByID(ctx, missing.ID)
	if err != nil || got.ThumbState != "PENDING" || got.ThumbAttempts != 1 {
		t.Fatalf("missing node: %+v, err=%v", got, err)
	}
	for _, node := range healthy {
		got, err := database.Reader.GetMediaNodeByID(ctx, node.ID)
		if err != nil || got.ThumbState != "READY" {
			t.Fatalf("healthy node %d did not generate during the drain: %+v, err=%v", node.ID, got, err)
		}
	}
}

func TestWorkerStartupRequeuesOlderCapabilities(t *testing.T) {
	database := openWorkerTestDB(t)
	locDir := t.TempDir()
	locationID := seedTestLocation(t, database, locDir)
	cache := New(t.TempDir(), tempDirGuard(t), nil, 0)
	w := NewWorker(database, cache, nil)
	w.newTicker = neverTicker
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); w.Wait() })

	var reset, unchanged []sqlcgen.SetThumbStateParams
	for i := range requeueBatchSize + 4 {
		name := fmt.Sprintf("%02x", i)
		node := seedTestNode(t, database, locationID, name, filepath.Join(locDir, name+".png"))
		params := sqlcgen.SetThumbStateParams{
			ID: node.ID, ThumbState: "UNSUPPORTED", ThumbAttempts: 2,
			ThumbNextAttemptUnix: 1_900_000_000, ThumbCapability: cache.capabilityFingerprint("previous-version"),
		}
		switch i {
		case 0:
			params.ThumbCapability = w.capability
			unchanged = append(unchanged, params)
		case 1:
			params.ThumbState = "PENDING"
			params.ThumbCapability = ""
			unchanged = append(unchanged, params)
		case 2:
			params.ThumbState = "FAILED"
			params.ThumbCapability = "" // pre-migration failure
			reset = append(reset, params)
		default:
			reset = append(reset, params)
		}
		if err := database.InTx(ctx, func(q *sqlcgen.Queries) error { return q.SetThumbState(ctx, params) }); err != nil {
			t.Fatal(err)
		}
	}

	startup := make(chan struct{})
	w.pass = func(context.Context) (Stats, error) {
		close(startup)
		return Stats{}, nil
	}
	w.Start(ctx, time.Hour)
	select {
	case <-startup:
	case <-time.After(5 * time.Second):
		t.Fatal("startup reconciliation did not finish")
	}
	cancel()
	w.Wait()

	check := func(want sqlcgen.SetThumbStateParams) {
		t.Helper()
		got, err := database.Reader.GetMediaNodeByID(context.Background(), want.ID)
		if err != nil || got.ThumbState != want.ThumbState || got.ThumbAttempts != want.ThumbAttempts ||
			got.ThumbNextAttemptUnix != want.ThumbNextAttemptUnix || got.ThumbCapability != want.ThumbCapability {
			t.Fatalf("startup state: got %+v, want thumbnail fields %+v, err=%v", got, want, err)
		}
	}
	for _, params := range reset {
		check(sqlcgen.SetThumbStateParams{ID: params.ID, ThumbState: "PENDING"})
	}
	for _, params := range unchanged {
		check(params)
	}
}

func TestRetryDelayCapsAtSixHours(t *testing.T) {
	if got := retryDelay(10_000); got != 6*time.Hour {
		t.Errorf("retryDelay(10000) = %s, want 6h", got)
	}
}

func TestWorkerRegeneratesStaleReady(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	clock.Freeze(t0)
	t.Cleanup(clock.Unfreeze)

	database := openWorkerTestDB(t)
	locDir := t.TempDir()
	locationID := seedTestLocation(t, database, locDir)

	imgPath := filepath.Join(locDir, "photo.png")
	writeWorkerTestPNG(t, imgPath)
	node := seedTestNode(t, database, locationID, "a1", imgPath)

	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	oldJPEG := []byte{0xFF, 0xD8, 0xFF, 0xD9, 0x01, 0x02}
	if err := cache.Write(node.NodeUuid, oldJPEG); err != nil {
		t.Fatalf("cache.Write: %v", err)
	}
	if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.SetThumbState(context.Background(), sqlcgen.SetThumbStateParams{
			ID: node.ID, ThumbState: "READY", ThumbVersion: "0",
		})
	}); err != nil {
		t.Fatalf("SetThumbState: %v", err)
	}

	before, err := database.Reader.GetMediaNodeByID(context.Background(), node.ID)
	if err != nil {
		t.Fatalf("GetMediaNodeByID before: %v", err)
	}

	clock.Freeze(t0.Add(5 * time.Second))
	var nudged atomic.Int32
	w := NewWorker(database, cache, nil, WithNudge(func() { nudged.Add(1) }))
	stats, err := w.ProcessPending(context.Background())
	if err != nil {
		t.Fatalf("ProcessPending: %v", err)
	}
	if stats.Claimed != 1 || stats.Generated != 1 || stats.Failed != 0 {
		t.Fatalf("stats = %+v, want Claimed=1 Generated=1 Failed=0", stats)
	}
	if nudged.Load() != 1 {
		t.Errorf("nudged = %d, want 1", nudged.Load())
	}

	after, err := database.Reader.GetMediaNodeByID(context.Background(), node.ID)
	if err != nil {
		t.Fatalf("GetMediaNodeByID after: %v", err)
	}
	if after.ThumbState != "READY" {
		t.Errorf("thumb_state = %q, want READY", after.ThumbState)
	}
	if after.ThumbVersion != GenerationVersion {
		t.Errorf("thumb_version = %q, want %q", after.ThumbVersion, GenerationVersion)
	}
	if after.UpdatedAt <= before.UpdatedAt {
		t.Errorf("updated_at = %d, want > %d", after.UpdatedAt, before.UpdatedAt)
	}
	newJPEG, err := os.ReadFile(cache.Path(node.NodeUuid))
	if err != nil {
		t.Fatalf("read regenerated jpeg: %v", err)
	}
	if bytes.Equal(newJPEG, oldJPEG) {
		t.Error("regenerated jpeg bytes did not change")
	}

	// Second pass must find nothing left to regenerate and skip the stale query.
	if !w.staleReconciled {
		t.Fatal("staleReconciled = false after partial stale batch, want true")
	}
	stats2, err := w.ProcessPending(context.Background())
	if err != nil {
		t.Fatalf("second ProcessPending: %v", err)
	}
	if stats2.Claimed != 0 || stats2.Generated != 0 {
		t.Errorf("second pass stats = %+v, want all zero", stats2)
	}
}

func TestWorkerPrioritizesPendingOverStaleReady(t *testing.T) {
	database := openWorkerTestDB(t)
	locDir := t.TempDir()
	locationID := seedTestLocation(t, database, locDir)

	stalePath := filepath.Join(locDir, "stale.png")
	pendingPath := filepath.Join(locDir, "pending.png")
	writeWorkerTestPNG(t, stalePath)
	writeWorkerTestPNG(t, pendingPath)

	// Insert stale READY node first (lower id) and PENDING node second.
	staleNode := seedTestNode(t, database, locationID, "b1", stalePath)
	pendingNode := seedTestNode(t, database, locationID, "b2", pendingPath)

	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	oldJPEG := []byte{0xFF, 0xD8, 0xFF, 0xD9, 0x03}
	if err := cache.Write(staleNode.NodeUuid, oldJPEG); err != nil {
		t.Fatalf("cache.Write: %v", err)
	}
	if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.SetThumbState(context.Background(), sqlcgen.SetThumbStateParams{
			ID: staleNode.ID, ThumbState: "READY", ThumbVersion: "0",
		})
	}); err != nil {
		t.Fatalf("SetThumbState: %v", err)
	}

	w := NewWorker(database, cache, nil)

	// Pass 1 must process ONLY the PENDING node, leaving the stale READY node untouched.
	stats1, err := w.ProcessPending(context.Background())
	if err != nil {
		t.Fatalf("pass 1: %v", err)
	}
	if stats1.Claimed != 1 || stats1.Generated != 1 {
		t.Fatalf("pass 1 stats = %+v, want Claimed=1 Generated=1", stats1)
	}
	gotPending, err := database.Reader.GetMediaNodeByID(context.Background(), pendingNode.ID)
	if err != nil || gotPending.ThumbState != "READY" || gotPending.ThumbVersion != GenerationVersion {
		t.Fatalf("pending node after pass 1: %+v, err=%v", gotPending, err)
	}
	gotStale, err := database.Reader.GetMediaNodeByID(context.Background(), staleNode.ID)
	if err != nil || gotStale.ThumbVersion != "0" {
		t.Fatalf("stale node should not be regenerated before PENDING drains: %+v, err=%v", gotStale, err)
	}
	if raw, err := os.ReadFile(cache.Path(staleNode.NodeUuid)); err != nil || !bytes.Equal(raw, oldJPEG) {
		t.Fatalf("stale jpeg changed during PENDING pass: err=%v", err)
	}

	// Pass 2 finds no PENDING work and regenerates the stale READY node.
	stats2, err := w.ProcessPending(context.Background())
	if err != nil {
		t.Fatalf("pass 2: %v", err)
	}
	if stats2.Claimed != 1 || stats2.Generated != 1 {
		t.Fatalf("pass 2 stats = %+v, want Claimed=1 Generated=1", stats2)
	}
	gotStale2, err := database.Reader.GetMediaNodeByID(context.Background(), staleNode.ID)
	if err != nil || gotStale2.ThumbState != "READY" || gotStale2.ThumbVersion != GenerationVersion {
		t.Fatalf("stale node after pass 2: %+v, err=%v", gotStale2, err)
	}
}

// seedStaleReady seeds a READY node with an outdated thumb_version and a cached
// JPEG, over a source path that does not exist yet.
func seedStaleReady(t *testing.T) (*db.DB, *Cache, sqlcgen.MediaNode, []byte) {
	t.Helper()
	database := openWorkerTestDB(t)
	locDir := t.TempDir()
	locationID := seedTestLocation(t, database, locDir)
	node := seedTestNode(t, database, locationID, "c1", filepath.Join(locDir, "gone.png"))

	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	oldJPEG := []byte{0xFF, 0xD8, 0xFF, 0xD9, 0x07}
	if err := cache.Write(node.NodeUuid, oldJPEG); err != nil {
		t.Fatalf("cache.Write: %v", err)
	}
	if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.SetThumbState(context.Background(), sqlcgen.SetThumbStateParams{
			ID: node.ID, ThumbState: "READY", ThumbVersion: "0",
		})
	}); err != nil {
		t.Fatalf("SetThumbState: %v", err)
	}
	return database, cache, node, oldJPEG
}

func TestWorkerStaleReadyRetriesAfterTransientFailure(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	clock.Freeze(now)
	t.Cleanup(clock.Unfreeze)
	database, cache, node, oldJPEG := seedStaleReady(t)
	ctx := context.Background()

	w := NewWorker(database, cache, nil)
	stats, err := w.ProcessPending(ctx)
	if err != nil || stats.Failed != 1 || stats.Retrying != 1 {
		t.Fatalf("failing pass = %+v, %v; want one retryable failure", stats, err)
	}

	// Neither the next sweep nor a restarted worker may claim the delayed row
	// or call the pass finished.
	restarted := NewWorker(database, cache, nil)
	for name, worker := range map[string]*Worker{"same": w, "restarted": restarted} {
		stats, err := worker.ProcessPending(ctx)
		if err != nil || stats.Claimed != 0 {
			t.Fatalf("%s worker before the deadline = %+v, %v; want nothing claimed", name, stats, err)
		}
		if worker.staleReconciled {
			t.Fatalf("%s worker: staleReconciled with a delayed retry outstanding", name)
		}
	}

	writeWorkerTestPNG(t, node.FilePath)
	clock.Freeze(now.Add(30 * time.Second))
	stats, err = w.ProcessPending(ctx)
	if err != nil || stats.Generated != 1 {
		t.Fatalf("retry pass = %+v, %v; want one regenerated", stats, err)
	}
	got, err := database.Reader.GetMediaNodeByID(ctx, node.ID)
	if err != nil {
		t.Fatalf("GetMediaNodeByID: %v", err)
	}
	if got.ThumbState != "READY" || got.ThumbVersion != GenerationVersion || got.ThumbAttempts != 0 ||
		got.ThumbNextAttemptUnix != 0 || got.ThumbCapability != "" {
		t.Fatalf("node after retry = %+v; want READY, current version, no retry state", got)
	}
	raw, err := os.ReadFile(cache.Path(node.NodeUuid))
	if err != nil || bytes.Equal(raw, oldJPEG) {
		t.Fatalf("old jpeg was not replaced: err=%v", err)
	}
	if !w.staleReconciled {
		t.Error("staleReconciled = false after the last stale row was regenerated")
	}
}

func TestWorkerStaleReadyPermanentFailureStopsAtBound(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	clock.Freeze(now)
	t.Cleanup(clock.Unfreeze)
	database, cache, node, oldJPEG := seedStaleReady(t)
	ctx := context.Background()

	get := func() sqlcgen.MediaNode {
		t.Helper()
		got, err := database.Reader.GetMediaNodeByID(ctx, node.ID)
		if err != nil {
			t.Fatalf("GetMediaNodeByID: %v", err)
		}
		raw, err := os.ReadFile(cache.Path(node.NodeUuid))
		if err != nil || !bytes.Equal(raw, oldJPEG) {
			t.Fatalf("old jpeg was not preserved: err=%v", err)
		}
		if got.ThumbState != "READY" {
			t.Fatalf("thumb_state = %q, want READY", got.ThumbState)
		}
		return got
	}

	w := NewWorker(database, cache, nil)
	for attempt := 1; attempt < DefaultMaxAttempts; attempt++ {
		stats, err := w.ProcessPending(ctx)
		if err != nil || stats.Failed != 1 || stats.Retrying != 1 {
			t.Fatalf("attempt %d = %+v, %v; want one retryable failure", attempt, stats, err)
		}
		delay := 30 * time.Second << (attempt - 1)
		got := get()
		if got.ThumbVersion != "0" || got.ThumbAttempts != int64(attempt) || got.ThumbNextAttemptUnix != now.Add(delay).Unix() {
			t.Fatalf("after attempt %d: version=%q attempts=%d next=%d", attempt, got.ThumbVersion, got.ThumbAttempts, got.ThumbNextAttemptUnix)
		}
		now = now.Add(delay)
		clock.Freeze(now)
	}

	stats, err := w.ProcessPending(ctx)
	if err != nil || stats.Failed != 1 || stats.Retrying != 0 {
		t.Fatalf("final attempt = %+v, %v; want one terminal failure", stats, err)
	}
	got := get()
	if got.ThumbVersion != GenerationVersion || got.ThumbAttempts != 0 || got.ThumbNextAttemptUnix != 0 || got.ThumbCapability != "" {
		t.Fatalf("node after the bound = %+v; want stamped with no retry state", got)
	}

	clock.Freeze(now.Add(24 * time.Hour))
	for name, worker := range map[string]*Worker{"same": w, "fresh": NewWorker(database, cache, nil)} {
		stats, err := worker.ProcessPending(ctx)
		if err != nil || stats.Claimed != 0 {
			t.Fatalf("%s worker after the bound = %+v, %v; want nothing claimed", name, stats, err)
		}
		if !worker.staleReconciled {
			t.Errorf("%s worker: staleReconciled = false with nothing left", name)
		}
	}
}

func TestWorkerStaleReadyVersionChangeStartsFreshCount(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	clock.Freeze(now)
	t.Cleanup(clock.Unfreeze)
	database, cache, node, _ := seedStaleReady(t)
	ctx := context.Background()

	fail := func(c *Cache) sqlcgen.MediaNode {
		t.Helper()
		stats, err := NewWorker(database, c, nil).ProcessPending(ctx)
		if err != nil || stats.Retrying != 1 {
			t.Fatalf("ProcessPending = %+v, %v; want one retryable failure", stats, err)
		}
		got, err := database.Reader.GetMediaNodeByID(ctx, node.ID)
		if err != nil {
			t.Fatalf("GetMediaNodeByID: %v", err)
		}
		return got
	}

	fail(cache)
	clock.Freeze(now.Add(30 * time.Second))
	if got := fail(cache); got.ThumbAttempts != 2 {
		t.Fatalf("attempts = %d, want 2", got.ThumbAttempts)
	}
	// The new version is claimed at once, ignoring the old version's deadline.
	bigger := New(t.TempDir(), tempDirGuard(t), probe.New(), 1024)
	if got := fail(bigger); got.ThumbAttempts != 1 || got.ThumbCapability != bigger.generationVersion() {
		t.Fatalf("after version change: attempts=%d target=%q, want a fresh count", got.ThumbAttempts, got.ThumbCapability)
	}

	// Going back before anything runs under the bigger version again must not
	// resume its count: startup drops retry state for other versions.
	if err := NewWorker(database, cache, nil).resetOutdatedRetries(ctx); err != nil {
		t.Fatalf("resetOutdatedRetries: %v", err)
	}
	got, err := database.Reader.GetMediaNodeByID(ctx, node.ID)
	if err != nil || got.ThumbAttempts != 0 || got.ThumbNextAttemptUnix != 0 || got.ThumbCapability != "" {
		t.Fatalf("node after reset = %+v, %v; want no retry state", got, err)
	}
}

func TestWorkerStaleReadyDoesNotOverwriteConcurrentInvalidate(t *testing.T) {
	database := openWorkerTestDB(t)
	locDir := t.TempDir()
	locationID := seedTestLocation(t, database, locDir)

	imgPath := filepath.Join(locDir, "photo.png")
	writeWorkerTestPNG(t, imgPath)
	node := seedTestNode(t, database, locationID, "d1", imgPath)

	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.SetThumbState(context.Background(), sqlcgen.SetThumbStateParams{
			ID: node.ID, ThumbState: "READY", ThumbVersion: "0",
		})
	}); err != nil {
		t.Fatalf("SetThumbState: %v", err)
	}

	// Simulate a concurrent file change invalidating the node to PENDING
	// while a stale-READY regeneration is actually in flight (after Generate +
	// Write, before StampReadyThumbVersion).
	w := NewWorker(database, cache, nil)
	var hooked atomic.Bool
	w.beforeStampReady = func(nodeID int64) {
		if nodeID != node.ID || !hooked.CompareAndSwap(false, true) {
			return
		}
		// Replace the source image with a distinct one so the PENDING repair
		// produces observably different JPEG bytes.
		img := image.NewRGBA(image.Rect(0, 0, 100, 200))
		for x := 0; x < 100; x++ {
			for y := 0; y < 200; y++ {
				img.Set(x, y, color.RGBA{R: 220, G: uint8(x % 256), B: uint8(y % 256), A: 255})
			}
		}
		f, err := os.Create(imgPath)
		if err != nil {
			t.Fatalf("replace %s: %v", imgPath, err)
		}
		if err := png.Encode(f, img); err != nil {
			_ = f.Close()
			t.Fatalf("encode replacement png: %v", err)
		}
		_ = f.Close()

		if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			return q.InvalidateThumbnail(context.Background(), node.ID)
		}); err != nil {
			t.Fatalf("InvalidateThumbnail: %v", err)
		}
	}

	// Pass 1: stale-READY regeneration writes the pre-change JPEG, loses the
	// StampReadyThumbVersion race (affected == 0), and leaves the node PENDING.
	stats1, err := w.ProcessPending(context.Background())
	if err != nil {
		t.Fatalf("pass 1 ProcessPending: %v", err)
	}
	if !hooked.Load() {
		t.Fatal("beforeStampReady hook did not run")
	}
	if stats1.Generated != 0 {
		t.Errorf("pass 1 stats.Generated = %d, want 0 after lost race", stats1.Generated)
	}
	if w.staleReconciled {
		t.Error("staleReconciled = true after lost race, want false until PENDING settles")
	}
	preRepairJPEG, err := os.ReadFile(cache.Path(node.NodeUuid))
	if err != nil {
		t.Fatalf("read pre-repair jpeg: %v", err)
	}

	got, err := database.Reader.GetMediaNodeByID(context.Background(), node.ID)
	if err != nil {
		t.Fatalf("GetMediaNodeByID: %v", err)
	}
	if got.ThumbState != "PENDING" || got.ThumbVersion != "" {
		t.Fatalf("node state after concurrent invalidate: thumb_state=%q thumb_version=%q, want PENDING/empty",
			got.ThumbState, got.ThumbVersion)
	}

	// Pass 2: normal PENDING pass claims and repairs the cached JPEG.
	stats, err := w.ProcessPending(context.Background())
	if err != nil {
		t.Fatalf("pass 2 ProcessPending: %v", err)
	}
	if stats.Generated != 1 {
		t.Errorf("stats.Generated = %d, want 1", stats.Generated)
	}
	after, err := database.Reader.GetMediaNodeByID(context.Background(), node.ID)
	if err != nil {
		t.Fatalf("GetMediaNodeByID after repair: %v", err)
	}
	if after.ThumbState != "READY" || after.ThumbVersion != GenerationVersion {
		t.Fatalf("node state after repair: thumb_state=%q thumb_version=%q, want READY/%q",
			after.ThumbState, after.ThumbVersion, GenerationVersion)
	}
	repairedJPEG, err := os.ReadFile(cache.Path(node.NodeUuid))
	if err != nil {
		t.Fatalf("read repaired jpeg: %v", err)
	}
	if bytes.Equal(repairedJPEG, preRepairJPEG) {
		t.Error("PENDING repair pass did not replace the pre-change JPEG")
	}
}

func execTestSQL(t *testing.T, dbPath, query string) {
	t.Helper()
	rawDB, err := sql.Open("sqlite3_branchdam_rw", fmt.Sprintf("file:%s?_txlock=immediate", dbPath))
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer func() {
		if err := rawDB.Close(); err != nil {
			t.Errorf("rawDB.Close: %v", err)
		}
	}()
	if _, err := rawDB.ExecContext(context.Background(), query); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func TestWorkerStaleReadyLatchDoesNotStrandUnaccountedRowAcrossPages(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "thumbs-worker.db")
	database, err := db.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	locDir := t.TempDir()
	locationID := seedTestLocation(t, database, locDir)
	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)

	var nodes [3]sqlcgen.MediaNode
	for i := range nodes {
		imgPath := filepath.Join(locDir, fmt.Sprintf("photo-%d.png", i))
		writeWorkerTestPNG(t, imgPath)
		nodes[i] = seedTestNode(t, database, locationID, fmt.Sprintf("e%d", i), imgPath)
		if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			return q.SetThumbState(context.Background(), sqlcgen.SetThumbStateParams{
				ID: nodes[i].ID, ThumbState: "READY", ThumbVersion: "0",
			})
		}); err != nil {
			t.Fatalf("SetThumbState(%d): %v", i, err)
		}
	}

	// Abort only node 0's thumb_version stamp so pass 1 leaves it unaccounted
	// while node 1 succeeds on the same full page.
	execTestSQL(t, dbPath, fmt.Sprintf(`
		CREATE TRIGGER block_node0_stamp
		BEFORE UPDATE OF thumb_version ON media_nodes
		WHEN NEW.id = %d AND NEW.thumb_version = '%s'
		BEGIN
			SELECT RAISE(ABORT, 'injected stamp failure');
		END;
	`, nodes[0].ID, GenerationVersion))

	w := NewWorker(database, cache, nil, WithBatchSize(2), WithConcurrency(1))

	// Pass 1: full page [node0, node1]; node0 stamp aborts, node1 succeeds.
	stats1, err := w.ProcessPending(context.Background())
	if err != nil {
		t.Fatalf("pass 1: %v", err)
	}
	if stats1.Claimed != 2 || stats1.Generated != 1 || stats1.Failed != 0 {
		t.Fatalf("pass 1 stats = %+v, want Claimed=2 Generated=1 Failed=0", stats1)
	}
	if w.staleReconciled {
		t.Fatal("staleReconciled = true after pass 1, want false")
	}

	// Pass 2: short final page [node2]; must NOT latch staleReconciled because
	// node0 was unaccounted earlier in the same sweep.
	stats2, err := w.ProcessPending(context.Background())
	if err != nil {
		t.Fatalf("pass 2: %v", err)
	}
	if stats2.Claimed != 1 || stats2.Generated != 1 || stats2.Failed != 0 {
		t.Fatalf("pass 2 stats = %+v, want Claimed=1 Generated=1 Failed=0", stats2)
	}
	if w.staleReconciled {
		t.Fatal("staleReconciled = true after short page with prior unaccounted row, want false")
	}

	// Clear the failure; pass 3 must restart from 0, recover node0, and latch.
	execTestSQL(t, dbPath, `DROP TRIGGER block_node0_stamp;`)

	stats3, err := w.ProcessPending(context.Background())
	if err != nil {
		t.Fatalf("pass 3: %v", err)
	}
	if stats3.Claimed != 1 || stats3.Generated != 1 || stats3.Failed != 0 {
		t.Fatalf("pass 3 stats = %+v, want Claimed=1 Generated=1 Failed=0", stats3)
	}
	if !w.staleReconciled {
		t.Fatal("staleReconciled = false after clean short recovery pass, want true")
	}

	got0, err := database.Reader.GetMediaNodeByID(context.Background(), nodes[0].ID)
	if err != nil {
		t.Fatalf("GetMediaNodeByID(0): %v", err)
	}
	if got0.ThumbVersion != GenerationVersion {
		t.Errorf("node0 thumb_version = %q, want %q", got0.ThumbVersion, GenerationVersion)
	}
}

func TestWorkerStaleReadyLatchDoesNotStrandUnaccountedRowBeforeEmptyPage(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "thumbs-worker.db")
	database, err := db.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	locDir := t.TempDir()
	locationID := seedTestLocation(t, database, locDir)
	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)

	var nodes [2]sqlcgen.MediaNode
	for i := range nodes {
		imgPath := filepath.Join(locDir, fmt.Sprintf("photo-%d.png", i))
		writeWorkerTestPNG(t, imgPath)
		nodes[i] = seedTestNode(t, database, locationID, fmt.Sprintf("f%d", i), imgPath)
		if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			return q.SetThumbState(context.Background(), sqlcgen.SetThumbStateParams{
				ID: nodes[i].ID, ThumbState: "READY", ThumbVersion: "0",
			})
		}); err != nil {
			t.Fatalf("SetThumbState(%d): %v", i, err)
		}
	}

	execTestSQL(t, dbPath, fmt.Sprintf(`
		CREATE TRIGGER block_node0_stamp
		BEFORE UPDATE OF thumb_version ON media_nodes
		WHEN NEW.id = %d AND NEW.thumb_version = '%s'
		BEGIN
			SELECT RAISE(ABORT, 'injected stamp failure');
		END;
	`, nodes[0].ID, GenerationVersion))

	w := NewWorker(database, cache, nil, WithBatchSize(2), WithConcurrency(1))

	// Pass 1: exact batchSize page [node0, node1]; node0 stamp aborts, node1 succeeds.
	stats1, err := w.ProcessPending(context.Background())
	if err != nil {
		t.Fatalf("pass 1: %v", err)
	}
	if stats1.Claimed != 2 || stats1.Generated != 1 || stats1.Failed != 0 {
		t.Fatalf("pass 1 stats = %+v, want Claimed=2 Generated=1 Failed=0", stats1)
	}

	// Pass 2: empty page after the full page; must NOT latch staleReconciled
	// because node0 was unaccounted earlier in the same sweep.
	stats2, err := w.ProcessPending(context.Background())
	if err != nil {
		t.Fatalf("pass 2: %v", err)
	}
	if stats2.Claimed != 0 {
		t.Fatalf("pass 2 Claimed = %d, want 0", stats2.Claimed)
	}
	if w.staleReconciled {
		t.Fatal("staleReconciled = true after empty page with prior unaccounted row, want false")
	}

	// Clear the failure; pass 3 must restart from 0, recover node0, and latch.
	execTestSQL(t, dbPath, `DROP TRIGGER block_node0_stamp;`)

	stats3, err := w.ProcessPending(context.Background())
	if err != nil {
		t.Fatalf("pass 3: %v", err)
	}
	if stats3.Claimed != 1 || stats3.Generated != 1 || stats3.Failed != 0 {
		t.Fatalf("pass 3 stats = %+v, want Claimed=1 Generated=1 Failed=0", stats3)
	}
	if !w.staleReconciled {
		t.Fatal("staleReconciled = false after clean short recovery pass, want true")
	}

	got0, err := database.Reader.GetMediaNodeByID(context.Background(), nodes[0].ID)
	if err != nil {
		t.Fatalf("GetMediaNodeByID(0): %v", err)
	}
	if got0.ThumbVersion != GenerationVersion {
		t.Errorf("node0 thumb_version = %q, want %q", got0.ThumbVersion, GenerationVersion)
	}
}

func longEdge(t *testing.T, path string) int {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open thumbnail: %v", err)
	}
	defer func() { _ = f.Close() }()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		t.Fatalf("decode thumbnail: %v", err)
	}
	return max(cfg.Width, cfg.Height)
}

// seedReadyAt512 generates a thumbnail of a 1600px source at the default size.
func seedReadyAt512(t *testing.T) (*db.DB, string, sqlcgen.MediaNode) {
	t.Helper()
	database := openWorkerTestDB(t)
	mediaDir, cacheDir := t.TempDir(), t.TempDir()
	locID := seedTestLocation(t, database, mediaDir)
	imgPath := filepath.Join(mediaDir, "large.png")
	f, err := os.Create(imgPath)
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	if err := png.Encode(f, image.NewRGBA(image.Rect(0, 0, 1600, 1200))); err != nil {
		t.Fatalf("encode source: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close source: %v", err)
	}
	node := seedTestNode(t, database, locID, "e1", imgPath)

	cache := New(cacheDir, tempDirGuard(t), probe.New(), 0)
	if _, err := NewWorker(database, cache, nil).ProcessPending(context.Background()); err != nil {
		t.Fatalf("initial ProcessPending: %v", err)
	}
	if got := longEdge(t, cache.Path(node.NodeUuid)); got != DefaultMaxEdgePx {
		t.Fatalf("initial long edge = %d, want %d", got, DefaultMaxEdgePx)
	}
	return database, cacheDir, node
}

func TestWorkerRegeneratesAfterMaxEdgeChange(t *testing.T) {
	database, cacheDir, node := seedReadyAt512(t)
	ctx := context.Background()
	cache := New(cacheDir, tempDirGuard(t), probe.New(), 1024)

	stats, err := NewWorker(database, cache, nil).ProcessPending(ctx)
	if err != nil || stats.Generated != 1 {
		t.Fatalf("ProcessPending = %+v, %v; want 1 regenerated", stats, err)
	}
	if got := longEdge(t, cache.Path(node.NodeUuid)); got != 1024 {
		t.Fatalf("long edge = %d, want 1024", got)
	}
	got, err := database.Reader.GetMediaNodeByID(ctx, node.ID)
	if err != nil || got.ThumbState != "READY" || got.ThumbVersion != GenerationVersion+";edge=1024" {
		t.Fatalf("node = %q/%q, %v; want READY stamped with the new edge", got.ThumbState, got.ThumbVersion, err)
	}

	again, err := NewWorker(database, cache, nil).ProcessPending(ctx)
	if err != nil || again.Claimed != 0 {
		t.Fatalf("second worker = %+v, %v; want nothing claimed", again, err)
	}
}

func TestWorkerKeepsPlainVersionAtDefaultEdge(t *testing.T) {
	database, cacheDir, node := seedReadyAt512(t)
	ctx := context.Background()
	// The value migration 00081 backfilled, before the edge was versioned.
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.SetThumbState(ctx, sqlcgen.SetThumbStateParams{ID: node.ID, ThumbState: "READY", ThumbVersion: GenerationVersion})
	}); err != nil {
		t.Fatalf("stamp plain version: %v", err)
	}

	for _, edge := range []int{0, DefaultMaxEdgePx} {
		cache := New(cacheDir, tempDirGuard(t), probe.New(), edge)
		stats, err := NewWorker(database, cache, nil).ProcessPending(ctx)
		if err != nil || stats.Claimed != 0 {
			t.Fatalf("maxEdgePx %d: ProcessPending = %+v, %v; want nothing claimed", edge, stats, err)
		}
	}
}

func TestWorkerStaleReadyUnsupportedIsNotRetried(t *testing.T) {
	database, cache, node, _ := seedStaleReady(t)
	ctx := context.Background()
	if err := os.WriteFile(node.FilePath, []byte("not an image"), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}

	stats, err := NewWorker(database, cache, nil).ProcessPending(ctx)
	if err != nil || stats.Failed != 1 || stats.Retrying != 0 {
		t.Fatalf("ProcessPending = %+v, %v; want one terminal failure", stats, err)
	}
	got, err := database.Reader.GetMediaNodeByID(ctx, node.ID)
	if err != nil || got.ThumbState != "READY" || got.ThumbVersion != GenerationVersion {
		t.Fatalf("node = %+v, %v; want READY stamped with the current version", got, err)
	}
}

// TestWorkerUsesCameraLUT: a dlog_m node recorded by a camera with its own LUT
// is generated with that LUT in the filter; another camera's node gets the
// profile default.
func TestWorkerUsesCameraLUT(t *testing.T) {
	dir := t.TempDir()
	var poster bytes.Buffer
	if err := jpeg.Encode(&poster, image.NewRGBA(image.Rect(0, 0, 16, 16)), nil); err != nil {
		t.Fatal(err)
	}
	posterPath := filepath.Join(dir, "poster.jpg")
	if err := os.WriteFile(posterPath, poster.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "ffmpeg.log")
	if err := os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte(`#!/bin/sh
echo "$@" >> "$FFMPEG_LOG"
exec /bin/cat "$POSTER_JPEG"
`), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("POSTER_JPEG", posterPath)
	t.Setenv("FFMPEG_LOG", logPath)

	database := openWorkerTestDB(t)
	locDir := t.TempDir()
	locationID := seedTestLocation(t, database, locDir)
	for i, cam := range []string{"Osmo Pocket 3", "Osmo Action 4"} {
		path := filepath.Join(locDir, fmt.Sprintf("clip%d.mp4", i))
		if err := os.WriteFile(path, []byte("video fixture"), 0o644); err != nil {
			t.Fatal(err)
		}
		err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			n, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("0198abcd-1234-7000-8000-0000000001%02d", i), StorageLocationID: locationID,
				FilePath: path, FileName: filepath.Base(path), FileExt: "mp4",
				IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
				CameraModel: sql.NullString{String: cam, Valid: true},
			})
			if err != nil {
				return err
			}
			return q.InsertNodeMetadata(context.Background(), sqlcgen.InsertNodeMetadataParams{
				NodeID: n.ID, Source: "internal", Key: probe.ColorProfileMetadataKey, Value: probe.ColorProfileDLogM,
			})
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 500)
	cache.SetLUTDir(filepath.Join(t.TempDir(), "luts"))
	if _, _, err := cache.SaveLUT(probe.ColorProfileDLogM, makeIdentityCube(2)); err != nil {
		t.Fatal(err)
	}
	staged, err := cache.StageSaveCameraLUT(probe.ColorProfileDLogM, "Osmo Pocket 3", "p3.cube", makeIdentityCube(2))
	if err != nil {
		t.Fatal(err)
	}
	staged.Commit()

	if _, err := NewWorker(database, cache, nil).ProcessPending(context.Background()); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	camLUT := cache.lutPath(probe.ColorProfileDLogM, "Osmo Pocket 3")
	defLUT := cache.lutPath(probe.ColorProfileDLogM, "Osmo Action 4")
	if camLUT == defLUT {
		t.Fatal("camera and default LUT paths are equal")
	}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		switch {
		case strings.Contains(line, "clip0.mp4"):
			if !strings.Contains(line, camLUT) {
				t.Errorf("Pocket 3 ffmpeg call lacks camera LUT %s: %s", camLUT, line)
			}
		case strings.Contains(line, "clip1.mp4"):
			if !strings.Contains(line, defLUT) || strings.Contains(line, camLUT) {
				t.Errorf("Action 4 ffmpeg call should use default LUT %s: %s", defLUT, line)
			}
		}
	}
}
