package djisrt

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseFirstPoint_BracketFormat(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "sample.srt"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	p, err := ParseFirstPoint(strings.NewReader(string(data)))
	if err != nil {
		t.Fatalf("ParseFirstPoint: %v", err)
	}
	// The fixture's first cue (FrameCnt: 1) carries
	// [latitude: 30.335120] [longitude: -81.655480] -- the second and third
	// cues have slightly different values, so returning those instead would
	// mean this test caught ParseFirstPoint reading past the first match.
	if p.Latitude != 30.335120 {
		t.Errorf("Latitude = %v, want 30.335120 (first cue, not a later one)", p.Latitude)
	}
	if p.Longitude != -81.655480 {
		t.Errorf("Longitude = %v, want -81.655480 (first cue, not a later one)", p.Longitude)
	}
}

func TestParseFirstPoint_LegacyGPSParenFormat(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "sample_legacy_gps_paren.srt"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	p, err := ParseFirstPoint(strings.NewReader(string(data)))
	if err != nil {
		t.Fatalf("ParseFirstPoint: %v", err)
	}
	// GPS(longitude,latitude,altitude) -- longitude first, see package doc.
	if p.Latitude != 30.335120 {
		t.Errorf("Latitude = %v, want 30.335120", p.Latitude)
	}
	if p.Longitude != -81.655480 {
		t.Errorf("Longitude = %v, want -81.655480", p.Longitude)
	}
}

func TestParseFirstPoint_NoGPSData(t *testing.T) {
	text := `1
00:00:00,000 --> 00:00:00,033
<font size="28">FrameCnt: 1, DiffTime: 33ms
2024-03-20 12:59:17,819
[iso: 400] [shutter: 1/320.0] [fnum: 1.7]</font>
`
	_, err := ParseFirstPoint(strings.NewReader(text))
	if !errors.Is(err, ErrNoGPSData) {
		t.Fatalf("err = %v, want ErrNoGPSData", err)
	}
}

func TestParseFirstPoint_EmptyInput(t *testing.T) {
	_, err := ParseFirstPoint(strings.NewReader(""))
	if !errors.Is(err, ErrNoGPSData) {
		t.Fatalf("err = %v, want ErrNoGPSData", err)
	}
}

func TestParseFirstPoint_CaseAndSpacingTolerance(t *testing.T) {
	// Observed firmware variance: uppercase keys, a space before the colon.
	text := `[LATITUDE : 12.5] [LONGITUDE : -45.25]`
	p, err := ParseFirstPoint(strings.NewReader(text))
	if err != nil {
		t.Fatalf("ParseFirstPoint: %v", err)
	}
	if p.Latitude != 12.5 || p.Longitude != -45.25 {
		t.Errorf("got (%v, %v), want (12.5, -45.25)", p.Latitude, p.Longitude)
	}
}

func TestParseFirstPoint_CRLF(t *testing.T) {
	text := "1\r\n00:00:00,000 --> 00:00:00,033\r\n[latitude: 1.0] [longitude: 2.0]\r\n"
	p, err := ParseFirstPoint(strings.NewReader(text))
	if err != nil {
		t.Fatalf("ParseFirstPoint: %v", err)
	}
	if p.Latitude != 1.0 || p.Longitude != 2.0 {
		t.Errorf("got (%v, %v), want (1.0, 2.0)", p.Latitude, p.Longitude)
	}
}

// TestParseFirstPoint_SkipsPreLockZeroZero proves ParseFirstPoint skips
// past DJI's common pre-GPS-lock leading (0,0) placeholder cues and returns
// the aircraft's actual first fix later in the file, rather than returning
// the bogus (0,0) point as if it were real (see isValidFix's doc comment).
func TestParseFirstPoint_SkipsPreLockZeroZero(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "sample_prelock_zero.srt"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	p, err := ParseFirstPoint(strings.NewReader(string(data)))
	if err != nil {
		t.Fatalf("ParseFirstPoint: %v", err)
	}
	if p.Latitude != 30.335120 {
		t.Errorf("Latitude = %v, want 30.335120 (the first post-lock fix, not the (0,0) placeholder)", p.Latitude)
	}
	if p.Longitude != -81.655480 {
		t.Errorf("Longitude = %v, want -81.655480 (the first post-lock fix, not the (0,0) placeholder)", p.Longitude)
	}
}

// TestParseFirstPoint_ZeroZeroOnlyIsNoGPSData proves a file whose ONLY
// coordinates are the pre-lock (0,0) placeholder (GPS lock never acquired
// before the sidecar ends) correctly reports ErrNoGPSData rather than
// returning (0,0) as if it were a real fix.
func TestParseFirstPoint_ZeroZeroOnlyIsNoGPSData(t *testing.T) {
	text := `[latitude: 0.000000] [longitude: 0.000000]`
	_, err := ParseFirstPoint(strings.NewReader(text))
	if !errors.Is(err, ErrNoGPSData) {
		t.Fatalf("err = %v, want ErrNoGPSData", err)
	}
}

// TestParseFirstPoint_OutOfRangeCoordinatesRejected proves a
// syntactically-matched but out-of-range value (not a real decimal-degree
// coordinate) is rejected rather than returned, and parsing continues to
// look for a valid fix.
func TestParseFirstPoint_OutOfRangeCoordinatesRejected(t *testing.T) {
	t.Run("out of range then valid", func(t *testing.T) {
		text := "[latitude: 3012.5] [longitude: 200.0]\n[latitude: 30.335120] [longitude: -81.655480]"
		p, err := ParseFirstPoint(strings.NewReader(text))
		if err != nil {
			t.Fatalf("ParseFirstPoint: %v", err)
		}
		if p.Latitude != 30.335120 || p.Longitude != -81.655480 {
			t.Errorf("got (%v, %v), want the valid second fix (30.335120, -81.655480)", p.Latitude, p.Longitude)
		}
	})

	t.Run("out of range only is ErrNoGPSData", func(t *testing.T) {
		text := "[latitude: 3012.5] [longitude: 200.0]"
		_, err := ParseFirstPoint(strings.NewReader(text))
		if !errors.Is(err, ErrNoGPSData) {
			t.Fatalf("err = %v, want ErrNoGPSData", err)
		}
	})
}

func TestIsValidFix(t *testing.T) {
	cases := []struct {
		name     string
		lat, lon float64
		want     bool
	}{
		{"valid", 30.335120, -81.655480, true},
		{"zero,zero rejected (pre-lock placeholder)", 0, 0, false},
		{"lat too high", 90.1, 0, false},
		{"lat too low", -90.1, 0, false},
		{"lon too high", 0, 180.1, false},
		{"lon too low", 0, -180.1, false},
		{"boundary lat/lon accepted", 90, 180, true},
		{"boundary negative lat/lon accepted", -90, -180, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isValidFix(tc.lat, tc.lon); got != tc.want {
				t.Errorf("isValidFix(%v, %v) = %v, want %v", tc.lat, tc.lon, got, tc.want)
			}
		})
	}
}

func TestParseFrames_MultiFrameFixture(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "sample_track.srt"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	frames, err := ParseFrames(strings.NewReader(string(data)))
	if err != nil {
		t.Fatalf("ParseFrames: %v", err)
	}
	// Cue 1 is pre-lock (0,0) and must be skipped; cues 2..6 are valid.
	if len(frames) != 5 {
		t.Fatalf("len(frames) = %d, want 5", len(frames))
	}
	first := frames[0]
	if first.TimeOffsetMs != 500 {
		t.Errorf("first.TimeOffsetMs = %d, want 500", first.TimeOffsetMs)
	}
	if first.Latitude != 30.335100 || first.Longitude != -81.655500 {
		t.Errorf("first coords = (%v, %v), want (30.335100, -81.655500)", first.Latitude, first.Longitude)
	}
	if first.RelAlt == nil || *first.RelAlt != 5.0 {
		t.Errorf("first.RelAlt = %v, want 5.0", first.RelAlt)
	}
	if first.AbsAlt == nil || *first.AbsAlt != -33.8 {
		t.Errorf("first.AbsAlt = %v, want -33.8", first.AbsAlt)
	}
	if first.ISO == nil || *first.ISO != 200 {
		t.Errorf("first.ISO = %v, want 200", first.ISO)
	}
	if first.Shutter != "1/400.0" {
		t.Errorf("first.Shutter = %q, want %q", first.Shutter, "1/400.0")
	}
	if first.FNum == nil || *first.FNum != 2.8 {
		t.Errorf("first.FNum = %v, want 2.8", first.FNum)
	}

	last := frames[len(frames)-1]
	if last.TimeOffsetMs != 2350 {
		t.Errorf("last.TimeOffsetMs = %d, want 2350", last.TimeOffsetMs)
	}
	if last.ISO == nil || *last.ISO != 800 {
		t.Errorf("last.ISO = %v, want 800", last.ISO)
	}
	if last.RelAlt == nil || *last.RelAlt != 25.5 {
		t.Errorf("last.RelAlt = %v, want 25.5", last.RelAlt)
	}
}

func TestParseTrack_DownsampleKeepsFirstAndLast(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "sample_track.srt"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	track, err := ParseTrack(strings.NewReader(string(data)))
	if err != nil {
		t.Fatalf("ParseTrack: %v", err)
	}
	// Valid cues are at 500, 1000, 1500, 2000, 2350 ms.
	// Downsampling keeps: 500 (first), 1500 (>= 500+1000), 2350 (last).
	if len(track) != 3 {
		t.Fatalf("len(track) = %d, want 3 (got %+v)", len(track), track)
	}
	if track[0].TimeOffsetMs != 500 {
		t.Errorf("track[0].TimeOffsetMs = %d, want 500 (first)", track[0].TimeOffsetMs)
	}
	if track[1].TimeOffsetMs != 1500 {
		t.Errorf("track[1].TimeOffsetMs = %d, want 1500", track[1].TimeOffsetMs)
	}
	if track[2].TimeOffsetMs != 2350 {
		t.Errorf("track[2].TimeOffsetMs = %d, want 2350 (last)", track[2].TimeOffsetMs)
	}
}

func TestDownsample_SubSecondShortClipKeepsFirstAndLast(t *testing.T) {
	frames := []Frame{
		{TimeOffsetMs: 0, Latitude: 30.0, Longitude: -81.0},
		{TimeOffsetMs: 200, Latitude: 30.1, Longitude: -81.1},
		{TimeOffsetMs: 400, Latitude: 30.2, Longitude: -81.2},
	}
	got := Downsample(frames, TrackIntervalMs)
	if len(got) != 2 {
		t.Fatalf("len(got) = %d, want 2", len(got))
	}
	if got[0].TimeOffsetMs != 0 || got[1].TimeOffsetMs != 400 {
		t.Errorf("got offsets = [%d, %d], want [0, 400]", got[0].TimeOffsetMs, got[1].TimeOffsetMs)
	}
}

func TestParseFrames_LegacyGPSParenAlt(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "sample_legacy_gps_paren.srt"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	frames, err := ParseFrames(strings.NewReader(string(data)))
	if err != nil {
		t.Fatalf("ParseFrames: %v", err)
	}
	if len(frames) != 2 {
		t.Fatalf("len(frames) = %d, want 2", len(frames))
	}
	if frames[0].RelAlt == nil || *frames[0].RelAlt != 50.0 {
		t.Errorf("frames[0].RelAlt = %v, want 50.0", frames[0].RelAlt)
	}
	if frames[1].TimeOffsetMs != 33 {
		t.Errorf("frames[1].TimeOffsetMs = %d, want 33", frames[1].TimeOffsetMs)
	}
}

func TestDownsample_DuplicateTrailingTimestamp(t *testing.T) {
	// 3-cue input whose last two cues share t_ms=1500: Downsample must replace
	// the 1500 point with the final frame rather than emitting a duplicate t_ms.
	text := `1
00:00:00,000 --> 00:00:00,500
[latitude: 30.0] [longitude: -81.0] [rel_alt: 5.0]

2
00:00:01,500 --> 00:00:02,000
[latitude: 30.1] [longitude: -81.1] [rel_alt: 10.0]

3
00:00:01,500 --> 00:00:02,000
[latitude: 30.2] [longitude: -81.2] [rel_alt: 15.0]
`
	track, err := ParseTrack(strings.NewReader(text))
	if err != nil {
		t.Fatalf("ParseTrack: %v", err)
	}
	if len(track) != 2 {
		t.Fatalf("len(track) = %d, want 2 (got %+v)", len(track), track)
	}
	if track[0].TimeOffsetMs != 0 || track[1].TimeOffsetMs != 1500 {
		t.Errorf("got offsets = [%d, %d], want [0, 1500]", track[0].TimeOffsetMs, track[1].TimeOffsetMs)
	}
	if track[1].Latitude != 30.2 || track[1].Longitude != -81.2 {
		t.Errorf("last point = (%v, %v), want (30.2, -81.2)", track[1].Latitude, track[1].Longitude)
	}

	// 2-frame input with identical timestamps collapses to the final frame.
	twoSame := Downsample([]Frame{
		{TimeOffsetMs: 500, Latitude: 30.0, Longitude: -81.0},
		{TimeOffsetMs: 500, Latitude: 30.1, Longitude: -81.1},
	}, TrackIntervalMs)
	if len(twoSame) != 1 || twoSame[0].Latitude != 30.1 {
		t.Errorf("2-frame duplicate = %+v, want single frame with Lat 30.1", twoSame)
	}
}

func TestIsTelemetry(t *testing.T) {
	fixtures := []struct {
		name string
		want bool
	}{
		{name: "sample.srt", want: true},
		{name: "sample_track.srt", want: true},
		{name: "sample_prelock_zero.srt", want: true},
		{name: "sample_legacy_gps_paren.srt", want: true},
		{name: "sample_nofix.srt", want: true},
		{name: "sample_subtitle.srt", want: false},
	}

	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			f, err := os.Open(filepath.Join("testdata", tc.name))
			if err != nil {
				t.Fatalf("open fixture: %v", err)
			}
			defer func() { _ = f.Close() }()

			got, err := IsTelemetry(f)
			if err != nil {
				t.Fatalf("IsTelemetry: %v", err)
			}
			if got != tc.want {
				t.Errorf("IsTelemetry(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}

	t.Run("empty input is false", func(t *testing.T) {
		got, err := IsTelemetry(strings.NewReader(""))
		if err != nil {
			t.Fatalf("IsTelemetry: %v", err)
		}
		if got {
			t.Error("IsTelemetry(empty) = true, want false")
		}
	})

	t.Run("legacy GPS(0,0,0) is true", func(t *testing.T) {
		got, err := IsTelemetry(strings.NewReader("1\n00:00:00,000 --> 00:00:00,033\nGPS(0.000000,0.000000,0.0)\n"))
		if err != nil {
			t.Fatalf("IsTelemetry: %v", err)
		}
		if !got {
			t.Error("IsTelemetry(GPS(0,0,0)) = false, want true")
		}
	})

	t.Run("out-of-range coordinates are false", func(t *testing.T) {
		got, err := IsTelemetry(strings.NewReader("1\n00:00:00,000 --> 00:00:00,033\n[latitude: 95.0] [longitude: 10.0]\n"))
		if err != nil {
			t.Fatalf("IsTelemetry: %v", err)
		}
		if got {
			t.Error("IsTelemetry(out of range) = true, want false")
		}
	})
}

func TestParseFirstPoint_ZeroBracketFallsThroughToLegacyGPS(t *testing.T) {
	text := "1\n00:00:00,000 --> 00:00:00,033\n[latitude: 0.000000] [longitude: 0.000000] GPS(-81.123456,30.123456,10.0)\n"
	p, err := ParseFirstPoint(strings.NewReader(text))
	if err != nil {
		t.Fatalf("ParseFirstPoint: %v", err)
	}
	if p.Latitude != 30.123456 || p.Longitude != -81.123456 {
		t.Errorf("got (%v, %v), want (30.123456, -81.123456)", p.Latitude, p.Longitude)
	}
}
