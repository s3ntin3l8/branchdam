package pipeline

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// Surabaya (UTC+7, Asia/Jakarta), Bangkok (UTC+7, Asia/Bangkok), Berlin and
// Tokyo points for the neighbour rule.
var (
	surabaya = [2]float64{-7.25, 112.75}
	bangkok  = [2]float64{13.75, 100.5}
	berlin   = [2]float64{52.52, 13.4}
	tokyo    = [2]float64{35.68, 139.69}
)

func wallAt(h, m int) time.Time { return time.Date(2026, 8, 8, h, m, 0, 0, time.UTC) }

// nb is a geotagged neighbour that was shot at the wall time (h:m) of its own zone.
func nb(t *testing.T, id int64, pt [2]float64, h, m int, uploader int64) ZoneNeighbour {
	t.Helper()
	zone, ok := tzLookup(pt)
	require.True(t, ok)
	return ZoneNeighbour{ID: id, Lat: pt[0], Lon: pt[1], Instant: WallToInstant(wallAt(h, m), zone), Uploader: uploader}
}

func TestChooseCaptureZoneNeighbours(t *testing.T) {
	t.Parallel()
	zs := ZoneSettings{Default: "Europe/Berlin", Cameras: []config.CameraTimezone{{Camera: "X-T200", Timezone: "Asia/Tokyo"}}}
	wall := wallAt(7, 55)
	choose := func(zs ZoneSettings, in ZoneInput) (string, string) {
		in.Wall = wall
		return ChooseCaptureZone(zs, in)
	}

	t.Run("neighbours agree", func(t *testing.T) {
		z, s := choose(zs, ZoneInput{Neighbours: []ZoneNeighbour{nb(t, 1, surabaya, 8, 10, 0), nb(t, 2, surabaya, 9, 0, 0)}})
		require.Equal(t, "Asia/Jakarta", z)
		require.Equal(t, CaptureTZNeighbours, s)
	})
	t.Run("different zones with one offset agree, closest names it", func(t *testing.T) {
		z, s := choose(zs, ZoneInput{Neighbours: []ZoneNeighbour{nb(t, 1, surabaya, 9, 0, 0), nb(t, 2, bangkok, 8, 0, 0)}})
		require.Equal(t, "Asia/Bangkok", z)
		require.Equal(t, CaptureTZNeighbours, s)
	})
	t.Run("neighbours disagree", func(t *testing.T) {
		z, s := choose(zs, ZoneInput{Neighbours: []ZoneNeighbour{nb(t, 1, surabaya, 8, 10, 0), nb(t, 2, tokyo, 8, 20, 0)}})
		require.Equal(t, "Europe/Berlin", z)
		require.Equal(t, CaptureTZDefault, s)
	})
	t.Run("one neighbour only", func(t *testing.T) {
		_, s := choose(zs, ZoneInput{Neighbours: []ZoneNeighbour{nb(t, 1, surabaya, 8, 10, 0)}})
		require.Equal(t, CaptureTZDefault, s)
	})
	t.Run("neighbours beyond six hours do not count", func(t *testing.T) {
		_, s := choose(zs, ZoneInput{Neighbours: []ZoneNeighbour{nb(t, 1, surabaya, 14, 0, 0), nb(t, 2, surabaya, 14, 5, 0), nb(t, 3, surabaya, 8, 0, 0)}})
		require.Equal(t, CaptureTZDefault, s)
	})
	t.Run("gps wins", func(t *testing.T) {
		z, s := choose(zs, ZoneInput{Lat: f64(berlin[0]), Lon: f64(berlin[1]), Neighbours: []ZoneNeighbour{nb(t, 1, surabaya, 8, 10, 0), nb(t, 2, surabaya, 9, 0, 0)}})
		require.Equal(t, "Europe/Berlin", z)
		require.Equal(t, CaptureTZGPS, s)
	})
	t.Run("camera wins", func(t *testing.T) {
		z, s := choose(zs, ZoneInput{CameraModel: "X-T200", Neighbours: []ZoneNeighbour{nb(t, 1, surabaya, 8, 10, 0), nb(t, 2, surabaya, 9, 0, 0)}})
		require.Equal(t, "Asia/Tokyo", z)
		require.Equal(t, CaptureTZCamera, s)
	})
	t.Run("same uploader only", func(t *testing.T) {
		// The other uploader's two Tokyo clips would disagree with the Jakarta ones.
		ns := []ZoneNeighbour{nb(t, 1, surabaya, 8, 10, 7), nb(t, 2, surabaya, 9, 0, 7), nb(t, 3, tokyo, 8, 5, 9), nb(t, 4, tokyo, 8, 6, 9)}
		z, s := choose(zs, ZoneInput{Uploader: 7, Neighbours: ns})
		require.Equal(t, "Asia/Jakarta", z)
		require.Equal(t, CaptureTZNeighbours, s)
		// With no same-uploader neighbour all count, and they disagree.
		_, s = choose(zs, ZoneInput{Uploader: 8, Neighbours: ns})
		require.Equal(t, CaptureTZDefault, s)
	})
	t.Run("no wall time skips the step", func(t *testing.T) {
		_, s := ChooseCaptureZone(zs, ZoneInput{Neighbours: []ZoneNeighbour{nb(t, 1, surabaya, 8, 10, 0), nb(t, 2, surabaya, 9, 0, 0)}})
		require.Equal(t, CaptureTZDefault, s)
	})
}

func tzLookup(pt [2]float64) (string, bool) {
	z, _ := ChooseCaptureZone(ZoneSettings{}, ZoneInput{Lat: &pt[0], Lon: &pt[1]})
	return z, z != "UTC"
}

// seedGeotagged commits a node with an explicit-offset capture time and gives
// it a first-hand location, the way the geotag worker would after a scan.
func seedGeotagged(t *testing.T, database *db.DB, commit func(Result) int64, path, hash string, pt [2]float64, at time.Time, source string) int64 {
	t.Helper()
	r := Result{Path: path, FileName: path[1:], FileExt: "mov", Size: 1, ModTime: at, FastHash: hash, CapturedAt: &at, CapturedAtSource: source}
	id := commit(r)
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.UpsertDerivedNodeLocation(context.Background(), sqlcgen.UpsertDerivedNodeLocationParams{
			NodeID: id, Lat: pt[0], Lon: pt[1], Source: "exif", SourceNodeID: sql.NullInt64{}, GeocoderVersion: 1,
		})
		return err
	}))
	return id
}

// A file with no offset and no GPS, ingested between two Jakarta-geotagged
// files, lands in their zone; geotagged files whose own instants came from the
// default zone or from neighbours confirm nothing.
func TestIngestInfersZoneFromNeighbours(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	loc := seedLocation(t, database, "TIER2_EXPORTS", false)
	commit := func(r Result) int64 {
		_, err := Commit(ctx, database, loc, []Result{r}, 0)
		require.NoError(t, err)
		return mustGetLiveNode(t, database, r.Path).ID
	}
	jakarta := func(h, m int) time.Time { return WallToInstant(wallAt(h, m), "Asia/Jakarta") }
	seedGeotagged(t, database, commit, "/phone1.mov", "bbbbbbbbbbbbbbb1", surabaya, jakarta(7, 30), probe.CaptureSourceExifOffset)
	seedGeotagged(t, database, commit, "/phone2.mov", "bbbbbbbbbbbbbbb2", surabaya, jakarta(8, 30), probe.CaptureSourceQuickTimeUTC)

	deps := ScanDeps{DB: database, CaptureZones: func() ZoneSettings { return ZoneSettings{Default: "Europe/Berlin"} }}
	wall := wallAt(7, 55)
	r := Result{Path: "/fuji.mov", FileName: "fuji.mov", FileExt: "mov", Size: 1, ModTime: wall, FastHash: "bbbbbbbbbbbbbbb3", CapturedAt: &wall, CapturedAtSource: probe.CaptureSourceExifLocal}
	deps.resolveCaptureZone(ctx, &r)
	require.Equal(t, CaptureTZNeighbours, r.CaptureTZSource)
	require.Equal(t, "Asia/Jakarta", r.CaptureTZ)
	_, err := Commit(ctx, database, loc, []Result{r}, 0)
	require.NoError(t, err)
	node := mustGetLiveNode(t, database, "/fuji.mov")
	require.Equal(t, jakarta(7, 55).Unix(), node.CapturedAtUnix.Int64)
	src, err := database.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{NodeID: node.ID, Source: "internal", Key: CaptureTZSourceMetadataKey})
	require.NoError(t, err)
	require.Equal(t, CaptureTZNeighbours, src)

	// The Fuji clip now has a (user-set) location. It must not count as a
	// neighbour: its instant came from neighbours, so it would confirm itself.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{NodeID: node.ID, Lat: surabaya[0], Lon: surabaya[1], Source: "exif", GeocoderVersion: 1})
		return err
	}))
	// Likewise a geotagged file whose zone came from the default.
	dw := wallAt(7, 40)
	dr := Result{Path: "/dflt.mov", FileName: "dflt.mov", FileExt: "mov", Size: 1, ModTime: dw, FastHash: "bbbbbbbbbbbbbbb4", CapturedAt: &dw, CapturedAtSource: probe.CaptureSourceExifLocal}
	ResolveCaptureZone(&dr, ZoneSettings{Default: "Europe/Berlin"}, ZoneInput{})
	require.Equal(t, CaptureTZDefault, dr.CaptureTZSource)
	did := commit(dr)
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{NodeID: did, Lat: surabaya[0], Lon: surabaya[1], Source: "exif", GeocoderVersion: 1})
		return err
	}))
	ns, err := LoadZoneNeighbours(ctx, database.Reader, wall, 0)
	require.NoError(t, err)
	require.Len(t, ns, 2)
	for _, n := range ns {
		require.NotEqual(t, node.ID, n.ID)
	}
}
