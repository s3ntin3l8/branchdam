package probe

import (
	"math"
	"testing"
)

func ptr(f float64) *float64 { return &f }

func TestExifResultFromRowAltitude(t *testing.T) {
	cases := []struct {
		name          string
		row           map[string]any
		alt, rel, abs *float64
	}{
		{"none", map[string]any{}, nil, nil, nil},
		{"above sea level", map[string]any{"Composite:GPSAltitude": 2312.4}, ptr(2312.4), nil, nil},
		{"below sea level", map[string]any{"Composite:GPSAltitude": -12.0}, ptr(-12), nil, nil},
		{"dji strings", map[string]any{"XMP:RelativeAltitude": "+85.20", "XMP:AbsoluteAltitude": "+2312.45"}, nil, ptr(85.2), ptr(2312.45)},
		{"dji negative string", map[string]any{"XMP:RelativeAltitude": "-3.5"}, nil, ptr(-3.5), nil},
		{"dji numbers", map[string]any{"XMP:RelativeAltitude": 10.0}, nil, ptr(10), nil},
		{"too high", map[string]any{"Composite:GPSAltitude": 9000.5, "XMP:AbsoluteAltitude": "+12000"}, nil, nil, nil},
		{"too low", map[string]any{"Composite:GPSAltitude": -500.5}, nil, nil, nil},
		{"bounds kept", map[string]any{"Composite:GPSAltitude": -500.0, "XMP:AbsoluteAltitude": 9000.0}, ptr(-500), nil, ptr(9000)},
		{"non finite", map[string]any{"Composite:GPSAltitude": math.NaN(), "XMP:RelativeAltitude": "Inf"}, nil, nil, nil},
		{"garbage", map[string]any{"Composite:GPSAltitude": "high", "XMP:RelativeAltitude": "", "XMP:AbsoluteAltitude": nil}, nil, nil, nil},
	}
	eq := func(a, b *float64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := exifResultFromRow(tc.row)
			if !eq(got.GPSAltitude, tc.alt) || !eq(got.RelativeAltitude, tc.rel) || !eq(got.AbsoluteAltitude, tc.abs) {
				t.Errorf("got %v %v %v, want %v %v %v", deref(got.GPSAltitude), deref(got.RelativeAltitude), deref(got.AbsoluteAltitude), deref(tc.alt), deref(tc.rel), deref(tc.abs))
			}
		})
	}
}

func deref(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestExifResultWithSidecarAltitude(t *testing.T) {
	row := map[string]any{"Composite:GPSAltitude": 100.0, "XMP:RelativeAltitude": "+5"}
	sidecar := map[string]any{"XMP:GPSAltitude": 30.0, "XMP:GPSAltitudeRef": 1.0}
	got := exifResultWithSidecar(row, sidecar)
	if got.GPSAltitude == nil || *got.GPSAltitude != -30 {
		t.Errorf("GPSAltitude = %v, want the sidecar's -30", deref(got.GPSAltitude))
	}
	if got.RelativeAltitude == nil || *got.RelativeAltitude != 5 {
		t.Errorf("RelativeAltitude = %v, want the embedded 5", deref(got.RelativeAltitude))
	}
}
