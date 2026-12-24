package pipeline

import (
	"context"
	"database/sql"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

// stageNodeSnapshot is the subset of a committed media_nodes row the
// hash+probe split must not change: everything the two stages compute.
type stageNodeSnapshot struct {
	FileName       string
	FileExt        string
	SizeBytes      int64
	FastHash       string
	FullHash       string
	PHash          sql.NullInt64
	IndexingStatus string
	GraphStatus    string
	LifecycleState string
}

func snapshotStageNodes(t *testing.T, database *db.DB, paths []string) map[string]stageNodeSnapshot {
	t.Helper()
	out := make(map[string]stageNodeSnapshot, len(paths))
	for _, p := range paths {
		node, err := database.Reader.GetLiveNodeByPath(context.Background(), p)
		if err != nil {
			t.Fatalf("GetLiveNodeByPath(%q): %v", p, err)
		}
		s := stageNodeSnapshot{
			FileName: node.FileName, FileExt: node.FileExt, SizeBytes: node.SizeBytes,
			IndexingStatus: node.IndexingStatus, GraphStatus: node.GraphStatus, LifecycleState: node.LifecycleState,
		}
		if node.FastHash != nil {
			s.FastHash = *node.FastHash
		}
		if node.FullHash != nil {
			s.FullHash = *node.FullHash
		}
		s.PHash = node.Phash
		out[filepath.Base(p)] = s
	}
	return out
}

// writeStageFixture creates the same small fixture (a gradient PNG with a
// real perceptual hash and two text files) under root, returning the
// absolute paths.
func writeStageFixture(t *testing.T, root string) []string {
	t.Helper()
	paths := []string{
		filepath.Join(root, "alpha.txt"),
		filepath.Join(root, "sub", "bravo.txt"),
		filepath.Join(root, "sub", "sample.png"),
	}
	writeFile(t, paths[0], "alpha stage content")
	writeFile(t, paths[1], "bravo stage content")

	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 4), G: uint8(y * 4), B: 90, A: 255})
		}
	}
	f, err := os.Create(paths[2])
	if err != nil {
		t.Fatalf("create sample.png: %v", err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatalf("encode sample.png: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close sample.png: %v", err)
	}
	return paths
}

// TestScanTwoStagePoolsMatchSinglePool is the acceptance-criteria test that
// splitting processFile across the hash and probe pools changes nothing about
// what a scan commits: the same fixture scanned with ProbePool set and with
// ProbePool nil (the single-pool path) must produce identical node rows.
func TestScanTwoStagePoolsMatchSinglePool(t *testing.T) {
	t.Parallel()
	run := func(t *testing.T, twoStage bool) map[string]stageNodeSnapshot {
		t.Helper()
		root := t.TempDir()
		paths := writeStageFixture(t, root)
		resolvedRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			t.Fatalf("resolve root: %v", err)
		}
		for i, p := range paths {
			paths[i] = filepath.Join(resolvedRoot, mustRel(t, root, p))
		}

		database := openTestDB(t)
		locationID := seedPipelineLocation(t, database, resolvedRoot)

		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		hashPool := workers.New[string](2, 16)
		hashPool.Run(ctx)
		deps := ScanDeps{
			DB: database,
			Guard: storage.NewGuard([]storage.Location{{
				ID: locationID, Name: "stages", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS",
			}}),
			Prober:         probe.New(),
			Pool:           hashPool,
			Dedup:          workers.NewDeduper[string](),
			FullHashPolicy: "never",
		}
		if twoStage {
			probePool := workers.New[string](2, 16)
			probePool.Run(ctx)
			deps.ProbePool = probePool
		}
		location := storage.Location{ID: locationID, Name: "stages", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS"}

		jobID, err := RunScan(context.Background(), deps, location)
		if err != nil {
			t.Fatalf("RunScan(twoStage=%v): %v", twoStage, err)
		}
		job := waitJobDone(t, database, jobID)
		if job.State != "COMPLETED" {
			t.Fatalf("scan job state = %q (last_error=%v), want COMPLETED", job.State, job.LastError)
		}
		if job.FilesHashed != int64(len(paths)) {
			t.Fatalf("FilesHashed = %d, want %d", job.FilesHashed, len(paths))
		}
		if job.FilesFailed != 0 {
			t.Fatalf("FilesFailed = %d, want 0", job.FilesFailed)
		}
		return snapshotStageNodes(t, database, paths)
	}

	inline := run(t, false)
	staged := run(t, true)

	if len(inline) != len(staged) {
		t.Fatalf("single-pool committed %d nodes, two-stage committed %d", len(inline), len(staged))
	}
	keys := make([]string, 0, len(inline))
	for k := range inline {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if inline[k] != staged[k] {
			t.Errorf("%s: single-pool snapshot = %+v, two-stage snapshot = %+v", k, inline[k], staged[k])
		}
	}
}

// TestScanPerLocationReadLimitDoesNotStarveOtherLocations is the acceptance
// test for storageLocations[].maxConcurrentReads: with a limit of 1 on
// location A, at most one hash for A runs at a time, while unlimited
// location B keeps running hashes in parallel.
func TestScanPerLocationReadLimitDoesNotStarveOtherLocations(t *testing.T) {
	// Serial: relies on sleeps and wall-clock limits.
	database := openTestDB(t)
	ctx := context.Background()

	rootA := t.TempDir()
	rootB := t.TempDir()
	for i := 0; i < 8; i++ {
		writeFile(t, filepath.Join(rootA, fmt.Sprintf("a-%02d.txt", i)), fmt.Sprintf("alpha %d", i))
		writeFile(t, filepath.Join(rootB, fmt.Sprintf("b-%02d.txt", i)), fmt.Sprintf("bravo %d", i))
	}
	resolvedA, err := filepath.EvalSymlinks(rootA)
	if err != nil {
		t.Fatalf("resolve root A: %v", err)
	}
	resolvedB, err := filepath.EvalSymlinks(rootB)
	if err != nil {
		t.Fatalf("resolve root B: %v", err)
	}
	locA := seedPipelineLocation(t, database, resolvedA)
	locB := seedPipelineLocation(t, database, resolvedB)

	poolCtx, cancelPool := context.WithCancel(context.Background())
	hashPool := workers.New[string](4, 64)
	hashPool.Run(poolCtx)
	probePool := workers.New[string](4, 64)
	probePool.Run(poolCtx)
	t.Cleanup(func() {
		cancelPool()
		hashPool.Drain()
		probePool.Drain()
	})
	dedup := workers.NewDeduper[string]()

	var mu sync.Mutex
	held := map[int64]int{}
	var maxA, maxB int32
	var fastHashSeq atomic.Int64
	hashFn := func(_ context.Context, _ ScanDeps, location storage.Location, rec indexer.Record) (*Result, error) {
		mu.Lock()
		held[location.ID]++
		cur := held[location.ID]
		if location.ID == locA && cur > int(atomic.LoadInt32(&maxA)) {
			atomic.StoreInt32(&maxA, int32(cur))
		}
		if location.ID == locB && cur > int(atomic.LoadInt32(&maxB)) {
			atomic.StoreInt32(&maxB, int32(cur))
		}
		mu.Unlock()

		time.Sleep(50 * time.Millisecond)

		mu.Lock()
		held[location.ID]--
		mu.Unlock()

		return &Result{
			Path: rec.Path, FileName: filepath.Base(rec.Path), FileExt: "txt",
			Size: rec.Size, ModTime: rec.ModTime,
			FastHash: fmt.Sprintf("%016x", fastHashSeq.Add(1)),
		}, nil
	}

	readLimiter := NewReadLimiter(map[int64]int{locA: 1})
	depsFor := func(loc storage.Location) ScanDeps {
		return ScanDeps{
			DB: database,
			Guard: storage.NewGuard([]storage.Location{{
				ID: loc.ID, Name: loc.Name, RootPath: loc.RootPath, Tier: loc.Tier,
			}}),
			Pool: hashPool, ProbePool: probePool, Dedup: dedup,
			ReadLimiter:    readLimiter,
			FullHashPolicy: "never",
			hashFn:         hashFn,
		}
	}
	locationA := storage.Location{ID: locA, Name: "limited-a", RootPath: resolvedA, Tier: "TIER2_EXPORTS"}
	locationB := storage.Location{ID: locB, Name: "unlimited-b", RootPath: resolvedB, Tier: "TIER2_EXPORTS"}

	jobA, err := RunScan(ctx, depsFor(locationA), locationA)
	if err != nil {
		t.Fatalf("RunScan A: %v", err)
	}
	jobB, err := RunScan(ctx, depsFor(locationB), locationB)
	if err != nil {
		t.Fatalf("RunScan B: %v", err)
	}

	for _, jobID := range []int64{jobA, jobB} {
		job := waitJobDone(t, database, jobID)
		if job.State != "COMPLETED" {
			t.Fatalf("scan job %d state = %q (last_error=%v), want COMPLETED", jobID, job.State, job.LastError)
		}
		if job.FilesHashed != 8 {
			t.Fatalf("scan job %d FilesHashed = %d, want 8", jobID, job.FilesHashed)
		}
	}

	if got := atomic.LoadInt32(&maxA); got != 1 {
		t.Errorf("max concurrent hashes for the maxConcurrentReads=1 location = %d, want 1", got)
	}
	if got := atomic.LoadInt32(&maxB); got < 2 {
		t.Errorf("max concurrent hashes for the unlimited location = %d, want >= 2 (it must keep proceeding while A is throttled)", got)
	}
}

// mustRel returns p relative to root, for re-rooting fixture paths after
// EvalSymlinks.
func mustRel(t *testing.T, root, p string) string {
	t.Helper()
	rel, err := filepath.Rel(root, p)
	if err != nil {
		t.Fatalf("rel(%q, %q): %v", root, p, err)
	}
	return rel
}

// TestScanHandsHashedFilesToProbePool proves the split actually routes
// hashed files through the probe pool rather than probing them inline on the
// hash worker: the probe pool's only worker is deliberately blocked before
// the scan starts, so the file's probe job can only show up as a second
// in-flight probe worker.
func TestScanHandsHashedFilesToProbePool(t *testing.T) {
	// Serial: relies on sleeps and wall-clock limits.
	root := t.TempDir()
	path := filepath.Join(root, "handoff.txt")
	writeFile(t, path, "handoff content")
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	resolvedPath := filepath.Join(resolvedRoot, "handoff.txt")

	database := openTestDB(t)
	locationID := seedPipelineLocation(t, database, resolvedRoot)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	hashPool := workers.New[string](1, 8)
	hashPool.Run(ctx)
	probePool := workers.New[string](1, 8)
	probePool.Run(ctx)

	// Block the probe pool's single worker until the handoff is observed.
	// releaseGate is idempotent and runs before the Drain below, so a failed
	// assertion can never leave the pool's only worker parked forever.
	gate := make(chan struct{})
	gateStarted := make(chan struct{})
	var gateOnce sync.Once
	releaseGate := func() { gateOnce.Do(func() { close(gate) }) }
	t.Cleanup(func() {
		releaseGate()
		cancel()
		hashPool.Drain()
		probePool.Drain()
	})
	if !probePool.Submit(ctx, workers.Job[string]{
		Key: "gate",
		Run: func(context.Context) error {
			close(gateStarted)
			<-gate
			return nil
		},
	}) {
		t.Fatal("failed to occupy the probe pool worker")
	}
	<-gateStarted

	deps := ScanDeps{
		DB: database,
		Guard: storage.NewGuard([]storage.Location{{
			ID: locationID, Name: "handoff", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS",
		}}),
		Pool:           hashPool,
		ProbePool:      probePool,
		Dedup:          workers.NewDeduper[string](),
		FullHashPolicy: "never",
		hashFn: func(_ context.Context, _ ScanDeps, _ storage.Location, rec indexer.Record) (*Result, error) {
			return &Result{
				Path: rec.Path, FileName: filepath.Base(rec.Path), FileExt: "txt",
				Size: rec.Size, ModTime: rec.ModTime, FastHash: "00000000deadbeef",
			}, nil
		},
	}
	location := storage.Location{ID: locationID, Name: "handoff", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS"}

	jobID, err := RunScan(context.Background(), deps, location)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for probePool.InFlight() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("hashed file never reached the probe pool (probe InFlight never rose above the gate job); the scan probed inline instead of handing off")
		}
		time.Sleep(5 * time.Millisecond)
	}
	releaseGate()

	job := waitJobDone(t, database, jobID)
	if job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q (last_error=%v), want COMPLETED", job.State, job.LastError)
	}
	if job.FilesHashed != 1 {
		t.Fatalf("FilesHashed = %d, want 1", job.FilesHashed)
	}
	if _, err := database.Reader.GetLiveNodeByPath(context.Background(), resolvedPath); err != nil {
		t.Fatalf("expected the handed-off file to be committed: %v", err)
	}
}
