package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/tzbackfill"
)

func ptrF(v float64) *float64 { return &v }

// TestCaptureTZBackfillRoute starts the backfill through its route and checks
// that zone-less capture times move by their zone (GPS, camera, default), that
// times with an explicit offset are left alone, that a second run changes
// nothing, and that only an admin may start it.
func TestCaptureTZBackfillRoute(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	adminCookie, adminID := mintSessionForUser(t, database, srv.localAuth.users, "tzadmin", true, "local")
	userCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "tzuser", false, "local")

	var locID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "tz", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		locID = loc.ID
		return err
	}))

	wall := time.Date(2017, 7, 22, 15, 23, 29, 0, time.UTC)
	mk := func(path, hash, serial, source string, lat, lon *float64) pipeline.Result {
		w := wall
		return pipeline.Result{
			Path: path, FileName: path[1:], FileExt: "mov", Size: 1, ModTime: wall, FastHash: hash,
			CapturedAt: &w, CapturedAtSource: source, SerialNumber: serial, CameraModel: "Canon EOS 600D",
			GPSLatitude: lat, GPSLongitude: lon,
		}
	}
	results := []pipeline.Result{
		mk("/bali.mov", "aaaaaaaaaaaaaaa1", "1", probe.CaptureSourceExifLocal, ptrF(-8.65), ptrF(115.2167)),
		mk("/camera.mov", "aaaaaaaaaaaaaaa2", "TOKYO", probe.CaptureSourceExifLocal, nil, nil),
		mk("/default.mov", "aaaaaaaaaaaaaaa3", "2", probe.CaptureSourceExifLocal, nil, nil),
		mk("/offset.mov", "aaaaaaaaaaaaaaa4", "3", probe.CaptureSourceExifOffset, ptrF(-8.65), ptrF(115.2167)),
	}
	// Committed WITHOUT zone resolution: what a library indexed before the
	// feature holds (the wall time read as UTC).
	_, err := pipeline.Commit(ctx, database, locID, results, 0)
	require.NoError(t, err)

	zs := pipeline.ZoneSettings{
		Cameras: []config.CameraTimezone{{Camera: "TOKYO", Timezone: "Asia/Tokyo"}},
		Default: "Europe/Berlin",
	}
	worker := tzbackfill.New(database, nil, func() pipeline.ZoneSettings { return zs }, nil, tzbackfill.WithBatchSize(2))
	worker.Start(ctx)
	t.Cleanup(worker.Wait)
	srv.captureTZ = worker

	handler := srv.Handler()
	post := func(cookie string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/metadata/capture-timezone/backfill", cookie, nil))
		return rr
	}
	require.Equal(t, http.StatusForbidden, post(userCookie).Code)

	runAndWait := func() int64 {
		t.Helper()
		rr := post(adminCookie)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var body struct {
			JobID int64 `json:"jobId"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
		require.Eventually(t, func() bool {
			job, err := database.Reader.GetScanJob(ctx, body.JobID)
			require.NoError(t, err)
			return job.State == "COMPLETED"
		}, 2*time.Minute, 20*time.Millisecond)
		return body.JobID
	}

	jobID := runAndWait()
	job, err := database.Reader.GetScanJob(ctx, jobID)
	require.NoError(t, err)
	require.Equal(t, tzbackfill.JobKind, job.Kind)
	require.EqualValues(t, 3, job.FilesSeen)
	require.EqualValues(t, 3, job.FilesHashed) // times moved
	entries, _, err := srv.audit.ListActivity(ctx, audit.Filter{}, 1, 0)
	require.NoError(t, err)
	require.Equal(t, audit.EventCaptureTZBackfillRun, entries[0].Event)
	require.EqualValues(t, adminID, job.StartedByUserID.Int64)

	check := func(path string, shiftSec int64, zone, source string) {
		t.Helper()
		node, err := database.Reader.GetLiveNodeByPath(ctx, path)
		require.NoError(t, err)
		require.Equal(t, wall.Unix()+shiftSec, node.CapturedAtUnix.Int64, path)
		tz, err := database.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{NodeID: node.ID, Source: "internal", Key: pipeline.CaptureTZMetadataKey})
		if zone == "" {
			require.Error(t, err, path)
			return
		}
		require.NoError(t, err, path)
		require.Equal(t, zone, tz, path)
		src, err := database.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{NodeID: node.ID, Source: "internal", Key: pipeline.CaptureTZSourceMetadataKey})
		require.NoError(t, err)
		require.Equal(t, source, src, path)
	}
	check("/bali.mov", -8*3600, "Asia/Makassar", "gps")
	check("/camera.mov", -9*3600, "Asia/Tokyo", "camera")
	check("/default.mov", -2*3600, "Europe/Berlin", "default")
	check("/offset.mov", 0, "", "")

	// Idempotent: a second run must not shift anything again.
	jobID = runAndWait()
	job, err = database.Reader.GetScanJob(ctx, jobID)
	require.NoError(t, err)
	require.EqualValues(t, 3, job.FilesSeen)
	require.EqualValues(t, 0, job.FilesHashed)
	check("/bali.mov", -8*3600, "Asia/Makassar", "gps")
	check("/camera.mov", -9*3600, "Asia/Tokyo", "camera")
	check("/default.mov", -2*3600, "Europe/Berlin", "default")

	// Changing the default zone and re-running re-reads from the wall time,
	// not from the already corrected instant.
	zs.Default = "Asia/Tokyo"
	runAndWait()
	check("/default.mov", -9*3600, "Asia/Tokyo", "default")
	check("/bali.mov", -8*3600, "Asia/Makassar", "gps")

	// A node placed by its own GPS keeps its zone when that evidence is
	// unreadable on a later run (here: the position rows are gone, as when a
	// .srt sidecar is offline), rather than falling through to the default.
	bali, err := database.Reader.GetLiveNodeByPath(ctx, "/bali.mov")
	require.NoError(t, err)
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, key := range []string{"Composite:GPSLatitude", "Composite:GPSLongitude"} {
			if err := q.DeleteNodeMetadataKey(ctx, sqlcgen.DeleteNodeMetadataKeyParams{NodeID: bali.ID, Source: "exiftool", Key: key}); err != nil {
				return err
			}
		}
		return nil
	}))
	runAndWait()
	check("/bali.mov", -8*3600, "Asia/Makassar", "gps")

	// Re-reading tags (the inherit-metadata path) must not drop the recorded
	// zone, or the next run would read the corrected instant as a wall time
	// and shift it again.
	require.NoError(t, pipeline.PersistExifMetadata(ctx, database, bali.ID, &probe.ExifResult{
		CapturedAtSource: probe.CaptureSourceExifLocal,
	}, nil))
	check("/bali.mov", -8*3600, "Asia/Makassar", "gps")
	runAndWait()
	check("/bali.mov", -8*3600, "Asia/Makassar", "gps")

	// A re-read that derives no internal rows at all (no parseable date tag
	// survived) must keep the recorded zone too, not panic on an empty set.
	require.NoError(t, pipeline.PersistExifMetadata(ctx, database, bali.ID, &probe.ExifResult{}, nil))
	tz, err := database.Reader.ListNodeMetadata(ctx, bali.ID)
	require.NoError(t, err)
	got := map[string]string{}
	for _, m := range tz {
		if m.Source == "internal" {
			got[m.Key] = m.Value
		}
	}
	require.Equal(t, "Asia/Makassar", got[pipeline.CaptureTZMetadataKey])
	require.Equal(t, "gps", got[pipeline.CaptureTZSourceMetadataKey])
	runAndWait()
	check("/bali.mov", -8*3600, "Asia/Makassar", "gps")

	// One job at a time.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{Kind: tzbackfill.JobKind})
		return err
	}))
	require.Equal(t, http.StatusConflict, post(adminCookie).Code)
}

func TestCaptureTZBackfill_InvalidatesUploadCapturedAtWhenChanged(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "tzadmin2", true, "local")

	var locID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "tz-upload", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE",
		})
		locID = loc.ID
		return err
	}))

	wall := time.Date(2017, 7, 22, 15, 23, 29, 0, time.UTC)
	uploadTs := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC).Unix()
	results := []pipeline.Result{
		{
			Path: "/shifted.mov", FileName: "shifted.mov", FileExt: "mov", Size: 1, ModTime: wall,
			FastHash: "bbbbbbbbbbbbbbb1", CapturedAt: &wall, CapturedAtSource: probe.CaptureSourceExifLocal,
			SerialNumber: "SHIFT", CameraModel: "CamA", UploadCameraModel: "CamA", UploadCapturedAtUnix: &uploadTs,
		},
		{
			Path: "/unchanged.mov", FileName: "unchanged.mov", FileExt: "mov", Size: 1, ModTime: wall,
			FastHash: "bbbbbbbbbbbbbbb2", CapturedAt: &wall, CapturedAtSource: probe.CaptureSourceExifLocal,
			SerialNumber: "UTC_CAM", CameraModel: "CamB", UploadCameraModel: "CamB", UploadCapturedAtUnix: &uploadTs,
		},
	}
	_, err := pipeline.Commit(ctx, database, locID, results, 0)
	require.NoError(t, err)

	zs := pipeline.ZoneSettings{
		Cameras: []config.CameraTimezone{{Camera: "UTC_CAM", Timezone: "UTC"}},
		Default: "Europe/Berlin",
	}
	worker := tzbackfill.New(database, nil, func() pipeline.ZoneSettings { return zs }, nil, tzbackfill.WithBatchSize(10))
	worker.Start(ctx)
	t.Cleanup(worker.Wait)
	srv.captureTZ = worker

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/metadata/capture-timezone/backfill", adminCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var body struct {
		JobID int64 `json:"jobId"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
	require.Eventually(t, func() bool {
		job, err := database.Reader.GetScanJob(ctx, body.JobID)
		require.NoError(t, err)
		return job.State == "COMPLETED"
	}, 2*time.Minute, 20*time.Millisecond)

	shifted, err := database.Reader.GetLiveNodeByPath(ctx, "/shifted.mov")
	require.NoError(t, err)
	require.Equal(t, wall.Unix()-2*3600, shifted.CapturedAtUnix.Int64)
	require.False(t, shifted.UploadCapturedAtUnix.Valid)

	unchanged, err := database.Reader.GetLiveNodeByPath(ctx, "/unchanged.mov")
	require.NoError(t, err)
	require.Equal(t, wall.Unix(), unchanged.CapturedAtUnix.Int64)
	require.True(t, unchanged.UploadCapturedAtUnix.Valid)
	require.Equal(t, uploadTs, unchanged.UploadCapturedAtUnix.Int64)
}

// A node stored as Etc/GMT/gps from a 0, 0 position (what scans did before
// 0, 0 counted as no fix) moves to the default zone on the next backfill.
func TestCaptureTZBackfill_ZeroZeroPositionMovesToDefault(t *testing.T) {
	t.Parallel()
	_, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	var locID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "tz0", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS"})
		locID = loc.ID
		return err
	}))
	wall := time.Date(2026, 8, 9, 6, 1, 38, 0, time.UTC)
	_, err := pipeline.Commit(ctx, database, locID, []pipeline.Result{{
		Path: "/zero.dng", FileName: "zero.dng", FileExt: "dng", Size: 1, ModTime: wall, FastHash: "bbbbbbbbbbbbbbb1",
		CapturedAt: &wall, CapturedAtSource: probe.CaptureSourceExifLocal,
		GPSLatitude: ptrF(0), GPSLongitude: ptrF(0),
	}}, 0)
	require.NoError(t, err)
	node, err := database.Reader.GetLiveNodeByPath(ctx, "/zero.dng")
	require.NoError(t, err)
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for k, v := range map[string]string{pipeline.CaptureTZMetadataKey: "Etc/GMT", pipeline.CaptureTZSourceMetadataKey: "gps"} {
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: node.ID, Source: "internal", Key: k, Value: v}); err != nil {
				return err
			}
		}
		return nil
	}))

	worker := tzbackfill.New(database, nil, func() pipeline.ZoneSettings { return pipeline.ZoneSettings{Default: "Europe/Berlin"} }, nil)
	worker.Start(ctx)
	t.Cleanup(worker.Wait)
	jobID, err := worker.StartBackfill(ctx, 0)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		job, err := database.Reader.GetScanJob(ctx, jobID)
		require.NoError(t, err)
		return job.State == "COMPLETED"
	}, 2*time.Minute, 20*time.Millisecond)

	node, err = database.Reader.GetLiveNodeByPath(ctx, "/zero.dng")
	require.NoError(t, err)
	require.Equal(t, wall.Add(-2*time.Hour).Unix(), node.CapturedAtUnix.Int64)
	zone, err := database.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{NodeID: node.ID, Source: "internal", Key: pipeline.CaptureTZMetadataKey})
	require.NoError(t, err)
	require.Equal(t, "Europe/Berlin", zone)
	src, err := database.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{NodeID: node.ID, Source: "internal", Key: pipeline.CaptureTZSourceMetadataKey})
	require.NoError(t, err)
	require.Equal(t, "default", src)
}

// A DJI clip whose only position is a 0, 0 .srt fix (no own GPS rows) and
// that was stored as Etc/GMT/gps moves to the default zone: a parsed 0, 0 fix
// is a read "no fix", unlike an unreadable sidecar, which keeps the zone.
func TestCaptureTZBackfill_ZeroZeroSidecarMovesToDefault(t *testing.T) {
	t.Parallel()
	_, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	root := t.TempDir()
	srt := "1\n00:00:00,000 --> 00:00:00,033\n<font size=\"28\">FrameCnt: 1, DiffTime: 33ms\n2025-01-05 10:00:00.000\n" +
		"[iso: 100] [latitude: 0.0] [longitude: 0.0] [rel_alt: 6.500 abs_alt: 20.000] </font>\n"
	vid := filepath.Join(root, "DJI_0003.MP4")
	require.NoError(t, os.WriteFile(vid, []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "DJI_0003.SRT"), []byte(srt), 0o644))
	var locID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "tzsrt", RootPath: root, Tier: "TIER2_EXPORTS"})
		locID = loc.ID
		return err
	}))
	guard := storage.NewGuard([]storage.Location{{ID: locID, Name: "tzsrt", RootPath: root, Tier: "TIER2_EXPORTS"}})
	wall := time.Date(2026, 8, 9, 6, 1, 38, 0, time.UTC)
	_, err := pipeline.Commit(ctx, database, locID, []pipeline.Result{{
		Path: vid, FileName: "DJI_0003.MP4", FileExt: "mp4", Size: 1, ModTime: wall, FastHash: "bbbbbbbbbbbbbbb2",
		CapturedAt: &wall, CapturedAtSource: probe.CaptureSourceExifLocal,
	}}, 0)
	require.NoError(t, err)
	node, err := database.Reader.GetLiveNodeByPath(ctx, vid)
	require.NoError(t, err)
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for k, v := range map[string]string{pipeline.CaptureTZMetadataKey: "Etc/GMT", pipeline.CaptureTZSourceMetadataKey: "gps"} {
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: node.ID, Source: "internal", Key: k, Value: v}); err != nil {
				return err
			}
		}
		return nil
	}))

	worker := tzbackfill.New(database, guard, func() pipeline.ZoneSettings { return pipeline.ZoneSettings{Default: "Europe/Berlin"} }, nil)
	worker.Start(ctx)
	t.Cleanup(worker.Wait)
	jobID, err := worker.StartBackfill(ctx, 0)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		job, err := database.Reader.GetScanJob(ctx, jobID)
		require.NoError(t, err)
		return job.State == "COMPLETED"
	}, 2*time.Minute, 20*time.Millisecond)

	node, err = database.Reader.GetLiveNodeByPath(ctx, vid)
	require.NoError(t, err)
	require.Equal(t, wall.Add(-2*time.Hour).Unix(), node.CapturedAtUnix.Int64)
	zone, err := database.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{NodeID: node.ID, Source: "internal", Key: pipeline.CaptureTZMetadataKey})
	require.NoError(t, err)
	require.Equal(t, "Europe/Berlin", zone)
}

// A zone-less file ingested under the default zone before its geotagged
// neighbours existed is corrected by the next backfill run, once two
// neighbours with first-hand points and a shared offset have arrived. A file
// whose zone came from neighbours is never itself used as one.
func TestCaptureTZBackfillInfersZoneFromNeighbours(t *testing.T) {
	t.Parallel()
	_, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	var locID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "tzn", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS"})
		locID = loc.ID
		return err
	}))
	zs := pipeline.ZoneSettings{Default: "Europe/Berlin"}
	wall := time.Date(2026, 8, 8, 7, 55, 51, 0, time.UTC)
	commit := func(r pipeline.Result) int64 {
		_, err := pipeline.Commit(ctx, database, locID, []pipeline.Result{r}, 0)
		require.NoError(t, err)
		n, err := database.Reader.GetLiveNodeByPath(ctx, r.Path)
		require.NoError(t, err)
		return n.ID
	}
	// The Fuji clip arrives first: no neighbours yet, so the default applies.
	fw := wall
	fuji := pipeline.Result{Path: "/fuji.mov", FileName: "fuji.mov", FileExt: "mov", Size: 1, ModTime: wall, FastHash: "cccccccccccccc01", CapturedAt: &fw, CapturedAtSource: probe.CaptureSourceExifLocal}
	pipeline.ResolveCaptureZone(&fuji, zs, pipeline.ZoneInput{})
	require.Equal(t, pipeline.CaptureTZDefault, fuji.CaptureTZSource)
	fujiID := commit(fuji)

	// Then two geotagged phone clips (explicit instants) in East Java.
	for i, p := range []string{"/phone1.mov", "/phone2.mov"} {
		at := time.Date(2026, 8, 8, 1, 10+i*30, 0, 0, time.UTC) // 08:10 and 08:40 in UTC+7
		id := commit(pipeline.Result{Path: p, FileName: p[1:], FileExt: "mov", Size: 1, ModTime: at, FastHash: "cccccccccccccc1" + string(rune('0'+i)), CapturedAt: &at, CapturedAtSource: probe.CaptureSourceQuickTimeUTC})
		require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
			_, err := q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{NodeID: id, Lat: -7.25, Lon: 112.75, Source: "exif", GeocoderVersion: 1})
			return err
		}))
	}

	// A stale pending suggestion computed under the old instant is expired
	// and onMoved is invoked so the suggestion pass rewinds for the node.
	var staleID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		s, err := q.InsertLocationSuggestion(ctx, sqlcgen.InsertLocationSuggestionParams{
			NodeID: fujiID, Lat: 52.52, Lon: 13.4, BasisNodeID: fujiID, EvidenceJson: `{"mode":"nearest"}`,
		})
		staleID = s
		return err
	}))
	require.NotZero(t, staleID)
	var movedPaths []string
	worker := tzbackfill.New(database, nil, func() pipeline.ZoneSettings { return zs }, nil,
		tzbackfill.WithOnMoved(func(moved []string) { movedPaths = append(movedPaths, moved...) }))
	worker.Start(ctx)
	t.Cleanup(worker.Wait)
	jobID, err := worker.StartBackfill(ctx, 0)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		job, err := database.Reader.GetScanJob(ctx, jobID)
		require.NoError(t, err)
		return job.State == "COMPLETED"
	}, 2*time.Minute, 20*time.Millisecond)
	require.Equal(t, []string{"/fuji.mov"}, movedPaths)
	_, err = database.Reader.GetPendingLocationSuggestionForNode(ctx, fujiID)
	require.ErrorIs(t, err, sql.ErrNoRows, "stale pending suggestion should expire when capture time moves")

	node, err := database.Reader.GetLiveNodeByPath(ctx, "/fuji.mov")
	require.NoError(t, err)
	require.Equal(t, fujiID, node.ID)
	require.Equal(t, wall.Unix()-7*3600, node.CapturedAtUnix.Int64)
	for key, want := range map[string]string{pipeline.CaptureTZMetadataKey: "Asia/Jakarta", pipeline.CaptureTZSourceMetadataKey: pipeline.CaptureTZNeighbours} {
		got, err := database.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{NodeID: node.ID, Source: "internal", Key: key})
		require.NoError(t, err)
		require.Equal(t, want, got)
	}

	// A second run changes nothing (idempotent).
	jobID, err = worker.StartBackfill(ctx, 0)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		job, err := database.Reader.GetScanJob(ctx, jobID)
		require.NoError(t, err)
		return job.State == "COMPLETED"
	}, 2*time.Minute, 20*time.Millisecond)
	job, err := database.Reader.GetScanJob(ctx, jobID)
	require.NoError(t, err)
	require.EqualValues(t, 0, job.FilesHashed)
}
