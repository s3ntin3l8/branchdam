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
