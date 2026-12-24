package pipeline

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

func TestCommitPersistsExifMetadataExactly(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	gpsLat := -33.915
	gpsLong := 18.411
	gpsAlt, relAlt, absAlt := -12.5, 85.2, 2312.0
	result := Result{
		Path: "/exports/shot.jpg", FileName: "shot.jpg", FileExt: "jpg",
		Size: 100, ModTime: time.Now(), FastHash: "aaaaaaaaaaaaaaaa",
		Make:         "SONY",
		LensModel:    "FE 24-70mm F2.8 GM",
		SerialNumber: "1234567",
		GPSLatitude:  &gpsLat,
		GPSLongitude: &gpsLong,
		GPSAltitude:  &gpsAlt, RelativeAltitude: &relAlt, AbsoluteAltitude: &absAlt,
		ExifRaw: map[string]string{
			"EXIF:ISO":          "100",
			"EXIF:JunkTag":      "must-not-persist",
			"XMP:Rating":        "5",
			"EXIF:Particularly": "also-must-not-persist",
		},
	}
	if _, err := Commit(ctx, database, locationID, []Result{result}, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	node := mustGetLiveNode(t, database, "/exports/shot.jpg")

	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Source+"\x00"+r.Key] = r.Value
	}
	want := map[string]string{
		"exiftool\x00EXIF:Make":              "SONY",
		"exiftool\x00EXIF:LensModel":         "FE 24-70mm F2.8 GM",
		"exiftool\x00EXIF:SerialNumber":      "1234567",
		"exiftool\x00Composite:GPSLatitude":  "-33.915",
		"exiftool\x00Composite:GPSLongitude": "18.411",
		"exiftool\x00Composite:GPSAltitude":  "-12.5",
		"exiftool\x00DJI:RelativeAltitude":   "85.2",
		"exiftool\x00DJI:AbsoluteAltitude":   "2312",
		"exiftool\x00EXIF:ISO":               "100",
		"exiftool\x00XMP:Rating":             "5",
	}
	if len(got) != len(want) {
		t.Fatalf("metadata rows = %d, want %d: %+v", len(got), len(want), got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("metadata[%q] = %q, want %q", k, got[k], v)
		}
	}
	if _, ok := got["exiftool\x00EXIF:JunkTag"]; ok {
		t.Error("EXIF:JunkTag persisted, want the allowlist to drop it")
	}
}

// TestPersistExifMetadataWritesExiftoolRows backs #157: the inherit-metadata
// endpoint rewrites a child's file in place, so after the write succeeds the
// node's node_metadata must be backfilled from the file's current EXIF --
// otherwise the DB store stays stale (empty) until the next scan and a second
// inherit call re-plans from stale values. The rows must be keyed source=
// 'exiftool' with the same grouped tag names LoadTagSet reads
// (EXIF:Make, EXIF:LensModel, EXIF:SerialNumber, EXIF:ISO,
// Composite:GPSLatitude, ...), and the raw-tag allowlist must still apply.
func TestPersistExifMetadataWritesExiftoolRows(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	if _, err := Commit(ctx, database, locationID, []Result{
		{Path: "/exports/inherited.jpg", FileName: "inherited.jpg", FileExt: "jpg", Size: 100, ModTime: time.Now(), FastHash: "aaaaaaaaaaaaaaaa"},
	}, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	node := mustGetLiveNode(t, database, "/exports/inherited.jpg")

	gpsLat, gpsLong := -33.9151, 18.4115
	exif := &probe.ExifResult{
		Make:         "SONY",
		LensModel:    "FE 24-70mm",
		SerialNumber: "123",
		// Mirrors real probe.Exif output: the Composite GPS coordinates land
		// in the typed fields, while Raw also carries the same strings.
		GPSLatitude:  &gpsLat,
		GPSLongitude: &gpsLong,
		Raw: map[string]string{
			"EXIF:ISO":               "100",
			"EXIF:JunkTag":           "must-not-persist",
			"Composite:GPSLatitude":  "-33.9151",
			"Composite:GPSLongitude": "18.4115",
		},
	}
	if err := PersistExifMetadata(ctx, database, node.ID, exif, nil); err != nil {
		t.Fatalf("PersistExifMetadata: %v", err)
	}

	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Source+"\x00"+r.Key] = r.Value
	}
	want := map[string]string{
		"exiftool\x00EXIF:Make":              "SONY",
		"exiftool\x00EXIF:LensModel":         "FE 24-70mm",
		"exiftool\x00EXIF:SerialNumber":      "123",
		"exiftool\x00EXIF:ISO":               "100",
		"exiftool\x00Composite:GPSLatitude":  "-33.9151",
		"exiftool\x00Composite:GPSLongitude": "18.4115",
	}
	if len(got) != len(want) {
		t.Fatalf("metadata rows = %d, want %d: %+v", len(got), len(want), got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("metadata[%q] = %q, want %q", k, got[k], v)
		}
	}
	if _, ok := got["exiftool\x00EXIF:JunkTag"]; ok {
		t.Error("EXIF:JunkTag persisted, want the allowlist to drop it")
	}
}

func TestPersistExifMetadataWritesCaptureTimeSource(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	if _, err := Commit(ctx, database, locationID, []Result{
		{Path: "/exports/inherited.mp4", FileName: "inherited.mp4", FileExt: "mp4", Size: 100, ModTime: time.Now(), FastHash: "bbbbbbbbbbbbbbbb"},
	}, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	node := mustGetLiveNode(t, database, "/exports/inherited.mp4")

	exif := &probe.ExifResult{
		CapturedAtSource: probe.CaptureSourceQuickTimeUTC,
	}
	if err := PersistExifMetadata(ctx, database, node.ID, exif, nil); err != nil {
		t.Fatalf("PersistExifMetadata: %v", err)
	}

	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	var got string
	for _, r := range rows {
		if r.Source == "internal" && r.Key == probe.CaptureTimeSourceMetadataKey {
			got = r.Value
		}
	}
	if got != probe.CaptureSourceQuickTimeUTC {
		t.Errorf("%s = %q, want %q", probe.CaptureTimeSourceMetadataKey, got, probe.CaptureSourceQuickTimeUTC)
	}
}

func TestCommitPersistsFFProbeMetadata(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	result := Result{
		Path: "/exports/clip.mp4", FileName: "clip.mp4", FileExt: "mp4",
		Size: 200, ModTime: time.Now(), FastHash: "bbbbbbbbbbbbbbbb",
		FFProbe: &probe.FFProbeResult{
			FormatName: "mov,mp4,m4a,3gp,3g2,mj2", DurationSeconds: floatPtr(1.0),
			VideoCodec: "h264", AudioCodec: "aac", Width: 320, Height: 240,
		},
	}
	if _, err := Commit(ctx, database, locationID, []Result{result}, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	node := mustGetLiveNode(t, database, "/exports/clip.mp4")

	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Key] = r.Value
	}
	want := map[string]string{
		"format_name": "mov,mp4,m4a,3gp,3g2,mj2", "duration_seconds": "1",
		"video_codec": "h264", "audio_codec": "aac", "width": "320", "height": "240",
		"ffprobe:hdr": "none", // every video stream gets an HDR classification (#741)
	}
	if len(got) != len(want) {
		t.Fatalf("ffprobe rows = %d, want %d: %+v", len(got), len(want), got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("metadata[%q] = %q, want %q", k, got[k], v)
		}
	}

	// A second Commit with FFProbe nil persists no ffprobe rows at all.
	if _, err := Commit(ctx, database, locationID, []Result{{
		Path: "/exports/photo.jpg", FileName: "photo.jpg", FileExt: "jpg",
		Size: 50, ModTime: time.Now(), FastHash: "cccccccccccccccc",
	}}, 0); err != nil {
		t.Fatalf("Commit (photo): %v", err)
	}
	photo := mustGetLiveNode(t, database, "/exports/photo.jpg")
	prows, err := database.Reader.ListNodeMetadata(ctx, photo.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata (photo): %v", err)
	}
	for _, r := range prows {
		if r.Source == "ffprobe" {
			t.Errorf("photo node has an ffprobe row: %s=%s", r.Key, r.Value)
		}
	}
}

func TestCommitPersistsDJIColorProfile(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	if _, err := Commit(ctx, database, locationID, []Result{
		{
			Path: "/exports/dlogm.mp4", FileName: "dlogm.mp4", FileExt: "mp4",
			Size: 100, ModTime: time.Now(), FastHash: "d1d1d1d1d1d1d1d1",
			FFProbe: &probe.FFProbeResult{
				FormatName: "mov,mp4,m4a,3gp,3g2,mj2", VideoCodec: "hevc",
				ColorTransfer: "bt709", ColorProfile: probe.ColorProfileDLogM,
			},
		},
		{
			Path: "/exports/plain.mp4", FileName: "plain.mp4", FileExt: "mp4",
			Size: 100, ModTime: time.Now(), FastHash: "e2e2e2e2e2e2e2e2",
			FFProbe: &probe.FFProbeResult{
				FormatName: "mov,mp4,m4a,3gp,3g2,mj2", VideoCodec: "h264",
				ColorTransfer: "bt709", ColorProfile: "",
			},
		},
	}, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	dlogNode := mustGetLiveNode(t, database, "/exports/dlogm.mp4")
	got := metadataRows(t, database, dlogNode.ID)
	if got["internal|"+probe.ColorProfileMetadataKey] != probe.ColorProfileDLogM {
		t.Errorf("internal:color_profile = %q, want %q", got["internal|"+probe.ColorProfileMetadataKey], probe.ColorProfileDLogM)
	}
	if got["ffprobe|"+probe.FFProbeKeyHDR] != probe.HDRNone {
		t.Errorf("ffprobe:hdr = %q, want %q (container view unchanged)", got["ffprobe|"+probe.FFProbeKeyHDR], probe.HDRNone)
	}

	plainNode := mustGetLiveNode(t, database, "/exports/plain.mp4")
	plain := metadataRows(t, database, plainNode.ID)
	for key, value := range plain {
		if strings.HasSuffix(key, "|"+probe.ColorProfileMetadataKey) {
			t.Errorf("plain.mp4 unexpectedly persisted %s=%s", key, value)
		}
	}
}

func TestCommitPersistsDJIExposure(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	if _, err := Commit(ctx, database, locationID, []Result{
		{
			Path: "/exports/dji.mp4", FileName: "dji.mp4", FileExt: "mp4",
			Size: 100, ModTime: time.Now(), FastHash: "d3d3d3d3d3d3d3d3",
			FFProbe: &probe.FFProbeResult{
				FormatName: "mov,mp4,m4a,3gp,3g2,mj2", VideoCodec: "hevc",
				DJIExposure: &probe.DJIExposureSummary{
					ISO:              "130",
					ISORange:         "100-400",
					ShutterSpeed:     "1/50",
					ColorTemperature: "6475",
					FNumber:          "1.7",
				},
			},
		},
		{
			Path: "/exports/plain_exp.mp4", FileName: "plain_exp.mp4", FileExt: "mp4",
			Size: 100, ModTime: time.Now(), FastHash: "e4e4e4e4e4e4e4e4",
			FFProbe: &probe.FFProbeResult{
				FormatName: "mov,mp4,m4a,3gp,3g2,mj2", VideoCodec: "h264",
			},
		},
	}, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	djiNode := mustGetLiveNode(t, database, "/exports/dji.mp4")
	// Seed a DJISRT:* row to verify DJI:* sits beside it without replacing it.
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: djiNode.ID, Source: "internal", Key: "DJISRT:ISO", Value: "200",
		})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := Commit(ctx, database, locationID, []Result{
		{
			Path: "/exports/dji.mp4", FileName: "dji.mp4", FileExt: "mp4",
			Size: 100, ModTime: time.Now(), FastHash: "d3d3d3d3d3d3d3d3",
			FFProbe: &probe.FFProbeResult{
				FormatName: "mov,mp4,m4a,3gp,3g2,mj2", VideoCodec: "hevc",
				DJIExposure: &probe.DJIExposureSummary{
					ISO:              "130",
					ShutterSpeed:     "1/50",
					ColorTemperature: "6475",
				},
			},
		},
	}, 0); err != nil {
		t.Fatalf("re-Commit: %v", err)
	}

	rows, err := database.Reader.ListNodeMetadata(ctx, djiNode.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Source+"|"+r.Key] = r.Value
	}
	for k, want := range map[string]string{
		"internal|" + probe.DJIKeyISO:              "130",
		"internal|" + probe.DJIKeyISORange:         "100-400",
		"internal|" + probe.DJIKeyShutterSpeed:     "1/50",
		"internal|" + probe.DJIKeyColorTemperature: "6475",
		"internal|" + probe.DJIKeyFNumber:          "1.7",
		"internal|DJISRT:ISO":                      "200",
	} {
		if got[k] != want {
			t.Errorf("%s = %q, want %q", k, got[k], want)
		}
	}

	plainNode := mustGetLiveNode(t, database, "/exports/plain_exp.mp4")
	plainRows, err := database.Reader.ListNodeMetadata(ctx, plainNode.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range plainRows {
		if strings.HasPrefix(r.Key, "DJI:") {
			t.Errorf("plain_exp.mp4 unexpectedly persisted %s=%s", r.Key, r.Value)
		}
	}
}

// TestCommitPersistsVideoProductionFields backs #741: the ffprobe
// production fields land under their stable "ffprobe:" keys alongside the
// allowlisted exiftool production tags, and a node first indexed without
// them (a scan before #741) gains them on its next touched pass.
func TestCommitPersistsVideoProductionFields(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	old := Result{
		Path: "/exports/A001_C002.mov", FileName: "A001_C002.mov", FileExt: "mov",
		Size: 300, ModTime: time.Now(), FastHash: "1111111111111111",
		FFProbe: &probe.FFProbeResult{FormatName: "mov,mp4,m4a,3gp,3g2,mj2", VideoCodec: "hevc", Width: 3840, Height: 2160},
	}
	if _, err := Commit(ctx, database, locationID, []Result{old}, 0); err != nil {
		t.Fatalf("Commit (pre-#741 shape): %v", err)
	}
	node := mustGetLiveNode(t, database, "/exports/A001_C002.mov")

	rotation := 90
	fresh := old
	fresh.FFProbe = &probe.FFProbeResult{
		FormatName: "mov,mp4,m4a,3gp,3g2,mj2", VideoCodec: "hevc", Width: 3840, Height: 2160,
		FrameRate: "30000/1001", AvgFrameRate: "30000/1001", FPS: floatPtr(30000.0 / 1001.0),
		StartTimecode: "01:02:03;04", Rotation: &rotation,
		ColorTransfer: "arib-std-b67", ColorPrimaries: "bt2020", ColorSpace: "bt2020nc",
		PixFmt: "yuv420p10le", BitDepth: 10, AudioCodec: "aac", AudioChannels: 2, AudioSampleRate: 48000,
	}
	fresh.ExifRaw = map[string]string{
		"QuickTime:StartTimecode":             "01:02:03:04",
		"XML:VideoFormatVideoFrameCaptureFps": "120p",
		"XMP:TapeName":                        "A001",
		"XMP:Scene":                           "12",
		"XMP:TakeNumber":                      "3",
		"XMP:ShotName":                        "12A",
		"XMP:CameraLabel":                     "A",
		"QuickTime:TimeCode":                  "3", // the tmcd track reference: never persisted
		"QuickTime:TimecodeTrack":             "3", // ExifTool 13.68 tmcd track reference: never persisted
	}
	fresh.ExifProbed = true
	stats, err := Commit(ctx, database, locationID, []Result{fresh}, 0)
	if err != nil {
		t.Fatalf("Commit (touched, with production fields): %v", err)
	}
	if stats.Touched != 1 {
		t.Fatalf("stats = %+v, want Touched=1", stats)
	}

	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Source+"|"+r.Key] = r.Value
	}
	want := map[string]string{
		"ffprobe|ffprobe:fps":                          "29.97",
		"ffprobe|ffprobe:frame_rate":                   "30000/1001",
		"ffprobe|ffprobe:avg_frame_rate":               "30000/1001",
		"ffprobe|ffprobe:start_timecode":               "01:02:03;04",
		"ffprobe|ffprobe:rotation":                     "90",
		"ffprobe|ffprobe:color_transfer":               "arib-std-b67",
		"ffprobe|ffprobe:color_primaries":              "bt2020",
		"ffprobe|ffprobe:color_space":                  "bt2020nc",
		"ffprobe|ffprobe:pix_fmt":                      "yuv420p10le",
		"ffprobe|ffprobe:bit_depth":                    "10",
		"ffprobe|ffprobe:hdr":                          "hlg",
		"ffprobe|ffprobe:audio_channels":               "2",
		"ffprobe|ffprobe:audio_sample_rate":            "48000",
		"ffprobe|audio_codec":                          "aac",
		"exiftool|QuickTime:StartTimecode":             "01:02:03:04",
		"exiftool|XML:VideoFormatVideoFrameCaptureFps": "120p",
		"exiftool|XMP:TapeName":                        "A001",
		"exiftool|XMP:Scene":                           "12",
		"exiftool|XMP:TakeNumber":                      "3",
		"exiftool|XMP:ShotName":                        "12A",
		"exiftool|XMP:CameraLabel":                     "A",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("metadata[%s] = %q, want %q", k, got[k], v)
		}
	}
	if _, ok := got["exiftool|QuickTime:TimeCode"]; ok {
		t.Error("QuickTime:TimeCode persisted; it is not on the allowlist")
	}
	if _, ok := got["exiftool|QuickTime:TimecodeTrack"]; ok {
		t.Error("QuickTime:TimecodeTrack persisted; it is not on the allowlist")
	}

	// A later probe that reports a different value overwrites the row.
	fresh.FFProbe.ColorTransfer = "smpte2084"
	if _, err := Commit(ctx, database, locationID, []Result{fresh}, 0); err != nil {
		t.Fatalf("Commit (touched, changed transfer): %v", err)
	}
	rows, err = database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	for _, r := range rows {
		if r.Source == "ffprobe" && r.Key == probe.FFProbeKeyHDR && r.Value != probe.HDRPQ {
			t.Errorf("ffprobe:hdr after re-probe = %q, want pq", r.Value)
		}
	}
}

// TestCommitPersistsFFProbeMetadataForLRF backs issue #228: DJI's (and
// similar drones') .lrf low-res proxy is a real MOV-ish container under
// the hood, classified as video by mediatype, so resolveFileResult's ffprobe
// gate (scan.go) runs for it exactly like any other video and Commit
// persists the resulting node_metadata rows exactly like
// TestCommitPersistsFFProbeMetadata's .mp4 case -- an .lrf result is no
// longer a special case that silently drops its FFProbe field on the
// floor.
func TestCommitPersistsFFProbeMetadataForLRF(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	result := Result{
		Path: "/dcim/DJI_0001.LRF", FileName: "DJI_0001.LRF", FileExt: "lrf",
		Size: 100, ModTime: time.Now(), FastHash: "dddddddddddddddd",
		FFProbe: &probe.FFProbeResult{
			FormatName: "mov,mp4,m4a,3gp,3g2,mj2", DurationSeconds: floatPtr(2.0),
			VideoCodec: "h264", Width: 640, Height: 360,
		},
	}
	if _, err := Commit(ctx, database, locationID, []Result{result}, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	node := mustGetLiveNode(t, database, "/dcim/DJI_0001.LRF")

	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Key] = r.Value
	}
	want := map[string]string{
		"format_name": "mov,mp4,m4a,3gp,3g2,mj2", "duration_seconds": "2",
		"video_codec": "h264", "width": "640", "height": "360",
		"ffprobe:hdr": "none",
	}
	if len(got) != len(want) {
		t.Fatalf("ffprobe rows = %d, want %d: %+v", len(got), len(want), got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("metadata[%q] = %q, want %q", k, got[k], v)
		}
	}
}

func TestPersistMetadataCapTruncates(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
	if _, err := Commit(ctx, database, locationID, []Result{
		{Path: "/cap.jpg", FileName: "cap.jpg", FileExt: "jpg", Size: 1, ModTime: time.Now(), FastHash: "aaaaaaaaaaaaaaaa"},
	}, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	node := mustGetLiveNode(t, database, "/cap.jpg")
	var scrubbed bytes.Buffer
	log := slog.New(slog.NewTextHandler(&scrubbed, &slog.HandlerOptions{Level: slog.LevelDebug}))

	kv := map[string]string{"k1": "v1", "k2": "v2", "k3": "v3", "k4": "v4", "k5": "v5"}
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return persistMetadata(ctx, q, node.ID, "internal", kv, 3, log)
	}); err != nil {
		t.Fatalf("persistMetadata: %v", err)
	}
	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3 (cap)", len(rows))
	}
	if rows[0].Key != "k1" || rows[2].Key != "k3" {
		t.Errorf("sorted truncation wrong: keys = %q %q %q", rows[0].Key, rows[1].Key, rows[2].Key)
	}
	if !strings.Contains(scrubbed.String(), "overflow dropped") {
		t.Error("expected a DEBUG overflow log line")
	}
}

// A probed altitude reaches node_metadata through the real commit path, under
// the keys the location API reads.
func TestPersistExifMetadataWritesAltitude(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	if _, err := Commit(ctx, database, locationID, []Result{
		{Path: "/exports/alt.jpg", FileName: "alt.jpg", FileExt: "jpg", Size: 100, ModTime: time.Now(), FastHash: "cccccccccccccccc"},
	}, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	node := mustGetLiveNode(t, database, "/exports/alt.jpg")

	alt, rel, abs := -12.5, 85.2, 2312.0
	exif := &probe.ExifResult{GPSAltitude: &alt, RelativeAltitude: &rel, AbsoluteAltitude: &abs}
	if err := PersistExifMetadata(ctx, database, node.ID, exif, nil); err != nil {
		t.Fatalf("PersistExifMetadata: %v", err)
	}
	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Source+"\x00"+r.Key] = r.Value
	}
	for k, want := range map[string]string{
		"exiftool\x00Composite:GPSAltitude": "-12.5",
		"exiftool\x00DJI:RelativeAltitude":  "85.2",
		"exiftool\x00DJI:AbsoluteAltitude":  "2312",
	} {
		if got[k] != want {
			t.Errorf("metadata[%q] = %q, want %q", k, got[k], want)
		}
	}
}
