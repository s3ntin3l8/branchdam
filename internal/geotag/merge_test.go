package geotag

import (
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/djisrt"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

func fptr(v float64) *float64 { return &v }
func iptr(v int) *int         { return &v }

func TestMergeTelemetry(t *testing.T) {
	t.Run("srt alt_rel wins and video coordinates and angles win", func(t *testing.T) {
		srt := []djisrt.Frame{
			{
				TimeOffsetMs: 500,
				Latitude:     30.335100,
				Longitude:    -81.655500,
				RelAlt:       fptr(25.5),
				AbsAlt:       fptr(10.0),
				ISO:          iptr(400),
				Shutter:      "1/250",
				FNum:         fptr(1.7),
			},
		}
		emb := []probe.DJITelemetryFrame{
			{
				TimeOffsetMs: 500,
				Latitude:     30.335123456,
				Longitude:    -81.655567890,
				RelAlt:       fptr(99.9),
				AbsAlt:       fptr(88.8),
				Roll:         fptr(1.5),
				Pitch:        fptr(-3.2),
				Yaw:          fptr(145.0),
				GimbalPitch:  fptr(-20.0),
				GimbalYaw:    fptr(140.5),
				GimbalRoll:   fptr(0.1),
			},
		}
		got := MergeTelemetry(srt, emb)
		if len(got) != 1 {
			t.Fatalf("len = %d, want 1", len(got))
		}
		f := got[0]
		if f.Latitude != 30.335123456 || f.Longitude != -81.655567890 {
			t.Errorf("coords = (%v, %v), want video coords", f.Latitude, f.Longitude)
		}
		if f.RelAlt == nil || *f.RelAlt != 25.5 {
			t.Errorf("RelAlt = %v, want 25.5 from .srt", f.RelAlt)
		}
		if f.AbsAlt == nil || *f.AbsAlt != 10.0 {
			t.Errorf("AbsAlt = %v, want 10.0 from .srt", f.AbsAlt)
		}
		if f.Roll == nil || *f.Roll != 1.5 || f.Pitch == nil || *f.Pitch != -3.2 || f.Yaw == nil || *f.Yaw != 145.0 {
			t.Errorf("drone angles = (%v, %v, %v), want (1.5, -3.2, 145.0)", f.Roll, f.Pitch, f.Yaw)
		}
		if f.GimbalPitch == nil || *f.GimbalPitch != -20.0 || f.GimbalYaw == nil || *f.GimbalYaw != 140.5 || f.GimbalRoll == nil || *f.GimbalRoll != 0.1 {
			t.Errorf("gimbal angles = (%v, %v, %v), want (-20.0, 140.5, 0.1)", f.GimbalPitch, f.GimbalYaw, f.GimbalRoll)
		}
		if f.ISO == nil || *f.ISO != 400 || f.Shutter != "1/250" || f.FNum == nil || *f.FNum != 1.7 {
			t.Errorf("exposure = (%v, %q, %v), want (400, 1/250, 1.7)", f.ISO, f.Shutter, f.FNum)
		}
	})

	t.Run("srt-only list matches today unchanged", func(t *testing.T) {
		srt := []djisrt.Frame{
			{TimeOffsetMs: 500, Latitude: 30.3351, Longitude: -81.6555, RelAlt: fptr(5.0)},
			{TimeOffsetMs: 1500, Latitude: 30.3352, Longitude: -81.6554, RelAlt: fptr(15.0)},
		}
		got := MergeTelemetry(srt, nil)
		if len(got) != 2 {
			t.Fatalf("len = %d, want 2", len(got))
		}
		for i := range srt {
			if got[i].TimeOffsetMs != srt[i].TimeOffsetMs || got[i].Latitude != srt[i].Latitude || got[i].Longitude != srt[i].Longitude {
				t.Errorf("got[%d] = %+v, want %+v", i, got[i], srt[i])
			}
			if got[i].Roll != nil || got[i].Yaw != nil || got[i].GimbalYaw != nil {
				t.Errorf("got[%d] unexpectedly has angles: %+v", i, got[i])
			}
		}
	})

	t.Run("video-only list produces a track", func(t *testing.T) {
		emb := []probe.DJITelemetryFrame{
			{TimeOffsetMs: 0, Latitude: 0, Longitude: 0, Yaw: fptr(10.0)}, // pre-lock 0,0 skipped
			{TimeOffsetMs: 33, Latitude: 30.3351, Longitude: -81.6555, RelAlt: fptr(12.0), AbsAlt: fptr(-26.0), Yaw: fptr(90.0)},
			{TimeOffsetMs: 1033, Latitude: 30.3352, Longitude: -81.6554, RelAlt: fptr(18.0), AbsAlt: fptr(-20.0), Yaw: fptr(95.0)},
		}
		got := MergeTelemetry(nil, emb)
		if len(got) != 2 {
			t.Fatalf("len = %d, want 2 (0,0 pre-lock skipped)", len(got))
		}
		if got[0].TimeOffsetMs != 33 || got[0].Yaw == nil || *got[0].Yaw != 90.0 {
			t.Errorf("got[0] = %+v, want t=33 yaw=90", got[0])
		}
		if got[1].RelAlt == nil || *got[1].RelAlt != 18.0 {
			t.Errorf("got[1].RelAlt = %v, want 18.0", got[1].RelAlt)
		}
	})

	t.Run("0,0 video frame falls back to srt position while keeping angles", func(t *testing.T) {
		srt := []djisrt.Frame{
			{TimeOffsetMs: 0, Latitude: 30.335100, Longitude: -81.655500, RelAlt: fptr(6.5)},
		}
		emb := []probe.DJITelemetryFrame{
			{TimeOffsetMs: 0, Latitude: 0, Longitude: 0, Yaw: fptr(42.0)},
		}
		got := MergeTelemetry(srt, emb)
		if len(got) != 1 {
			t.Fatalf("len = %d, want 1", len(got))
		}
		if got[0].Latitude != 30.335100 || got[0].Longitude != -81.655500 {
			t.Errorf("coords = (%v, %v), want srt fallback", got[0].Latitude, got[0].Longitude)
		}
		if got[0].Yaw == nil || *got[0].Yaw != 42.0 {
			t.Errorf("Yaw = %v, want 42.0", got[0].Yaw)
		}
	})

	t.Run("frames offset by less than one interval are paired", func(t *testing.T) {
		srt := []djisrt.Frame{
			{TimeOffsetMs: 0, Latitude: 30.3351, Longitude: -81.6555, RelAlt: fptr(5.0)},
			{TimeOffsetMs: 33, Latitude: 30.3352, Longitude: -81.6554, RelAlt: fptr(6.0)},
			{TimeOffsetMs: 66, Latitude: 30.3353, Longitude: -81.6553, RelAlt: fptr(7.0)},
		}
		emb := []probe.DJITelemetryFrame{
			{TimeOffsetMs: 12, Latitude: 30.33511, Longitude: -81.65551, Yaw: fptr(100.0)},
			{TimeOffsetMs: 45, Latitude: 30.33521, Longitude: -81.65541, Yaw: fptr(110.0)},
			{TimeOffsetMs: 78, Latitude: 30.33531, Longitude: -81.65531, Yaw: fptr(120.0)},
		}
		got := MergeTelemetry(srt, emb)
		if len(got) != 3 {
			t.Fatalf("len = %d, want 3 paired frames", len(got))
		}
		for i, wantYaw := range []float64{100.0, 110.0, 120.0} {
			if got[i].Yaw == nil || *got[i].Yaw != wantYaw {
				t.Errorf("got[%d].Yaw = %v, want %v", i, got[i].Yaw, wantYaw)
			}
			if got[i].RelAlt == nil {
				t.Errorf("got[%d].RelAlt = nil, want .srt value", i)
			}
		}
	})
}
