package pipeline

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/captureoffset"
	"github.com/s3ntin3l8/branchdam/internal/db"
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
	// Serial: polls a background loop against a wall-clock limit.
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

func runCaptureOffsetWorker(t *testing.T, database *db.DB) {
	t.Helper()
	if err := captureoffset.Process(context.Background(), database, nil); err != nil {
		t.Fatalf("captureoffset.Process: %v", err)
	}
}

// 300 same-uploader geotagged nodes at a few nearby positions in one zone
// inside the window exceed the old flat row cap (50), yet group into a handful
// of places so the position-less node resolves to that zone's offset.
func TestCaptureOffsetBusyDayGroupedNeighbours(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
	aliceID := seedAttributionUser(t, database, "alice", "alice-uid")
	base := time.Date(2026, 8, 7, 22, 49, 0, 0, time.UTC)

	spots := [][2]float64{
		{-7.251, 112.751},
		{-7.254, 112.753},
		{-7.262, 112.748},
		{-7.271, 112.761},
	}
	results := make([]Result, 0, 301)
	for idx := range 300 {
		spot := spots[idx%len(spots)]
		// Vary coordinates slightly within each 2-decimal bucket.
		lat := spot[0] + float64(idx%3)*0.0004
		lon := spot[1] + float64(idx%5)*0.0003
		ts := base.Add(time.Duration(idx-150) * time.Minute)
		results = append(results, offsetResult(fmt.Sprintf("g%03d.jpg", idx), ts, &lat, &lon))
	}
	results = append(results, offsetResult("target.jpg", base, nil, nil))
	if _, err := Commit(ctx, database, locationID, results, aliceID); err != nil {
		t.Fatal(err)
	}

	runCaptureOffsetWorker(t, database)

	target := mustGetLiveNode(t, database, "/exports/target.jpg")
	if !target.CaptureUtcOffsetMin.Valid || target.CaptureUtcOffsetMin.Int64 != 420 {
		t.Fatalf("target offset = %+v; want 420 (Asia/Jakarta)", target.CaptureUtcOffsetMin)
	}
}

// One same-uploader neighbour in a different zone among 300 agreeing ones
// must keep the target offset NULL.
func TestCaptureOffsetBusyDayOneDisagreeingNeighbour(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
	aliceID := seedAttributionUser(t, database, "alice", "alice-uid")
	base := time.Date(2026, 8, 7, 22, 49, 0, 0, time.UTC)

	results := make([]Result, 0, 302)
	for idx := range 300 {
		lat := -7.251 + float64(idx%3)*0.0004
		lon := 112.751 + float64(idx%5)*0.0003
		ts := base.Add(time.Duration(idx-150) * time.Minute)
		results = append(results, offsetResult(fmt.Sprintf("g%03d.jpg", idx), ts, &lat, &lon))
	}
	baliLat, baliLon := -8.65, 115.2
	results = append(results, offsetResult("bali.jpg", base.Add(3*time.Hour), &baliLat, &baliLon))
	results = append(results, offsetResult("target.jpg", base, nil, nil))
	if _, err := Commit(ctx, database, locationID, results, aliceID); err != nil {
		t.Fatal(err)
	}

	runCaptureOffsetWorker(t, database)

	target := mustGetLiveNode(t, database, "/exports/target.jpg")
	if target.CaptureUtcOffsetMin.Valid {
		t.Fatalf("target offset = %+v; want NULL with a disagreeing same-uploader neighbour", target.CaptureUtcOffsetMin)
	}
}

// Neighbours at the same position straddling a daylight-saving change inside
// the window must keep the target offset NULL.
func TestCaptureOffsetNeighboursStraddleDST(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
	aliceID := seedAttributionUser(t, database, "alice", "alice-uid")
	// Europe/Berlin switches from UTC+1 to UTC+2 at 2026-03-29T01:00:00Z.
	dst := time.Date(2026, 3, 29, 1, 0, 0, 0, time.UTC)
	berlinLat, berlinLon := 52.52, 13.4

	results := []Result{
		offsetResult("before.jpg", dst.Add(-30*time.Minute), &berlinLat, &berlinLon),
		offsetResult("after.jpg", dst.Add(30*time.Minute), &berlinLat, &berlinLon),
		offsetResult("target.jpg", dst, nil, nil),
	}
	if _, err := Commit(ctx, database, locationID, results, aliceID); err != nil {
		t.Fatal(err)
	}

	runCaptureOffsetWorker(t, database)

	target := mustGetLiveNode(t, database, "/exports/target.jpg")
	if target.CaptureUtcOffsetMin.Valid {
		t.Fatalf("target offset = %+v; want NULL when neighbours straddle DST", target.CaptureUtcOffsetMin)
	}
}

// MinNeighbours counts files, not groups: one file at one position plus one
// file at another position in the same zone resolves, while a single file
// stays NULL.
func TestCaptureOffsetTwoGroupsOneFileEach(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
	aliceID := seedAttributionUser(t, database, "alice", "alice-uid")
	base := time.Date(2026, 8, 7, 22, 0, 0, 0, time.UTC)
	lat1, lon1 := -7.25, 112.75
	lat2, lon2 := -7.35, 112.80

	if _, err := Commit(ctx, database, locationID, []Result{
		offsetResult("g1.jpg", base.Add(-10*time.Minute), &lat1, &lon1),
		offsetResult("target.jpg", base, nil, nil),
	}, aliceID); err != nil {
		t.Fatal(err)
	}
	runCaptureOffsetWorker(t, database)
	if n := mustGetLiveNode(t, database, "/exports/target.jpg"); n.CaptureUtcOffsetMin.Valid {
		t.Fatalf("single neighbour offset = %+v; want NULL", n.CaptureUtcOffsetMin)
	}

	if _, err := Commit(ctx, database, locationID, []Result{
		offsetResult("g2.jpg", base.Add(10*time.Minute), &lat2, &lon2),
	}, aliceID); err != nil {
		t.Fatal(err)
	}
	runCaptureOffsetWorker(t, database)
	if n := mustGetLiveNode(t, database, "/exports/target.jpg"); !n.CaptureUtcOffsetMin.Valid || n.CaptureUtcOffsetMin.Int64 != 420 {
		t.Fatalf("two positions one file each offset = %+v; want 420", n.CaptureUtcOffsetMin)
	}
}

// Another uploader's disagreeing files must not block a node whose own
// uploader has agreeing neighbours.
func TestCaptureOffsetSameUploaderFirstThroughWorker(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
	aliceID := seedAttributionUser(t, database, "alice", "alice-uid")
	bobID := seedAttributionUser(t, database, "bob", "bob-uid")
	base := time.Date(2026, 8, 7, 22, 0, 0, 0, time.UTC)
	baliLat, baliLon := -8.65, 115.2
	surabayaLat, surabayaLon := -7.25, 112.75

	if _, err := Commit(ctx, database, locationID, []Result{
		offsetResult("a1.jpg", base.Add(-10*time.Minute), &baliLat, &baliLon),
		offsetResult("a2.jpg", base.Add(10*time.Minute), &baliLat, &baliLon),
		offsetResult("target.jpg", base, nil, nil),
	}, aliceID); err != nil {
		t.Fatal(err)
	}
	if _, err := Commit(ctx, database, locationID, []Result{
		offsetResult("b1.jpg", base.Add(-5*time.Minute), &surabayaLat, &surabayaLon),
		offsetResult("b2.jpg", base.Add(5*time.Minute), &surabayaLat, &surabayaLon),
	}, bobID); err != nil {
		t.Fatal(err)
	}

	runCaptureOffsetWorker(t, database)

	target := mustGetLiveNode(t, database, "/exports/target.jpg")
	if !target.CaptureUtcOffsetMin.Valid || target.CaptureUtcOffsetMin.Int64 != 480 {
		t.Fatalf("target offset = %+v; want alice's 480", target.CaptureUtcOffsetMin)
	}
}
