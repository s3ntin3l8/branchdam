package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"

	"github.com/stretchr/testify/require"
)

func f64(v float64) *float64 { return &v }

// localResult builds a zone-less Result: the wall time 2017-07-22 15:23:29
// read as UTC, the way probe.capturedAt does for a Canon EOS 600D clip.
func localResult(path string) Result {
	wall := time.Date(2017, 7, 22, 15, 23, 29, 0, time.UTC)
	r := Result{
		Path: path, FileName: "MVI_0001.MOV", FileExt: "mov", Size: 10, ModTime: wall, FastHash: "abcdabcdabcdabcd",
		CapturedAt: &wall, CapturedAtSource: probe.CaptureSourceExifLocal,
		CameraModel: "Canon EOS 600D", SerialNumber: "1234",
	}
	return r
}

func TestChooseCaptureZoneOrder(t *testing.T) {
	t.Parallel()
	zs := ZoneSettings{
		Cameras: []config.CameraTimezone{{Camera: "1234", Timezone: "America/New_York"}, {Camera: "Canon EOS 600D", Timezone: "Asia/Tokyo"}},
		Default: "Europe/Berlin",
	}
	cases := []struct {
		name         string
		zs           ZoneSettings
		in           ZoneInput
		wantZone     string
		wantSource   string
		wantShiftSec int // of the wall time 15:23:29 in July
	}{
		{"gps beats camera and default", zs, ZoneInput{Lat: f64(-8.65), Lon: f64(115.2167), CameraSerial: "1234"}, "Asia/Makassar", CaptureTZGPS, -8 * 3600},
		{"camera serial", zs, ZoneInput{CameraSerial: "1234", CameraModel: "Canon EOS 600D"}, "America/New_York", CaptureTZCamera, 4 * 3600},
		{"camera model fallback", zs, ZoneInput{CameraSerial: "other", CameraModel: "Canon EOS 600D"}, "Asia/Tokyo", CaptureTZCamera, -9 * 3600},
		{"raw model beats mapped name", ZoneSettings{Cameras: []config.CameraTimezone{{Camera: "Osmo Pocket 3", Timezone: "Asia/Tokyo"}, {Camera: "PP-101", Timezone: "America/New_York"}}},
			ZoneInput{CameraModel: "Osmo Pocket 3", CameraModelRaw: "PP-101"}, "America/New_York", CaptureTZCamera, 4 * 3600},
		{"default", zs, ZoneInput{CameraModel: "Other"}, "Europe/Berlin", CaptureTZDefault, -2 * 3600},
		{"empty default is UTC", ZoneSettings{}, ZoneInput{}, "UTC", CaptureTZDefault, 0},
		{"invalid default is UTC", ZoneSettings{Default: "Mars/Base"}, ZoneInput{}, "UTC", CaptureTZDefault, 0},
		{"0,0 position is no position: camera", zs, ZoneInput{Lat: f64(0), Lon: f64(0), CameraSerial: "1234"}, "America/New_York", CaptureTZCamera, 4 * 3600},
		{"0,0 position is no position: default", ZoneSettings{Default: "Europe/Berlin"}, ZoneInput{Lat: f64(0), Lon: f64(0)}, "Europe/Berlin", CaptureTZDefault, -2 * 3600},
		{"open-water GPS still resolves", zs, ZoneInput{Lat: f64(0), Lon: f64(-30)}, "Etc/GMT+2", CaptureTZGPS, 2 * 3600},
	}
	for _, c := range cases {
		r := localResult("/x/" + c.name)
		r.SerialNumber, r.CameraModel = "", ""
		raw := r.CapturedAt.Unix()
		ResolveCaptureZone(&r, c.zs, c.in)
		if r.CaptureTZ != c.wantZone || r.CaptureTZSource != c.wantSource {
			t.Errorf("%s: zone %q/%q, want %q/%q", c.name, r.CaptureTZ, r.CaptureTZSource, c.wantZone, c.wantSource)
		}
		if got := r.CapturedAt.Unix() - raw; got != int64(c.wantShiftSec) {
			t.Errorf("%s: shifted %d s, want %d", c.name, got, c.wantShiftSec)
		}
	}
}

func TestResolveCaptureZoneLeavesOtherSourcesAlone(t *testing.T) {
	t.Parallel()
	for _, src := range []string{probe.CaptureSourceExifOffset, probe.CaptureSourceQuickTimeUTC, probe.CaptureSourceXMP, ""} {
		r := localResult("/x/other")
		r.CapturedAtSource = src
		raw := *r.CapturedAt
		ResolveCaptureZone(&r, ZoneSettings{Default: "Asia/Tokyo"}, ZoneInput{})
		if !r.CapturedAt.Equal(raw) || r.CaptureTZ != "" {
			t.Errorf("source %q was resolved: %v tz=%q", src, r.CapturedAt, r.CaptureTZ)
		}
	}
}

// The Result's own EXIF GPS is the node's own position.
func TestResolveCaptureZoneUsesResultGPS(t *testing.T) {
	t.Parallel()
	r := localResult("/x/gps")
	r.GPSLatitude, r.GPSLongitude = f64(-8.65), f64(115.2167)
	raw := r.CapturedAt.Unix()
	ResolveCaptureZone(&r, ZoneSettings{Default: "Europe/Berlin"}, ZoneInput{})
	if r.CaptureTZSource != CaptureTZGPS || r.CapturedAt.Unix()-raw != -8*3600 {
		t.Errorf("zone %q/%q shift %d", r.CaptureTZ, r.CaptureTZSource, r.CapturedAt.Unix()-raw)
	}
}

// Commit stores the corrected instant and records how it was chosen, and a
// rescan of the same file (same Result) leaves it alone.
func TestCommitStoresCaptureZone(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	loc := seedLocation(t, database, "TIER2_EXPORTS", false)
	zs := ZoneSettings{Cameras: []config.CameraTimezone{{Camera: "1234", Timezone: "Asia/Tokyo"}}, Default: "Europe/Berlin"}
	wall := time.Date(2017, 7, 22, 15, 23, 29, 0, time.UTC)

	cases := []struct {
		path       string
		serial     string
		lat, lon   *float64
		wantSource string
		wantZone   string
		wantShift  int64
	}{
		{"/lib/bali.mov", "1234", f64(-8.65), f64(115.2167), "gps", "Asia/Makassar", -8 * 3600},
		{"/lib/camera.mov", "1234", nil, nil, "camera", "Asia/Tokyo", -9 * 3600},
		{"/lib/default.mov", "9999", nil, nil, "default", "Europe/Berlin", -2 * 3600},
	}
	for i, c := range cases {
		r := localResult(c.path)
		r.FastHash = []string{"aaaaaaaaaaaaaaa1", "aaaaaaaaaaaaaaa2", "aaaaaaaaaaaaaaa3"}[i]
		r.SerialNumber, r.GPSLatitude, r.GPSLongitude = c.serial, c.lat, c.lon
		ResolveCaptureZone(&r, zs, ZoneInput{})
		for pass := 0; pass < 2; pass++ { // second pass: an unchanged rescan
			if _, err := Commit(ctx, database, loc, []Result{r}, 0); err != nil {
				t.Fatal(err)
			}
		}
		node := mustGetLiveNode(t, database, c.path)
		if got := node.CapturedAtUnix.Int64 - wall.Unix(); got != c.wantShift {
			t.Errorf("%s: captured_at shifted %d s, want %d", c.path, got, c.wantShift)
		}
		rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
		if err != nil {
			t.Fatal(err)
		}
		kv := map[string]string{}
		for _, row := range rows {
			if row.Source == "internal" {
				kv[row.Key] = row.Value
			}
		}
		if kv[CaptureTZMetadataKey] != c.wantZone || kv[CaptureTZSourceMetadataKey] != c.wantSource ||
			kv[probe.CaptureTimeSourceMetadataKey] != probe.CaptureSourceExifLocal {
			t.Errorf("%s: internal metadata %v, want zone %q source %q", c.path, kv, c.wantZone, c.wantSource)
		}
	}
}

// A DJI Neo 2 clip has no GPS in the MP4, only in its .srt sidecar: that
// position is the node's own and picks the zone. A clip without a sidecar, or
// a sidecar that is not DJI telemetry, falls through to the next step.
func TestSidecarGPSFeedsTheZone(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	guard := storage.NewGuard([]storage.Location{{ID: 1, Name: "t", RootPath: root, Tier: "TIER2_EXPORTS"}})
	srt := []byte("1\n00:00:00,000 --> 00:00:00,033\n<font size=\"28\">FrameCnt: 1, DiffTime: 33ms\n2025-01-05 10:00:00.000\n" +
		"[iso: 100] [latitude: -8.65] [longitude: 115.2167] [rel_alt: 6.500 abs_alt: 20.000] </font>\n")
	for name, content := range map[string]string{"DJI_0001.MP4": "x", "DJI_0001.SRT": string(srt), "DJI_0002.MP4": "x", "DJI_0002.srt": "not telemetry\n", "plain.MP4": "x"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	lat, lon, ok := SidecarGPS(guard, filepath.Join(root, "DJI_0001.MP4"))
	if !ok || lat != -8.65 || lon != 115.2167 {
		t.Fatalf("SidecarGPS = %v, %v, %v", lat, lon, ok)
	}
	for _, name := range []string{"DJI_0002.MP4", "plain.MP4", "missing.MP4", "DJI_0001.jpg"} {
		if _, _, ok := SidecarGPS(guard, filepath.Join(root, name)); ok {
			t.Errorf("%s: unexpected sidecar fix", name)
		}
	}

	deps := ScanDeps{Guard: guard, CaptureZones: func() ZoneSettings { return ZoneSettings{Default: "Europe/Berlin"} }}
	r := localResult(filepath.Join(root, "DJI_0001.MP4"))
	raw := r.CapturedAt.Unix()
	deps.resolveCaptureZone(context.Background(), &r)
	if r.CaptureTZSource != CaptureTZGPS || r.CaptureTZ != "Asia/Makassar" || r.CapturedAt.Unix()-raw != -8*3600 {
		t.Errorf("sidecar clip: %q/%q shift %d", r.CaptureTZ, r.CaptureTZSource, r.CapturedAt.Unix()-raw)
	}
	r = localResult(filepath.Join(root, "plain.MP4"))
	deps.resolveCaptureZone(context.Background(), &r)
	if r.CaptureTZSource != CaptureTZDefault || r.CaptureTZ != "Europe/Berlin" {
		t.Errorf("no sidecar: %q/%q", r.CaptureTZ, r.CaptureTZSource)
	}
}

// A DJI .srt sidecar fix of 0, 0 (no lock) is no position, so the clip falls
// through to the default zone; a Result's own 0, 0 EXIF position likewise.
func TestZeroZeroPositionIsIgnored(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	guard := storage.NewGuard([]storage.Location{{ID: 1, Name: "t", RootPath: root, Tier: "TIER2_EXPORTS"}})
	srt := "1\n00:00:00,000 --> 00:00:00,033\n<font size=\"28\">FrameCnt: 1, DiffTime: 33ms\n2025-01-05 10:00:00.000\n" +
		"[iso: 100] [latitude: 0.0] [longitude: 0.0] [rel_alt: 6.500 abs_alt: 20.000] </font>\n"
	require.NoError(t, os.WriteFile(filepath.Join(root, "DJI_0003.MP4"), []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "DJI_0003.SRT"), []byte(srt), 0o644))
	if _, _, ok := SidecarGPS(guard, filepath.Join(root, "DJI_0003.MP4")); ok {
		t.Error("0,0 sidecar fix accepted")
	}
	if _, _, st := SidecarGPSStatus(guard, filepath.Join(root, "DJI_0003.MP4")); st != SidecarInvalidFix {
		t.Errorf("0,0 sidecar status = %v, want SidecarInvalidFix", st)
	}

	deps := ScanDeps{Guard: guard, CaptureZones: func() ZoneSettings { return ZoneSettings{Default: "Europe/Berlin"} }}
	r := localResult(filepath.Join(root, "DJI_0003.MP4"))
	r.GPSLatitude, r.GPSLongitude = f64(0), f64(0)
	raw := r.CapturedAt.Unix()
	deps.resolveCaptureZone(context.Background(), &r)
	if r.CaptureTZ != "Europe/Berlin" || r.CaptureTZSource != CaptureTZDefault || r.CapturedAt.Unix()-raw != -2*3600 {
		t.Errorf("0,0: %q/%q shift %d", r.CaptureTZ, r.CaptureTZSource, r.CapturedAt.Unix()-raw)
	}
}
