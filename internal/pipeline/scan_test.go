package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"image"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
	"github.com/s3ntin3l8/branchdam/internal/testutil"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

// TestRunScanEndToEnd exercises the full pipeline against real files on
// disk: indexer.Walk finds them, storage.Guard gates the reads, a
// workers.Pool hashes them concurrently, and drainAndCommit writes the
// resulting nodes -- proving the pieces built across PR 2 through PR 6
// actually compose, not just that each passes in isolation.
func TestRunScanEndToEnd(t *testing.T) {
	t.Parallel()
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
	// Serial: freezes the process-wide clock, so no t.Parallel.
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
	failedDeps.WalkFn = func(context.Context, string, func(indexer.Record) error, func(string, bool, error)) error {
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
	t.Parallel()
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
	t.Parallel()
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
	guard := storage.NewGuard([]storage.Location{{ID: locationID, Name: "test-export", RootPath: rootPath, Tier: "TIER2_EXPORTS", ReadOnly: false}})
	return ScanDeps{
		DB:             database,
		Guard:          guard,
		Prober:         probe.New().WithGuard(guard),
		Pool:           pool,
		FullHashPolicy: "never",
	}
}

// jobHangGuard only stops a hung scan from blocking the run. It is generous
// because parallel tests share the CPU and disk, and a passing scan never
// waits for it.
const jobHangGuard = 2 * time.Minute

func waitJobDone(t *testing.T, database *db.DB, jobID int64) sqlcgen.ScanJob {
	t.Helper()
	return waitJobDoneWithin(t, database, jobID, testutil.Timeout(t, jobHangGuard))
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
	t.Parallel()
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

func TestScanPersistsAudioDuration(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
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
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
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

func TestPerceptualHashExtractionInScan(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
		return nil, nil //nolint:nilerr // test resolver: no parent, no candidate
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
	t.Parallel()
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

func TestScanJobCancellation(t *testing.T) {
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
	tracker := &ScanTracker{}
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	deps.Tracker = tracker

	started := make(chan struct{})
	deps.WalkFn = func(walkCtx context.Context, _ string, _ func(indexer.Record) error, _ func(string, bool, error)) error {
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

// A FULL_SCAN used to re-read every byte of every Tier-3 file just to throw
// the result away on the touched branch. With a stored full_hash and an
// unchanged size+mtime the BLAKE3 pass is skipped; a changed mtime still
// recomputes it.
func TestProcessFileSkipsFullHashForUnchangedNodeWithStoredHash(t *testing.T) {
	t.Parallel()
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

// A file that grew (or was rewritten) after the walk/watch recorded its
// size+mtime is still being written: its hashes would be for stale bytes, so
// processFile must refuse rather than index them.
func TestProcessFileRefusesFileChangedSinceRecord(t *testing.T) {
	t.Parallel()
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
