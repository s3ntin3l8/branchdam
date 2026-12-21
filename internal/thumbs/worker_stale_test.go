package thumbs

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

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
