package pipeline

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/captureoffset"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

func offsetResult(name string, at time.Time, lat, lon *float64) Result {
	return Result{
		Path: "/exports/" + name, FileName: name, FileExt: "jpg", Size: 100, ModTime: time.Now(),
		FastHash:   fmt.Sprintf("%016x", len(name)*7919+int(at.Unix()%100000)),
		CapturedAt: &at, CapturedAtSource: probe.CaptureSourceQuickTimeUTC,
		GPSLatitude: lat, GPSLongitude: lon,
	}
}

// A geotagged file gets its offset at ingest (the zone at its position, at
// the capture instant). A file without a position gets its geotagged
// neighbours' offset from the background worker's real run loop once two
// agreeing neighbours exist, however the files arrive, while two files
// without a position never lend each other one and the pass does not loop.
func TestCaptureOffsetThroughIngestAndTheBackgroundPass(t *testing.T) {
	database := openTestDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	surabayaLat, surabayaLon := -7.25, 112.75
	base := time.Date(2026, 8, 7, 22, 0, 0, 0, time.UTC)
	commit := func(r Result) {
		t.Helper()
		if _, err := Commit(ctx, database, locationID, []Result{r}, 0); err != nil {
			t.Fatalf("Commit %s: %v", r.FileName, err)
		}
	}
	offsetOfPath := func(path string) (int64, bool) {
		n := mustGetLiveNode(t, database, path)
		return n.CaptureUtcOffsetMin.Int64, n.CaptureUtcOffsetMin.Valid
	}

	commit(offsetResult("g1.jpg", base, &surabayaLat, &surabayaLon))
	if off, ok := offsetOfPath("/exports/g1.jpg"); !ok || off != 420 {
		t.Fatalf("geotagged file offset = %d, %v; want 420 at ingest", off, ok)
	}
	// Between the geotagged files, with one neighbour only.
	commit(offsetResult("p.jpg", base.Add(10*time.Minute), nil, nil))
	// Two files without a position, a day away from any geotagged one.
	commit(offsetResult("q1.jpg", base.Add(-48*time.Hour), nil, nil))
	commit(offsetResult("q2.jpg", base.Add(-48*time.Hour+time.Minute), nil, nil))

	worker := captureoffset.Start(ctx, database, slog.New(slog.DiscardHandler), nil)
	defer func() { cancel(); worker.Wait() }()

	waitFor := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			worker.Kick()
			if cond() {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", what)
	}
	drained := func() bool {
		ids, err := database.Reader.ListPendingCaptureOffsets(ctx, 10)
		return err == nil && len(ids) == 0
	}
	waitFor("the queue to drain", drained)
	if _, ok := offsetOfPath("/exports/p.jpg"); ok {
		t.Fatal("a file with one geotagged neighbour must stay NULL")
	}

	// The second geotagged neighbour arrives: the position-less file between
	// them is queued and takes their offset.
	commit(offsetResult("g2.jpg", base.Add(20*time.Minute), &surabayaLat, &surabayaLon))
	waitFor("the neighbours' offset", func() bool { off, ok := offsetOfPath("/exports/p.jpg"); return ok && off == 420 })
	waitFor("the queue to drain", drained)

	for _, name := range []string{"q1.jpg", "q2.jpg"} {
		if off, ok := offsetOfPath("/exports/" + name); ok {
			t.Errorf("%s offset = %d; files without a position must not lend each other one", name, off)
		}
	}
	// Nothing re-queues a node whose offset stays NULL: a further pass leaves
	// the queue empty.
	worker.Kick()
	time.Sleep(200 * time.Millisecond)
	if !drained() {
		t.Error("the pass queued work for itself")
	}
}

// A file that states its own offset (exif_offset) records it at ingest, and a
// clock offset configured for its camera makes the server distrust it.
func TestCaptureOffsetFromTheOffsetTheFileStates(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
	at := time.Date(2026, 8, 7, 22, 0, 0, 0, time.UTC)
	stated := 330

	r := offsetResult("stated.jpg", at, nil, nil)
	r.CapturedAtSource = probe.CaptureSourceExifOffset
	r.CaptureFileOffsetMin = &stated
	if _, err := Commit(ctx, database, locationID, []Result{r}, 0); err != nil {
		t.Fatal(err)
	}
	n := mustGetLiveNode(t, database, "/exports/stated.jpg")
	if !n.CaptureUtcOffsetMin.Valid || n.CaptureUtcOffsetMin.Int64 != 330 {
		t.Fatalf("offset = %+v; want the stated 330", n.CaptureUtcOffsetMin)
	}

	// With a clock offset for the camera, the stated offset is not trusted.
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.UpsertCameraClockOffset(ctx, sqlcgen.UpsertCameraClockOffsetParams{Camera: "Cam1", OffsetSeconds: 3600})
	}); err != nil {
		t.Fatal(err)
	}
	r = offsetResult("clocked.jpg", at.Add(time.Hour), nil, nil)
	r.CapturedAtSource = probe.CaptureSourceExifOffset
	r.CaptureFileOffsetMin = &stated
	r.CameraModel = "Cam1"
	if _, err := Commit(ctx, database, locationID, []Result{r}, 0); err != nil {
		t.Fatal(err)
	}
	n = mustGetLiveNode(t, database, "/exports/clocked.jpg")
	if n.CaptureUtcOffsetMin.Valid {
		t.Fatalf("offset = %+v; a clock offset applies, so the file's own is skipped", n.CaptureUtcOffsetMin)
	}
}

// A node with both an EXIF fix and a DJI sidecar fix resolves from the EXIF
// fix, whichever has the lower latitude.
func TestCaptureOffsetOwnPositionPrefersExifOverSidecar(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
	at := time.Date(2026, 8, 7, 12, 0, 0, 0, time.UTC)
	berlinLat, berlinLon := 52.52, 13.4

	if _, err := Commit(ctx, database, locationID, []Result{offsetResult("both.jpg", at, &berlinLat, &berlinLon)}, 0); err != nil {
		t.Fatal(err)
	}
	n := mustGetLiveNode(t, database, "/exports/both.jpg")
	if _, err := database.ExecInTx(ctx, `INSERT INTO node_locations(node_id,lat,lon,source,source_node_id,geocoder_version)
 VALUES(?,?,?,'dji_srt',?,1)`, n.ID, 1.0, 104.0, n.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if _, _, err := captureoffset.ApplyOwn(ctx, q, n.ID); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	n = mustGetLiveNode(t, database, "/exports/both.jpg")
	if !n.CaptureUtcOffsetMin.Valid || n.CaptureUtcOffsetMin.Int64 != 120 {
		t.Fatalf("offset = %+v; want Berlin summer time 120 (the EXIF fix), not the sidecar's 480", n.CaptureUtcOffsetMin)
	}
}

// A neighbour holding both an EXIF and a sidecar fix is one neighbour, read at
// its EXIF fix: it cannot satisfy MinNeighbours alone, and its two positions
// cannot disagree with each other.
func TestCaptureOffsetDualSourceNeighbourCountsOnce(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
	base := time.Date(2026, 8, 7, 12, 0, 0, 0, time.UTC)
	berlinLat, berlinLon := 52.52, 13.4
	if _, err := Commit(ctx, database, locationID, []Result{
		offsetResult("both.jpg", base, &berlinLat, &berlinLon),
		offsetResult("p.jpg", base.Add(5*time.Minute), nil, nil),
	}, 0); err != nil {
		t.Fatal(err)
	}
	both := mustGetLiveNode(t, database, "/exports/both.jpg")
	if _, err := database.ExecInTx(ctx, `INSERT INTO node_locations(node_id,lat,lon,source,source_node_id,geocoder_version)
 VALUES(?,?,?,'dji_srt',?,1)`, both.ID, 1.0, 104.0, both.ID); err != nil {
		t.Fatal(err)
	}
	p := mustGetLiveNode(t, database, "/exports/p.jpg")
	var off int
	var ok bool
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		in, _, err := captureoffset.Load(ctx, q, p.ID, true)
		if err != nil {
			return err
		}
		if len(in.Neighbours) != 1 {
			t.Errorf("neighbour rows = %d; want 1 for one node with two fixes", len(in.Neighbours))
		}
		off, ok = captureoffset.Resolve(in)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatalf("one neighbour node lent offset %d; want none", off)
	}
}
