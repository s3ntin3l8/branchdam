package naming

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestFrameSet(t *testing.T) {
	for _, tc := range []struct {
		folder, file, kind string
	}{
		{"001_0189", "TIMELAPSE_0001.JPG", "timelapse"},
		{"001_0189", "TIMELAPSE_0001.DNG", "timelapse"},
		{"001_0023", "PANO_0001.JPG", "panorama"},
		{"001_0023", "pano_0001.jpg", "panorama"},
		{"001_0189", "timelapse_0001.jpg", "timelapse"},
		{"DJI_001", "TIMELAPSE_0001.JPG", ""},
		{"Timelapse", "TIMELAPSE_0001.JPG", ""},
		{"", "TIMELAPSE_0001.JPG", ""},
		{"001_0189", "DJI_0001.JPG", ""},
		{"001_0189", "TIMELAPSE_00001.JPG", ""},
		{"Timelapse/001_0189", "TIMELAPSE_0001.JPG", ""},
		{"../001_0189", "TIMELAPSE_0001.JPG", ""},
		{"001_0189/..", "TIMELAPSE_0001.JPG", ""},
		{"001_0189\n", "TIMELAPSE_0001.JPG", ""},
	} {
		kind, ok := FrameSet(tc.folder, tc.file)
		if kind != tc.kind || ok != (tc.kind != "") {
			t.Errorf("FrameSet(%q, %q) = %q, %v; want %q", tc.folder, tc.file, kind, ok, tc.kind)
		}
	}
}

func TestIsRenderedFrameSetFolder(t *testing.T) {
	for _, tc := range []struct {
		folder, file string
		want         bool
	}{
		{"timelapse_DJI-Pocket-3_001_0189", "TIMELAPSE_0001.JPG", true},
		{"panorama_unknown_camera_001_0023", "PANO_0001.JPG", true},
		{"timelapse_DJI-Pocket-3_001_0189", "TIMELAPSE_0001_1.JPG", true},
		{"timelapse_DJI-Pocket-3_001_0189", "TIMELAPSE_1.JPG", false},
		{"timelapse_DJI-Pocket-3_001_0189", "PANO_0001.JPG", false},
		{"timelapse_001_0189", "TIMELAPSE_0001.JPG", false},
		{"holiday_001_0189", "TIMELAPSE_0001.JPG", false},
		{"timelapse_cam_DJI_001", "TIMELAPSE_0001.JPG", false},
		{"001_0189", "TIMELAPSE_0001.JPG", false},
	} {
		if got := IsRenderedFrameSetFolder(tc.folder, tc.file); got != tc.want {
			t.Errorf("IsRenderedFrameSetFolder(%q, %q) = %v", tc.folder, tc.file, got)
		}
	}
}

// The fixture is the contract the agent renders against too.
func TestRenderPathFrameSetFixture(t *testing.T) {
	b, err := os.ReadFile("../../docs/contract/fixtures/frame_set_paths.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		SourceFolder, FileName, CameraModel, Template, Expected string
		CapturedAt                                              int64
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range cases {
		got := RenderPath(c.Template, TemplateVars{
			CapturedAt: time.Unix(c.CapturedAt, 0), CameraModel: c.CameraModel,
			OriginalName: c.FileName, SourceFolder: c.SourceFolder,
		})
		if got != c.Expected {
			t.Errorf("RenderPath(%q, %s/%s) = %q, want %q", c.Template, c.SourceFolder, c.FileName, got, c.Expected)
		}
	}
}
