package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/djisrt"
	"github.com/s3ntin3l8/branchdam/internal/geo"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/tz"
)

// A capture time with no zone of its own (probe.CaptureSourceExifLocal, say a
// Canon EOS 600D clip's EXIF:DateTimeOriginal) is the camera's wall clock,
// but probe reads it as UTC. ResolveCaptureZone reads it in the zone it was
// taken in instead, chosen in this order:
//
//  1. the zone at the node's OWN GPS position: its own EXIF tags, or its own
//     DJI .srt sidecar. A (0, 0) position is a camera's "no fix" and counts as
//     no position (geo.Valid). Never an inherited or suggested location (a
//     node_locations row, a parent's position): those are derived from capture
//     times and edges, so using them would be circular;
//  2. the camera's configured zone (config cameraTimezones, keyed by serial,
//     falling back to model);
//  3. the zone of geotagged neighbours (CaptureTZNeighbours): live nodes with
//     a first-hand point (location source exif, dji_srt or user) and a
//     trustworthy instant, whose wall-clock time in the zone at their own
//     point is within 6 hours of this one's. Needs at least 2 and all must
//     share one UTC offset. Never a neighbour that was itself resolved from
//     the default zone or from neighbours, so two offsetless files cannot
//     confirm each other;
//  4. metadata.defaultTimezone, UTC when empty (how such times were always
//     read).
//
// The zone and which step chose it are stored as node_metadata (source
// 'internal') under CaptureTZMetadataKey and CaptureTZSourceMetadataKey.
// The source stays exif_local: it names the tag the wall time came from, and
// the backfill finds its nodes by it.

// node_metadata keys (source "internal") recording how a zone-less capture
// time was resolved.
const (
	CaptureTZMetadataKey       = "internal:capture_tz"
	CaptureTZSourceMetadataKey = "internal:capture_tz_source"
)

// CaptureTZ source values stored under CaptureTZSourceMetadataKey.
const (
	CaptureTZGPS     = "gps"
	CaptureTZCamera  = "camera"
	CaptureTZDefault = "default"
	// CaptureTZNeighbours: inferred from geotagged files shot alongside.
	CaptureTZNeighbours = "neighbours"
)

const (
	// NeighbourWindow is how far apart (in wall-clock time) a geotagged file
	// and an offsetless one may be and still count as shot alongside.
	NeighbourWindow = 6 * time.Hour
	// NeighbourMin is how many neighbours the zone needs to agree.
	NeighbourMin = 2
	// NeighbourQueryMargin widens the stored-instant window the neighbour
	// query reads: wall-clock and instant differ by at most the largest UTC
	// offset spread (-12h..+14h), so +-24h around the wall time covers every
	// zone.
	NeighbourQueryMargin = 24 * time.Hour
)

// ZoneNeighbour is one geotagged file the neighbour rule may use.
type ZoneNeighbour struct {
	ID       int64
	Lat, Lon float64
	// Instant is the file's capture instant.
	Instant time.Time
	// Uploader is the uploading user's id, 0 when unknown.
	Uploader int64
}

// ZoneSettings is the live configuration the zone order reads. The zero value
// resolves every time in UTC.
type ZoneSettings struct {
	Cameras []config.CameraTimezone
	Default string
}

// ZoneSettingsFromConfig extracts the zone settings from a config.
func ZoneSettingsFromConfig(cfg config.Config) ZoneSettings {
	return ZoneSettings{Cameras: cfg.CameraTimezones, Default: cfg.Metadata.DefaultTimezone}
}

// ZoneInput is what the zone order may look at for one node.
type ZoneInput struct {
	// Lat and Lon are the node's own GPS position, nil when it has none.
	Lat, Lon *float64
	// CameraSerial and CameraModel key the per-camera zone. CameraModelRaw is
	// the model the file itself reported when CameraModel is a different name
	// (internal:camera_model_raw); a configured model matches either.
	CameraSerial, CameraModel, CameraModelRaw string
	// Wall is the zone-less capture time (wall-clock fields as UTC) the
	// neighbour rule compares; zero disables the neighbour step.
	Wall time.Time
	// Uploader is the uploading user's id, 0 when unknown.
	Uploader int64
	// Neighbours are the candidates for the neighbour step
	// (LoadZoneNeighbours); nil skips it.
	Neighbours []ZoneNeighbour
}

// ZoneNeighbourLister is the read side LoadZoneNeighbours needs.
type ZoneNeighbourLister interface {
	ListCaptureZoneNeighbours(ctx context.Context, arg sqlcgen.ListCaptureZoneNeighboursParams) ([]sqlcgen.ListCaptureZoneNeighboursRow, error)
}

// LoadZoneNeighbours reads the geotagged files around a zone-less wall time.
// excludeID is the node itself (0 for a file not yet stored). Call it with a
// reader, outside any writer transaction.
func LoadZoneNeighbours(ctx context.Context, q ZoneNeighbourLister, wall time.Time, excludeID int64) ([]ZoneNeighbour, error) {
	rows, err := q.ListCaptureZoneNeighbours(ctx, sqlcgen.ListCaptureZoneNeighboursParams{
		FromUnix:  sql.NullInt64{Int64: wall.Add(-NeighbourQueryMargin).Unix(), Valid: true},
		ToUnix:    sql.NullInt64{Int64: wall.Add(NeighbourQueryMargin).Unix(), Valid: true},
		ExcludeID: excludeID,
	})
	if err != nil {
		return nil, err
	}
	return zoneNeighbours(rows), nil
}

func zoneNeighbours(rows []sqlcgen.ListCaptureZoneNeighboursRow) []ZoneNeighbour {
	out := make([]ZoneNeighbour, 0, len(rows))
	for _, r := range rows {
		if !r.CapturedAtUnix.Valid || !geo.Valid(r.Lat, r.Lon) {
			continue
		}
		out = append(out, ZoneNeighbour{ID: r.ID, Lat: r.Lat, Lon: r.Lon, Instant: time.Unix(r.CapturedAtUnix.Int64, 0).UTC(), Uploader: r.UploadedByUserID.Int64})
	}
	return out
}

// neighbourZone applies the neighbour rule: the zone name shared by at least
// NeighbourMin geotagged files shot within NeighbourWindow (wall-clock, each
// rendered in the zone at its own point), all with one UTC offset at their
// instant. When the candidate's uploader shot some of them, only those count.
// The name is that of the neighbour closest in wall-clock time, ties to the
// lowest id. Pure and deterministic for a fixed input.
func neighbourZone(wall time.Time, uploader int64, ns []ZoneNeighbour) (string, bool) {
	type match struct {
		id       int64
		zone     string
		offset   int
		delta    time.Duration
		uploader int64
	}
	var ms []match
	for _, n := range ns {
		zone, ok := tz.Lookup(n.Lat, n.Lon)
		if !ok || !loadable(zone) {
			continue
		}
		loc, err := tz.Location(zone)
		if err != nil {
			continue
		}
		local := n.Instant.In(loc)
		_, off := local.Zone()
		nwall := InstantToWall(n.Instant, zone)
		d := nwall.Sub(wall)
		if d < 0 {
			d = -d
		}
		if d > NeighbourWindow {
			continue
		}
		ms = append(ms, match{id: n.ID, zone: zone, offset: off, delta: d, uploader: n.Uploader})
	}
	if uploader != 0 {
		var same []match
		for _, m := range ms {
			if m.uploader == uploader {
				same = append(same, m)
			}
		}
		if len(same) > 0 {
			ms = same
		}
	}
	if len(ms) < NeighbourMin {
		return "", false
	}
	best := ms[0]
	for _, m := range ms[1:] {
		if m.offset != ms[0].offset {
			return "", false
		}
		if m.delta < best.delta || (m.delta == best.delta && m.id < best.id) {
			best = m
		}
	}
	return best.zone, true
}

// ChooseCaptureZone applies the zone order and returns the zone's IANA name
// and the step that chose it. It always returns a loadable zone (UTC at the
// end of the order), so a bad configured name degrades instead of failing.
func ChooseCaptureZone(zs ZoneSettings, in ZoneInput) (name, source string) {
	// (0, 0) is what cameras write when GPS never locked (geo.Valid): no position.
	if in.Lat != nil && in.Lon != nil && geo.Valid(*in.Lat, *in.Lon) {
		if z, ok := tz.Lookup(*in.Lat, *in.Lon); ok && loadable(z) {
			return z, CaptureTZGPS
		}
	}
	for _, key := range []string{strings.TrimSpace(in.CameraSerial), strings.TrimSpace(in.CameraModelRaw), strings.TrimSpace(in.CameraModel)} {
		if key == "" {
			continue
		}
		for _, c := range zs.Cameras {
			if strings.TrimSpace(c.Camera) == key && loadable(strings.TrimSpace(c.Timezone)) {
				return strings.TrimSpace(c.Timezone), CaptureTZCamera
			}
		}
	}
	if !in.Wall.IsZero() {
		if z, ok := neighbourZone(in.Wall, in.Uploader, in.Neighbours); ok {
			return z, CaptureTZNeighbours
		}
	}
	if d := strings.TrimSpace(zs.Default); loadable(d) {
		return d, CaptureTZDefault
	}
	return "UTC", CaptureTZDefault
}

func loadable(name string) bool { return tz.Valid(name) }

// WallToInstant reads the wall-clock fields of t (which probe parsed as UTC)
// in the named zone and returns that instant. A wall time that does not exist
// or occurs twice (a DST change) takes time.Date's reading.
func WallToInstant(t time.Time, zone string) time.Time {
	loc, err := tz.Location(zone)
	if err != nil {
		return t
	}
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), loc).UTC()
}

// InstantToWall is the inverse of WallToInstant: the wall-clock fields of the
// instant in zone, as a UTC time.
func InstantToWall(t time.Time, zone string) time.Time {
	loc, err := tz.Location(zone)
	if err != nil {
		return t
	}
	l := t.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day(), l.Hour(), l.Minute(), l.Second(), l.Nanosecond(), time.UTC)
}

// ResolveCaptureZone corrects r in place when its capture time is zone-less:
// CapturedAt becomes the real instant and CaptureTZ/CaptureTZSource record
// the zone. A Result with any other capture source (an explicit offset,
// quicktime_utc) is left alone. The caller supplies the node's own GPS in
// in.Lat/in.Lon (r's own EXIF position is used when they are nil).
func ResolveCaptureZone(r *Result, zs ZoneSettings, in ZoneInput) {
	if r.CapturedAt == nil || r.CapturedAt.IsZero() || r.CapturedAtSource != probe.CaptureSourceExifLocal {
		return
	}
	if in.Lat == nil || in.Lon == nil {
		in.Lat, in.Lon = r.GPSLatitude, r.GPSLongitude
	}
	if in.CameraSerial == "" {
		in.CameraSerial = r.SerialNumber
	}
	if in.CameraModel == "" {
		in.CameraModel = r.CameraModel
	}
	if in.CameraModelRaw == "" {
		in.CameraModelRaw = r.CameraModelRaw
	}
	if in.Wall.IsZero() {
		in.Wall = r.CapturedAt.UTC()
	}
	name, source := ChooseCaptureZone(zs, in)
	fixed := WallToInstant(*r.CapturedAt, name)
	r.CapturedAt = &fixed
	r.CaptureTZ, r.CaptureTZSource = name, source
}

// SidecarStatus says what a DJI .srt sidecar lookup found.
type SidecarStatus int

const (
	// SidecarUnreadable: no usable evidence (not an mp4/mov, no sidecar, an
	// unreadable file or a sidecar with no telemetry coordinates at all).
	SidecarUnreadable SidecarStatus = iota
	// SidecarValid: the sidecar carries a usable fix.
	SidecarValid
	// SidecarInvalidFix: the sidecar was read and has telemetry cues but no
	// usable fix (for example the (0, 0) "no GPS lock" placeholder). That is
	// evidence of no position, not a missing one.
	SidecarInvalidFix
)

// SidecarGPS reads the first GPS fix of the DJI .srt telemetry sidecar beside
// a video (same directory, same stem) through the Guard. It reports false when
// the file is not an mp4/mov, has no such sidecar, or the sidecar carries no
// usable fix (a 0, 0 fix counts as none). It does file I/O, so call it outside
// any database transaction.
func SidecarGPS(guard *storage.Guard, videoPath string) (lat, lon float64, ok bool) {
	lat, lon, st := SidecarGPSStatus(guard, videoPath)
	return lat, lon, st == SidecarValid
}

// SidecarGPSStatus is SidecarGPS that also tells a parsed 0, 0 fix apart from
// an unreadable sidecar.
func SidecarGPSStatus(guard *storage.Guard, videoPath string) (lat, lon float64, st SidecarStatus) {
	if guard == nil || !isTelemetryVideoExt(filepath.Ext(videoPath)) {
		return 0, 0, SidecarUnreadable
	}
	stem := strings.TrimSuffix(videoPath, filepath.Ext(videoPath))
	for _, ext := range []string{".srt", ".SRT", ".Srt"} {
		f, err := guard.OpenRead(stem + ext)
		if err != nil {
			continue
		}
		pt, perr := djisrt.ParseFirstPoint(f)
		if perr != nil {
			// ParseFirstPoint skips (0, 0) placeholders, so a sidecar whose
			// only fixes are (0, 0) reports ErrNoGPSData too. Telemetry cues
			// without a usable fix are a read "no fix", not a missing file.
			invalid := false
			if errors.Is(perr, djisrt.ErrNoGPSData) {
				if _, serr := f.Seek(0, io.SeekStart); serr == nil {
					invalid, _ = djisrt.IsTelemetry(f)
				}
			}
			_ = f.Close()
			if invalid {
				return 0, 0, SidecarInvalidFix
			}
			if errors.Is(perr, djisrt.ErrNoGPSData) {
				return 0, 0, SidecarUnreadable
			}
			continue
		}
		_ = f.Close()
		if !geo.Valid(pt.Latitude, pt.Longitude) {
			return 0, 0, SidecarInvalidFix
		}
		return pt.Latitude, pt.Longitude, SidecarValid
	}
	return 0, 0, SidecarUnreadable
}

// isTelemetryVideoExt limits sidecar telemetry pairing to MP4 and MOV, as the
// graph's DJI resolver does.
func isTelemetryVideoExt(ext string) bool {
	switch strings.ToLower(strings.TrimPrefix(ext, ".")) {
	case "mp4", "mov":
		return true
	}
	return false
}
