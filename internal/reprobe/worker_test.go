package reprobe

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// stubExiftool puts an exiftool on PATH that turns each "TAG=VALUE" line of
// the file it is asked to read into a JSON tag, so a re-read produces
// metadata rows without the real tool.
func stubExiftool(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
path=""
seen=0
for arg in "$@"; do
  if [ "$seen" = 1 ]; then path="$arg"; break; fi
  if [ "$arg" = "--" ]; then seen=1; fi
done
tags=""
while IFS= read -r line; do
  case "$line" in
    *:*=*)
      name="${line%%=*}"
      value="${line#*=}"
      if [ -z "$tags" ]; then tags="\"$name\":\"$value\""; else tags="$tags,\"$name\":\"$value\""; fi
      ;;
  esac
done < "$path"
if [ -z "$tags" ]; then
  printf '[{"SourceFile":"%s"}]\n' "$path"
else
  printf '[{"SourceFile":"%s",%s}]\n' "$path" "$tags"
fi
`
	if err := os.WriteFile(filepath.Join(dir, "exiftool"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

type env struct {
	db     *db.DB
	guard  *storage.Guard
	root   string
	loc    storage.Location
	worker *Worker
	prober *probe.Prober
}

func newEnv(t *testing.T) *env {
	t.Helper()
	stubExiftool(t)
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "reprobe.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var locID int64
	// A read-only Tier-3 archive: a refresh must never need to write to it.
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		l, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: root, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: 1,
		})
		locID = l.ID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	loc := storage.Location{ID: locID, Name: "archive", RootPath: root, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true}
	guard := storage.NewGuard([]storage.Location{loc})
	prober := probe.New()
	if !prober.HasExiftool() {
		t.Fatal("exiftool stub not on PATH")
	}
	w := NewWorker(pipeline.ScanDeps{DB: database, Guard: guard, Prober: prober}, nil, WithBatchSize(2))
	return &env{db: database, guard: guard, root: root, loc: loc, worker: w, prober: prober}
}

// index writes name and indexes it the way an older build did: no prober, so
// the node carries no probe_fingerprint and no probed metadata (but a real
// fast_hash and, on Tier 3, a server-computed full_hash).
func (e *env) index(t *testing.T, name, content string) sqlcgen.MediaNode {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(e.root, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	deps := pipeline.ScanDeps{DB: e.db, Guard: e.guard}
	res, err := pipeline.ProcessFile(ctx, deps, e.loc, indexer.Record{Path: path, Size: fi.Size(), ModTime: fi.ModTime()})
	if err != nil {
		t.Fatalf("ProcessFile: %v", err)
	}
	if _, err := pipeline.Commit(ctx, e.db, e.loc.ID, []pipeline.Result{*res}, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	return e.node(t, path)
}

func (e *env) node(t *testing.T, path string) sqlcgen.MediaNode {
	t.Helper()
	n, err := e.db.Reader.GetLiveNodeByPath(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *env) metadataRows(t *testing.T, id int64) int {
	t.Helper()
	rows, err := e.db.Reader.ListNodeMetadata(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return len(rows)
}

func TestProcessBatchRefreshesStaleNodeWithoutTouchingHashes(t *testing.T) {
	e := newEnv(t)
	before := e.index(t, "clip.jpg", "EXIF:Make=DJI\nEXIF:Model=Osmo Action 5\n")
	if before.ProbeFingerprint != "" || before.FullHash == nil || before.FastHash == nil {
		t.Fatalf("seed node = fingerprint %q full %v fast %v; want unstamped with both hashes", before.ProbeFingerprint, before.FullHash, before.FastHash)
	}
	if n := e.metadataRows(t, before.ID); n != 0 {
		t.Fatalf("seed node has %d metadata rows, want 0", n)
	}

	stats, err := e.worker.ProcessBatch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Refreshed != 1 || stats.Failed != 0 || stats.SkippedChanged != 0 {
		t.Fatalf("stats = %+v, want one refreshed", stats)
	}
	after := e.node(t, before.FilePath)
	if after.ID != before.ID || after.NodeUuid != before.NodeUuid {
		t.Fatalf("node identity changed: %d/%s -> %d/%s", before.ID, before.NodeUuid, after.ID, after.NodeUuid)
	}
	if after.ProbeFingerprint != e.prober.Fingerprint() {
		t.Fatalf("probe_fingerprint = %q, want %q", after.ProbeFingerprint, e.prober.Fingerprint())
	}
	if *after.FullHash != *before.FullHash || *after.FastHash != *before.FastHash {
		t.Fatalf("hashes changed: full %s -> %s, fast %s -> %s", *before.FullHash, *after.FullHash, *before.FastHash, *after.FastHash)
	}
	if n := e.metadataRows(t, after.ID); n == 0 {
		t.Fatal("no metadata row from the stub exiftool after the refresh")
	}

	// Nothing stale is left, so the next pass has no work.
	stats, err = e.worker.ProcessBatch(context.Background())
	if err != nil || stats.Refreshed != 0 || stats.SkippedChanged != 0 || stats.Failed != 0 {
		t.Fatalf("second pass = %+v, %v; want idle", stats, err)
	}
}

func TestProcessBatchSkipsAFileChangedSinceIndexing(t *testing.T) {
	e := newEnv(t)
	n := e.index(t, "changed.jpg", "EXIF:Make=GoPro\n")
	// Same size, newer mtime: a scan's job, not a metadata refresh.
	later := time.Unix(n.MtimeUnix, 0).Add(2 * time.Hour)
	if err := os.Chtimes(n.FilePath, later, later); err != nil {
		t.Fatal(err)
	}

	stats, err := e.worker.ProcessBatch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Refreshed != 0 || stats.SkippedChanged != 1 {
		t.Fatalf("stats = %+v, want one skipped as changed", stats)
	}
	after := e.node(t, n.FilePath)
	if after.ProbeFingerprint != "" || after.MtimeUnix != n.MtimeUnix {
		t.Fatalf("changed node was rewritten: fingerprint %q mtime %d (was %d)", after.ProbeFingerprint, after.MtimeUnix, n.MtimeUnix)
	}
	if e.metadataRows(t, n.ID) != 0 {
		t.Fatal("metadata written for a changed file")
	}
}

func TestProcessBatchFailedFileIsLeftBehindForThePass(t *testing.T) {
	e := newEnv(t)
	gone := e.index(t, "a-gone.jpg", "EXIF:Make=Gone\n")
	ok := e.index(t, "b-ok.jpg", "EXIF:Make=Fine\n")
	if err := os.Remove(gone.FilePath); err != nil {
		t.Fatal(err)
	}
	e.worker = NewWorker(pipeline.ScanDeps{DB: e.db, Guard: e.guard, Prober: e.prober}, nil, WithBatchSize(10))
	stats, err := e.worker.ProcessBatch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Failed != 1 || stats.Refreshed != 1 || !stats.PassDone {
		t.Fatalf("stats = %+v, want 1 failed, 1 refreshed, pass done", stats)
	}
	if e.node(t, ok.FilePath).ProbeFingerprint == "" {
		t.Fatal("the readable file was not refreshed behind the failing one")
	}
	// The next pass tries the failure again.
	stats, err = e.worker.ProcessBatch(context.Background())
	if err != nil || stats.Failed != 1 {
		t.Fatalf("next pass = %+v, %v; want the failure retried", stats, err)
	}
}

func TestProcessBatchPausesWhileAScanRuns(t *testing.T) {
	e := newEnv(t)
	n := e.index(t, "paused.jpg", "EXIF:Make=Sony\n")
	ctx := context.Background()
	var job sqlcgen.ScanJob
	if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		job, err = q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{
			StorageLocationID: sql.NullInt64{Int64: e.loc.ID, Valid: true}, Kind: "FULL_SCAN",
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	stats, err := e.worker.ProcessBatch(ctx)
	if err != nil || !stats.Paused || stats.Refreshed != 0 {
		t.Fatalf("during scan = %+v, %v; want paused, nothing refreshed", stats, err)
	}
	if e.node(t, n.FilePath).ProbeFingerprint != "" {
		t.Fatal("refreshed while a scan was running")
	}
	if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error { return q.CompleteScanJob(ctx, job.ID) }); err != nil {
		t.Fatal(err)
	}
	if stats, err = e.worker.ProcessBatch(ctx); err != nil || stats.Refreshed != 1 {
		t.Fatalf("after scan = %+v, %v; want one refreshed", stats, err)
	}
}

func TestWorkerDoesNothingWithoutAProber(t *testing.T) {
	e := newEnv(t)
	e.index(t, "x.jpg", "EXIF:Make=X\n")
	w := NewWorker(pipeline.ScanDeps{DB: e.db, Guard: e.guard}, nil)
	stats, err := w.ProcessBatch(context.Background())
	if err != nil || stats.Refreshed+stats.Failed+stats.SkippedChanged != 0 {
		t.Fatalf("stats = %+v, %v; want nothing", stats, err)
	}
}

func TestStartAndWaitRefreshInTheBackground(t *testing.T) {
	e := newEnv(t)
	n := e.index(t, "bg.jpg", "EXIF:Make=Canon\n")
	ctx, cancel := context.WithCancel(context.Background())
	e.worker.Start(ctx, time.Hour)
	deadline := time.Now().Add(10 * time.Second)
	for e.node(t, n.FilePath).ProbeFingerprint == "" {
		if time.Now().After(deadline) {
			t.Fatal("background worker never refreshed the node")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	e.worker.Wait()                // joins the loop; must return
	e.worker.Start(ctx, time.Hour) // after shutdown: ignored
	e.worker.Wait()
}

// A capture time a person typed in survives a re-probe and a rescan of the
// file, whatever date the file itself carries.
func TestHandSetCaptureTimeSurvivesReprobeAndRescan(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	n := e.index(t, "scan.jpg", "EXIF:Make=Epson\nEXIF:DateTimeOriginal=2001:02:03 04:05:06\nEXIF:OffsetTimeOriginal=+00:00\n")
	handSet := time.Date(1987, 6, 5, 12, 0, 0, 0, time.UTC).Unix()
	if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := q.SetNodeUserCaptureTime(ctx, sqlcgen.SetNodeUserCaptureTimeParams{
			ID: n.ID, CapturedAtUnix: sql.NullInt64{Int64: handSet, Valid: true}, CaptureUtcOffsetMin: sql.NullInt64{Int64: 0, Valid: true},
		}); err != nil {
			return err
		}
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: n.ID, Source: "internal", Key: probe.CaptureTimeSourceMetadataKey, Value: probe.CaptureSourceUser,
		})
	}); err != nil {
		t.Fatal(err)
	}
	check := func(step string) {
		t.Helper()
		got := e.node(t, n.FilePath)
		if got.ID != n.ID || got.CapturedAtUnix.Int64 != handSet || got.CaptureClockOffsetSeconds != 0 {
			t.Fatalf("%s: node %d time %d offset %d, want %d and 0", step, got.ID, got.CapturedAtUnix.Int64, got.CaptureClockOffsetSeconds, handSet)
		}
		src, err := e.db.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{NodeID: n.ID, Source: "internal", Key: probe.CaptureTimeSourceMetadataKey})
		if err != nil || src != probe.CaptureSourceUser {
			t.Fatalf("%s: source = %q, %v; want user", step, src, err)
		}
	}

	stats, err := e.worker.ProcessBatch(ctx)
	if err != nil || stats.Refreshed != 1 {
		t.Fatalf("reprobe = %+v, %v; want one refreshed", stats, err)
	}
	if e.node(t, n.FilePath).ProbeFingerprint == "" {
		t.Fatal("the node was not re-read")
	}
	check("reprobe")

	// A rescan: the same bytes with a newer mtime take the touched branch.
	later := time.Unix(n.MtimeUnix, 0).Add(time.Hour)
	if err := os.Chtimes(n.FilePath, later, later); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(n.FilePath)
	if err != nil {
		t.Fatal(err)
	}
	deps := pipeline.ScanDeps{DB: e.db, Guard: e.guard, Prober: e.prober}
	res, err := pipeline.ProcessFile(ctx, deps, e.loc, indexer.Record{Path: n.FilePath, Size: fi.Size(), ModTime: fi.ModTime()})
	if err != nil {
		t.Fatal(err)
	}
	if res.CapturedAt == nil || res.CapturedAt.Unix() == handSet {
		t.Fatalf("the scan read %v; the test needs a different file date", res.CapturedAt)
	}
	if _, err := pipeline.Commit(ctx, e.db, e.loc.ID, []pipeline.Result{*res}, 0); err != nil {
		t.Fatal(err)
	}
	check("rescan")
}
