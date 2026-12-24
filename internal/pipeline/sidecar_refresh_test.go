package pipeline

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// TestSidecarOwners pins the reverse lookup (#733): both naming forms find
// their media file, a "<stem>.xmp" edit skips a file that has its own,
// preferred "<name>.<ext>.xmp", non-media files, symlinks and non-xmp
// inputs never qualify, and a media file with no settled node (new, or
// still being copied in) is left to its own event rather than hashed here.
func TestSidecarOwners(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"IMG_1.CR2", "IMG_1.jpg", "IMG_1.xmp", "IMG_1.txt",
		"IMG_2.CR2", "IMG_2.CR2.xmp", "IMG_2.xmp",
		"IMG_10.CR2",
	} {
		writeFile(t, filepath.Join(dir, name), name)
	}
	if err := os.Symlink(filepath.Join(dir, "IMG_1.CR2"), filepath.Join(dir, "IMG_1.NEF")); err != nil {
		t.Fatal(err)
	}
	locationID := seedPipelineLocation(t, database, dir)
	deps := scanTestDeps(t, database, dir, locationID)
	loc := storage.Location{ID: locationID, Name: "sidecar-owners-test", RootPath: dir, Tier: "TIER2_EXPORTS"}
	jobID, err := RunScan(context.Background(), deps, loc)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("scan state = %q (last_error=%v)", job.State, job.LastError)
	}
	// Arrives after the scan: no node yet, so never an owner to refresh.
	writeFile(t, filepath.Join(dir, "IMG_1.ARW"), "unindexed")

	finder := newSidecarOwnerFinder()
	paths := func(sidecar string) []string {
		var out []string
		for _, rec := range finder.owners(context.Background(), deps, filepath.Join(dir, sidecar)) {
			out = append(out, filepath.Base(rec.Path))
		}
		return out
	}
	cases := map[string][]string{
		"IMG_1.xmp":     {"IMG_1.CR2", "IMG_1.jpg"},
		"IMG_2.CR2.xmp": {"IMG_2.CR2"},
		"IMG_2.xmp":     nil, // IMG_2.CR2 reads IMG_2.CR2.xmp, never this one
		"IMG_1.CR2":     nil, // not a sidecar
		"missing.xmp":   nil,
	}
	for sidecar, want := range cases {
		if got := paths(sidecar); !slices.Equal(got, want) {
			t.Errorf("owners(%s) = %q, want %q", sidecar, got, want)
		}
	}

	owners := finder.owners(context.Background(), deps, filepath.Join(dir, "IMG_2.CR2.xmp"))
	info, err := os.Lstat(filepath.Join(dir, "IMG_2.CR2"))
	if err != nil {
		t.Fatal(err)
	}
	if len(owners) != 1 || owners[0].Size != info.Size() || !owners[0].ModTime.Equal(info.ModTime()) {
		t.Errorf("owner record = %+v, want size %d mtime %v", owners, info.Size(), info.ModTime())
	}
}

// sidecarRefreshFixture builds a probe-able media file ("fixture.jpg") with
// a sidecar named sidecarName ("fixture.xmp" or "fixture.jpg.xmp") carrying
// rating, and indexes the location with a full scan.
func sidecarRefreshFixture(t *testing.T, sidecarName, rating string) (database *db.DB, deps ScanDeps, loc storage.Location, media, sidecar string) {
	t.Helper()
	exiftoolPath := requireTool(t, "exiftool")
	database = openTestDB(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	media = makeTaggedFixtureJPEG(t, root)
	sidecar = filepath.Join(root, sidecarName)
	writeRatingSidecar(t, exiftoolPath, sidecar, rating)

	locationID := seedPipelineLocation(t, database, root)
	deps = scanTestDeps(t, database, root, locationID)
	loc = storage.Location{ID: locationID, Name: "sidecar-refresh-test", RootPath: root, Tier: "TIER2_EXPORTS"}
	jobID, err := RunScan(context.Background(), deps, loc)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("full scan state = %q (last_error=%v)", job.State, job.LastError)
	}
	if got := mediaRating(t, database, media); got != rating {
		t.Fatalf("after full scan XMP:Rating = %q, want %q", got, rating)
	}
	return database, deps, loc, media, sidecar
}

func writeRatingSidecar(t *testing.T, exiftoolPath, sidecar, rating string) {
	t.Helper()
	_ = os.Remove(sidecar)
	cmd := exec.Command(exiftoolPath, "-XMP-xmp:Rating="+rating, sidecar)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("write sidecar: %v\n%s", err, out)
	}
}

func mediaRating(t *testing.T, database *db.DB, path string) string {
	t.Helper()
	node := mustGetLiveNode(t, database, path)
	v, err := database.Reader.GetNodeMetadataValue(context.Background(), sqlcgen.GetNodeMetadataValueParams{
		NodeID: node.ID, Source: "exiftool", Key: "XMP:Rating",
	})
	if err != nil {
		t.Fatalf("GetNodeMetadataValue XMP:Rating: %v", err)
	}
	return v
}

// TestSweepSidecarEditRefreshesMediaRating is #733's acceptance criterion
// for the sweep: only the sidecar changes, the media file's own size and
// mtime don't (so the differential sweep would otherwise just touch it),
// and its XMP:Rating still updates within the same sweep -- for both
// sidecar naming forms.
func TestSweepSidecarEditRefreshesMediaRating(t *testing.T) {
	t.Parallel()
	for _, sidecarName := range []string{"fixture.xmp", "fixture.jpg.xmp"} {
		t.Run(sidecarName, func(t *testing.T) {
			database, deps, loc, media, sidecar := sidecarRefreshFixture(t, sidecarName, "2")
			before := mustGetLiveNode(t, database, media)

			waitForNextSecond(t)
			writeRatingSidecar(t, requireTool(t, "exiftool"), sidecar, "5")

			jobID, err := RunSweep(context.Background(), deps, loc)
			if err != nil {
				t.Fatalf("RunSweep: %v", err)
			}
			job := waitJobDone(t, database, jobID)
			if job.State != "COMPLETED" {
				t.Fatalf("sweep state = %q (last_error=%v)", job.State, job.LastError)
			}
			if job.FilesFailed != 0 {
				t.Errorf("sweep files_failed = %d, want 0", job.FilesFailed)
			}
			if job.FilesSeen != 2 {
				t.Errorf("sweep files_seen = %d, want 2 (the refresh must not count the media file twice)", job.FilesSeen)
			}
			if got := mediaRating(t, database, media); got != "5" {
				t.Errorf("after sweep XMP:Rating = %q, want 5 (the edited sidecar's value)", got)
			}
			if after := mustGetLiveNode(t, database, media); after.ID != before.ID {
				t.Errorf("media node id changed %d -> %d, want the same node refreshed in place", before.ID, after.ID)
			}
		})
	}
}

func TestSweepSidecarConflictsClearWhenValuesAgree(t *testing.T) {
	t.Parallel()
	database, deps, loc, media, sidecar := sidecarRefreshFixture(t, "fixture.jpg.xmp", "1")
	exiftool := requireTool(t, "exiftool")
	ctx := context.Background()
	sweep := func() {
		t.Helper()
		jobID, err := RunSweep(ctx, deps, loc)
		if err != nil {
			t.Fatal(err)
		}
		if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" || job.FilesFailed != 0 {
			t.Fatalf("sweep failed: %+v", job)
		}
	}
	waitForNextSecond(t)
	if out, err := exec.Command(exiftool, "-overwrite_original", "-XMP:Rating=5", media).CombinedOutput(); err != nil {
		t.Fatalf("write embedded rating: %v\n%s", err, out)
	}
	sweep()
	node := mustGetLiveNode(t, database, media)
	conflicts, err := database.Reader.ListNodeMetadataConflicts(ctx, node.ID)
	if err != nil || len(conflicts) != 1 {
		t.Fatalf("initial conflicts = %v, err %v, want one rating conflict", conflicts, err)
	}
	if got := conflicts[0]; got.Key != "internal:conflict:rating" || got.EmbeddedValue != "5" || got.SidecarValue != "1" {
		t.Fatalf("rating conflict = %+v, want embedded 5 and sidecar 1", got)
	}
	if got := mediaRating(t, database, media); got != "1" {
		t.Errorf("effective rating = %q, want sidecar rating 1", got)
	}

	waitForNextSecond(t)
	writeRatingSidecar(t, exiftool, sidecar, "5")
	sweep()
	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Source == "internal" && strings.HasPrefix(row.Key, "internal:conflict") {
			t.Errorf("stale conflict row: %+v", row)
		}
	}
	if got := mediaRating(t, database, media); got != "5" {
		t.Errorf("effective rating = %q, want sidecar rating 5", got)
	}
}

// TestSweepSidecarAndMediaBothChangedSubmitsMediaOnce covers the overlap:
// when the media file changed too, its own walk visit already re-probes it
// (reading the new sidecar), and the refresh must not submit it again -- a
// duplicate key would be refused by the pool and counted as failed.
func TestSweepSidecarAndMediaBothChangedSubmitsMediaOnce(t *testing.T) {
	t.Parallel()
	exiftoolPath := requireTool(t, "exiftool")
	database, deps, loc, media, sidecar := sidecarRefreshFixture(t, "fixture.xmp", "2")

	waitForNextSecond(t)
	writeRatingSidecar(t, exiftoolPath, sidecar, "3")
	if out, err := exec.Command(exiftoolPath, "-overwrite_original", "-EXIF:Make=CANON", media).CombinedOutput(); err != nil {
		t.Fatalf("retag media: %v\n%s", err, out)
	}

	jobID, err := RunSweep(context.Background(), deps, loc)
	if err != nil {
		t.Fatalf("RunSweep: %v", err)
	}
	job := waitJobDone(t, database, jobID)
	if job.State != "COMPLETED" || job.FilesFailed != 0 {
		t.Fatalf("sweep state = %q files_failed = %d (last_error=%v), want COMPLETED and 0", job.State, job.FilesFailed, job.LastError)
	}
	if got := mediaRating(t, database, media); got != "3" {
		t.Errorf("after sweep XMP:Rating = %q, want 3", got)
	}
}

// TestWatchSidecarEditRefreshesMediaRating is the watcher counterpart: one
// event for the edited sidecar queues its media file on the same watch
// queue, and draining that queue re-probes it.
func TestWatchSidecarEditRefreshesMediaRating(t *testing.T) {
	t.Parallel()
	database, deps, loc, media, sidecar := sidecarRefreshFixture(t, "fixture.jpg.xmp", "2")
	before := mustGetLiveNode(t, database, media)

	writeRatingSidecar(t, requireTool(t, "exiftool"), sidecar, "4")
	info, err := os.Stat(sidecar)
	if err != nil {
		t.Fatal(err)
	}

	w := NewWatcherSupervisor(deps, nil)
	var seen, hashed, failed, edgesCreated atomic.Int32
	item := watchItem{rec: indexer.Record{Path: sidecar, Size: info.Size(), ModTime: info.ModTime()}}
	if bumped, abandoned := w.consumeOne(context.Background(), loc, item, &seen, &hashed, &failed, &edgesCreated); !bumped || abandoned {
		t.Fatalf("consumeOne = bumped %v abandoned %v, want true, false", bumped, abandoned)
	}
	work := newWatchWork(nil, loc.RootPath, nil)
	w.enqueueSidecarOwners(context.Background(), work, item)
	if n := work.backlogLen(); n != 1 {
		t.Fatalf("queued owners = %d, want 1 (the media file)", n)
	}
	work.close()
	for {
		owner, ok := work.dequeue()
		if !ok {
			break
		}
		if owner.rec.Path != media {
			t.Errorf("queued owner = %q, want %q", owner.rec.Path, media)
		}
		w.consumeOne(context.Background(), loc, owner, &seen, &hashed, &failed, &edgesCreated)
	}
	if failed.Load() != 0 {
		t.Errorf("failed = %d, want 0", failed.Load())
	}
	if seen.Load() != 2 {
		t.Errorf("seen = %d, want 2 (the sidecar and its media file)", seen.Load())
	}
	if got := mediaRating(t, database, media); got != "4" {
		t.Errorf("after watch event XMP:Rating = %q, want 4 (the edited sidecar's value)", got)
	}
	if after := mustGetLiveNode(t, database, media); after.ID != before.ID {
		t.Errorf("media node id changed %d -> %d, want the same node refreshed in place", before.ID, after.ID)
	}
}
