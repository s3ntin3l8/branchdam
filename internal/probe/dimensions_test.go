package probe

import "testing"

func TestExifResultImageSize(t *testing.T) {
	for _, tc := range []struct {
		name          string
		row           map[string]any
		width, height int
	}{
		{"file tags", map[string]any{"File:ImageWidth": 6000.0, "File:ImageHeight": 4000.0, "Composite:ImageSize": "160 120"}, 6000, 4000},
		{"composite only, -n form", map[string]any{"Composite:ImageSize": "7 3"}, 7, 3},
		{"composite only, printed form", map[string]any{"Composite:ImageSize": "8256x5504"}, 8256, 5504},
		{"exif fallback", map[string]any{"EXIF:ExifImageWidth": 640.0, "EXIF:ExifImageHeight": 480.0}, 640, 480},
		{"neither", map[string]any{"EXIF:Make": "Sony"}, 0, 0},
		{"non-positive", map[string]any{"File:ImageWidth": 0.0, "File:ImageHeight": 4000.0}, 0, 0},
		{"non-integer", map[string]any{"Composite:ImageSize": "12.5 3"}, 0, 0},
		{"halves never mixed", map[string]any{"File:ImageWidth": 6000.0, "EXIF:ExifImageHeight": 480.0}, 0, 0},
	} {
		got := exifResultFromRow(tc.row)
		if got.Width != tc.width || got.Height != tc.height {
			t.Errorf("%s: size = %dx%d, want %dx%d", tc.name, got.Width, got.Height, tc.width, tc.height)
		}
	}
}

func TestDisplaySize(t *testing.T) {
	for _, tc := range []struct {
		name                                 string
		width, height, orientation, rotation int
		wantW, wantH                         int
		wantOK                               bool
	}{
		{"orientation 1", 6000, 4000, 1, 0, 6000, 4000, true},
		{"orientation 6", 6000, 4000, 6, 0, 4000, 6000, true},
		{"orientation 8", 6000, 4000, 8, 0, 4000, 6000, true},
		{"orientation 3", 6000, 4000, 3, 0, 6000, 4000, true},
		{"rotation 90", 1920, 1080, 0, 90, 1080, 1920, true},
		{"rotation -90", 1920, 1080, 0, -90, 1080, 1920, true},
		{"rotation 270", 1920, 1080, 0, 270, 1080, 1920, true},
		{"rotation 180", 1920, 1080, 0, 180, 1920, 1080, true},
		{"no size", 0, 0, 6, 0, 0, 0, false},
		{"negative height", 1920, -1, 0, 0, 0, 0, false},
		{"invalid orientation", 1920, 1080, 9, 0, 0, 0, false},
	} {
		w, h, ok := DisplaySize(tc.width, tc.height, tc.orientation, tc.rotation)
		if w != tc.wantW || h != tc.wantH || ok != tc.wantOK {
			t.Errorf("%s: DisplaySize = %d, %d, %t; want %d, %d, %t", tc.name, w, h, ok, tc.wantW, tc.wantH, tc.wantOK)
		}
	}
}
