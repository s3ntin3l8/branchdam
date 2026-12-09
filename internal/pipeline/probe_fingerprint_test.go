package pipeline

import (
	"context"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// countingExiftoolDouble installs a fake exiftool on PATH that logs each read
// path to readLog and emits the "TAG=VALUE" lines found in the file as JSON.
func countingExiftoolDouble(t *testing.T) (readLog string) {
	t.Helper()
	dir := t.TempDir()
	readLog = filepath.Join(dir, "reads.log")
	script := `#!/bin/sh
path=""
seen=0
for arg in "$@"; do
  if [ "$seen" = 1 ]; then
    path="$arg"
    break
  fi
  if [ "$arg" = "--" ]; then
    seen=1
  fi
done
printf '%s\n' "$path" >> "$EXIFTOOL_READ_LOG"
tags=""
while IFS= read -r line; do
  case "$line" in
    *:*=*)
      name="${line%%=*}"
      value="${line#*=}"
      value=$(printf '%s' "$value" | sed 's/\\/\\\\/g; s/"/\\"/g')
      if [ -z "$tags" ]; then
        tags="\"$name\":\"$value\""
      else
        tags="$tags,\"$name\":\"$value\""
      fi
      ;;
  esac
done < "$path"
if [ -z "$tags" ]; then
  printf '[{"SourceFile":"%s"}]\n' "$path"
else
  printf '[{"SourceFile":"%s",%s}]\n' "$path" "$tags"
fi
exit 0
`
	if err := os.WriteFile(filepath.Join(dir, "exiftool"), []byte(script), 0o755); err != nil {
		t.Fatalf("write exiftool double: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("EXIFTOOL_READ_LOG", readLog)
	return readLog
}

func countExiftoolReads(t *testing.T, readLog, targetPath string) int {
	t.Helper()
	data, err := os.ReadFile(readLog)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatalf("read %s: %v", readLog, err)
	}
	count := 0
	for line := range strings.SplitSeq(string(data), "\n") {
		if line == targetPath {
			count++
		}
	}
	return count
}

func TestDifferentialSweepReprobesStaleFingerprint(t *testing.T) {
	readLog := countingExiftoolDouble(t)
	database := openTestDB(t)
	ctx := context.Background()

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedTier3Location(t, database, root)
	deps := tier3ScanTestDeps(t, database, root, locationID)
	if !deps.Prober.HasExiftool() {
		t.Fatal("counting exiftool double was not picked up on PATH")
	}

	var fullHashCalls atomic.Int32
	deps.fullHash = func(r io.Reader) (string, error) {
		fullHashCalls.Add(1)
		return hashing.FullHash(r)
	}

	loc := storage.Location{ID: locationID, Name: "test-tier3", RootPath: root, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true}

	stalePath := filepath.Join(root, "stale.jpg")
	currentPath := filepath.Join(root, "current.jpg")
	writeFile(t, stalePath, "EXIF:Make=GoPro\nEXIF:Model=HERO12 Black\n")
	writeFile(t, currentPath, "EXIF:Make=Sony\nEXIF:Model=ILCE-7M4\n")

	// 1. Full scan stamps probe_fingerprint on both new nodes.
	fullJobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	if job := waitJobDone(t, database, fullJobID); job.State != "COMPLETED" {
		t.Fatalf("full scan state = %q (last_error=%v)", job.State, job.LastError)
	}

	wantFP := deps.Prober.Fingerprint()
	staleBefore := mustGetLiveNode(t, database, stalePath)
	currentBefore := mustGetLiveNode(t, database, currentPath)
	if staleBefore.ProbeFingerprint != wantFP {
		t.Fatalf("stale.ProbeFingerprint after full scan = %q, want %q", staleBefore.ProbeFingerprint, wantFP)
	}
	if currentBefore.ProbeFingerprint != wantFP {
		t.Fatalf("current.ProbeFingerprint after full scan = %q, want %q", currentBefore.ProbeFingerprint, wantFP)
	}
	if staleBefore.FullHash == nil || *staleBefore.FullHash == "" {
		t.Fatal("stale.FullHash is empty after Tier-3 full scan")
	}
	provBefore, err := database.Reader.GetFullHashProvenance(ctx, staleBefore.ID)
	if err != nil {
		t.Fatalf("GetFullHashProvenance: %v", err)
	}
	if provBefore.Source != db.HashSourceServer {
		t.Fatalf("provenance source = %q, want %q", provBefore.Source, db.HashSourceServer)
	}

	// Simulate an older-build node on stale.jpg: empty probe_fingerprint and
	// missing camera_make.
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.UpdateMediaNodeProbeFingerprint(ctx, sqlcgen.UpdateMediaNodeProbeFingerprintParams{
			ID:               staleBefore.ID,
			ProbeFingerprint: "",
		}); err != nil {
			return err
		}
		if err := q.UpdateMediaNodePHash(ctx, sqlcgen.UpdateMediaNodePHashParams{
			ID:    staleBefore.ID,
			Phash: sql.NullInt64{Int64: 123456789, Valid: true},
		}); err != nil {
			return err
		}
		return q.UpdateMediaNodePromotedColumns(ctx, sqlcgen.UpdateMediaNodePromotedColumnsParams{
			ID:                 staleBefore.ID,
			OriginalDocumentID: staleBefore.OriginalDocumentID,
			DocumentID:         staleBefore.DocumentID,
			DerivedFromID:      staleBefore.DerivedFromID,
			CameraModel:        staleBefore.CameraModel,
			CameraSerial:       staleBefore.CameraSerial,
			LensModel:          staleBefore.LensModel,
			CapturedAtUnix:     staleBefore.CapturedAtUnix,
		})
	}); err != nil {
		t.Fatalf("reset stale node: %v", err)
	}
	if n := mustGetLiveNode(t, database, stalePath); n.CameraMake.Valid || n.ProbeFingerprint != "" {
		t.Fatalf("precondition broken: camera_make=%+v probe_fingerprint=%q", n.CameraMake, n.ProbeFingerprint)
	}

	staleReadsBefore := countExiftoolReads(t, readLog, stalePath)
	currentReadsBefore := countExiftoolReads(t, readLog, currentPath)
	fullHashCalls.Store(0)

	// 2. First differential sweep: stale.jpg is re-probed with skipFullHash=true,
	// current.jpg is touched without re-probing.
	sweep1ID, err := RunSweep(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunSweep 1: %v", err)
	}
	if job := waitJobDone(t, database, sweep1ID); job.State != "COMPLETED" {
		t.Fatalf("sweep 1 state = %q (last_error=%v)", job.State, job.LastError)
	}

	if got := fullHashCalls.Load(); got != 0 {
		t.Errorf("fullHash calls during differential sweep = %d, want 0 (skipFullHash=true)", got)
	}
	if got := countExiftoolReads(t, readLog, stalePath); got <= staleReadsBefore {
		t.Errorf("stale.jpg exiftool reads = %d, want > %d", got, staleReadsBefore)
	}
	if got := countExiftoolReads(t, readLog, currentPath); got != currentReadsBefore {
		t.Errorf("current.jpg exiftool reads = %d, want %d (must be touched, not re-probed)", got, currentReadsBefore)
	}

	staleAfter := mustGetLiveNode(t, database, stalePath)
	if staleAfter.CameraMake.String != "GoPro" {
		t.Errorf("staleAfter.CameraMake = %q, want GoPro", staleAfter.CameraMake.String)
	}
	if staleAfter.ProbeFingerprint != wantFP {
		t.Errorf("staleAfter.ProbeFingerprint = %q, want %q", staleAfter.ProbeFingerprint, wantFP)
	}
	if staleAfter.FullHash == nil || *staleAfter.FullHash != *staleBefore.FullHash {
		t.Errorf("staleAfter.FullHash changed: got %v, want %s", staleAfter.FullHash, *staleBefore.FullHash)
	}
	if !staleAfter.Phash.Valid || staleAfter.Phash.Int64 != 123456789 {
		t.Errorf("staleAfter.Phash changed: got %+v, want {Int64:123456789 Valid:true}", staleAfter.Phash)
	}
	provAfter, err := database.Reader.GetFullHashProvenance(ctx, staleAfter.ID)
	if err != nil {
		t.Fatalf("GetFullHashProvenance after sweep: %v", err)
	}
	if provAfter.Source != db.HashSourceServer || provAfter.FullHash != *staleBefore.FullHash {
		t.Errorf("provenance changed: got %+v, want %+v", provAfter, provBefore)
	}

	// 3. Second differential sweep: neither file is re-probed.
	staleReadsAfter1 := countExiftoolReads(t, readLog, stalePath)
	currentReadsAfter1 := countExiftoolReads(t, readLog, currentPath)
	sweep2ID, err := RunSweep(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunSweep 2: %v", err)
	}
	if job := waitJobDone(t, database, sweep2ID); job.State != "COMPLETED" {
		t.Fatalf("sweep 2 state = %q (last_error=%v)", job.State, job.LastError)
	}
	if got := countExiftoolReads(t, readLog, stalePath); got != staleReadsAfter1 {
		t.Errorf("sweep 2 re-probed stale.jpg: reads %d -> %d", staleReadsAfter1, got)
	}
	if got := countExiftoolReads(t, readLog, currentPath); got != currentReadsAfter1 {
		t.Errorf("sweep 2 re-probed current.jpg: reads %d -> %d", currentReadsAfter1, got)
	}
}

func TestDifferentialSweepNoReprobeLoopWithoutExiftool(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedTier3Location(t, database, root)
	deps := tier3ScanTestDeps(t, database, root, locationID)
	// Force a zero Prober (no exiftool, no ffprobe) regardless of host PATH.
	deps.Prober = &probe.Prober{}

	var hashStageCalls atomic.Int32
	deps.hashFn = func(ctx context.Context, d ScanDeps, loc storage.Location, rec indexer.Record) (*Result, error) {
		hashStageCalls.Add(1)
		return hashFile(ctx, d, loc, rec, false)
	}

	loc := storage.Location{ID: locationID, Name: "test-tier3", RootPath: root, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true}
	path := filepath.Join(root, "clip.mp4")
	writeFile(t, path, "dummy video bytes")

	fullID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	if job := waitJobDone(t, database, fullID); job.State != "COMPLETED" {
		t.Fatalf("full scan state = %q (last_error=%v)", job.State, job.LastError)
	}

	wantFP := deps.Prober.Fingerprint()
	node := mustGetLiveNode(t, database, path)
	if node.ProbeFingerprint != wantFP {
		t.Fatalf("ProbeFingerprint after full scan = %q, want %q", node.ProbeFingerprint, wantFP)
	}

	// Reset probe_fingerprint to '' to simulate pre-migration row.
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.UpdateMediaNodeProbeFingerprint(ctx, sqlcgen.UpdateMediaNodeProbeFingerprintParams{
			ID:               node.ID,
			ProbeFingerprint: "",
		})
	}); err != nil {
		t.Fatalf("reset probe_fingerprint: %v", err)
	}

	hashStageCalls.Store(0)
	sweep1ID, err := RunSweep(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunSweep 1: %v", err)
	}
	if job := waitJobDone(t, database, sweep1ID); job.State != "COMPLETED" {
		t.Fatalf("sweep 1 state = %q (last_error=%v)", job.State, job.LastError)
	}
	if got := hashStageCalls.Load(); got != 1 {
		t.Errorf("sweep 1 hashStageCalls = %d, want 1", got)
	}
	if got := mustGetLiveNode(t, database, path).ProbeFingerprint; got != wantFP {
		t.Fatalf("ProbeFingerprint after sweep 1 = %q, want %q", got, wantFP)
	}

	// Second sweep must touch, not re-submit.
	hashStageCalls.Store(0)
	sweep2ID, err := RunSweep(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunSweep 2: %v", err)
	}
	if job := waitJobDone(t, database, sweep2ID); job.State != "COMPLETED" {
		t.Fatalf("sweep 2 state = %q (last_error=%v)", job.State, job.LastError)
	}
	if got := hashStageCalls.Load(); got != 0 {
		t.Errorf("sweep 2 hashStageCalls = %d, want 0 (re-probe loop)", got)
	}
}

func TestEmptyProbeFingerprintDoesNotOverwrite(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	root := t.TempDir()
	locationID := seedPipelineLocation(t, database, root)

	const stampedFP = "1;exiftool=true;ffprobe=true"
	r := Result{
		Path:             filepath.Join(root, "photo.jpg"),
		FileName:         "photo.jpg",
		FileExt:          ".jpg",
		Size:             123,
		FastHash:         "abcdef0123456789",
		ProbeFingerprint: stampedFP,
	}
	if _, err := Commit(ctx, database, locationID, []Result{r}, 0); err != nil {
		t.Fatalf("Commit 1: %v", err)
	}

	// Commit again with the same fast_hash and empty ProbeFingerprint.
	r.ProbeFingerprint = ""
	if _, err := Commit(ctx, database, locationID, []Result{r}, 0); err != nil {
		t.Fatalf("Commit 2: %v", err)
	}

	got := mustGetLiveNode(t, database, r.Path)
	if got.ProbeFingerprint != stampedFP {
		t.Errorf("ProbeFingerprint = %q, want %q (empty ProbeFingerprint must not overwrite)", got.ProbeFingerprint, stampedFP)
	}
}

func TestFullScanStampsUnchangedNodeProbeFingerprint(t *testing.T) {
	countingExiftoolDouble(t)
	database := openTestDB(t)
	ctx := context.Background()

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedTier3Location(t, database, root)
	deps := tier3ScanTestDeps(t, database, root, locationID)
	loc := storage.Location{ID: locationID, Name: "test-tier3", RootPath: root, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true}

	path := filepath.Join(root, "unchanged.jpg")
	writeFile(t, path, "EXIF:Make=GoPro\n")

	job1, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan 1: %v", err)
	}
	if job := waitJobDone(t, database, job1); job.State != "COMPLETED" {
		t.Fatalf("full scan 1 state = %q", job.State)
	}
	node := mustGetLiveNode(t, database, path)
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.UpdateMediaNodeProbeFingerprint(ctx, sqlcgen.UpdateMediaNodeProbeFingerprintParams{
			ID:               node.ID,
			ProbeFingerprint: "",
		})
	}); err != nil {
		t.Fatalf("reset probe_fingerprint: %v", err)
	}

	job2, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan 2: %v", err)
	}
	if job := waitJobDone(t, database, job2); job.State != "COMPLETED" {
		t.Fatalf("full scan 2 state = %q", job.State)
	}
	got := mustGetLiveNode(t, database, path)
	if want := deps.Prober.Fingerprint(); got.ProbeFingerprint != want {
		t.Errorf("ProbeFingerprint after full scan on unchanged node = %q, want %q", got.ProbeFingerprint, want)
	}
}
