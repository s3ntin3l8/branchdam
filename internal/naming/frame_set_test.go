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

func TestIsFrameName(t *testing.T) {
	for _, tc := range []struct {
		file string
		want bool
	}{
		{"TIMELAPSE_0001.JPG", true},
		{"TIMELAPSE_0001_1.JPG", true},
		{"PANO_0007.JPG", true},
		{"DJI_20260816125900_0189_D.JPG", false},
	} {
		if got := IsFrameName(tc.file); got != tc.want {
			t.Errorf("IsFrameName(%q) = %v", tc.file, got)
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
		// Unprefixed set folders under a matching kind ancestor:
		{"2026/08/timelapse/PP-101_001_0275", "TIMELAPSE_0001.DNG", true},
		{"timelapse/sub/PP-101_001_0275", "TIMELAPSE_0001_1.DNG", true},
		{"2026/08/panorama/PP-101_001_0295", "PANO_0001.DNG", true},
		{"2026/08/timelapse/PP-101_001_0275", "PANO_0001.DNG", false},
		{"2026/08/panorama/PP-101_001_0295", "TIMELAPSE_0001.DNG", false},
		{"PP-101_001_0275", "TIMELAPSE_0001.DNG", false},
		{"2026/08/photos/PP-101_001_0275", "TIMELAPSE_0001.DNG", false},
		{"2026-timelapse/PP-101_001_0275", "TIMELAPSE_0001.DNG", false},
		{"2026/08/timelapse/PP-101_001_0275", "DSC01234.DNG", false},
		{"2026/08/timelapse/_001_0275", "TIMELAPSE_0001.DNG", false},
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

func TestFrameSetMember(t *testing.T) {
	for _, tc := range []struct {
		folder, file string
		want         FrameInfo
	}{
		{"001_0189", "TIMELAPSE_0012.JPG", FrameInfo{"timelapse", "001_0189", 12}},
		{"001_0023", "pano_0001.dng", FrameInfo{"panorama", "001_0023", 1}},
		{"timelapse_DJI-Pocket-3_001_0189", "TIMELAPSE_0007.JPG", FrameInfo{"timelapse", "001_0189", 7}},
		{"panorama_unknown_camera_001_0023", "PANO_0002_1.JPG", FrameInfo{"panorama", "001_0023", 2}},
		{"2026/08/timelapse/PP-101_001_0275", "TIMELAPSE_0007.DNG", FrameInfo{"timelapse", "001_0275", 7}},
		{"2026/08/panorama/PP-101_001_0295", "PANO_0002_1.JPG", FrameInfo{"panorama", "001_0295", 2}},
		{"PP-101_001_0275", "TIMELAPSE_0007.DNG", FrameInfo{}},
		{"001_0189", "TIMELAPSE_0001.XMP", FrameInfo{}},
		{"001_0189", "TIMELAPSE_0001.MP4", FrameInfo{}},
		{"DJI_001", "DJI_20260801120000_0011_D.JPG", FrameInfo{}},
		{"DJI_001", "TIMELAPSE_0001.JPG", FrameInfo{}},
	} {
		got, ok := FrameSetMember(tc.folder, tc.file)
		if got != tc.want || ok != (tc.want != FrameInfo{}) {
			t.Errorf("FrameSetMember(%q, %q) = %+v, %v; want %+v", tc.folder, tc.file, got, ok, tc.want)
		}
	}
}

func TestFrameFile(t *testing.T) {
	for name, want := range map[string]struct {
		kind   string
		number int
		ok     bool
	}{
		"TIMELAPSE_0001.JPG": {"timelapse", 1, true},
		"PANO_0012_1.dng":    {"panorama", 12, true},
		"TIMELAPSE_0001.a.b": {},
		"DSC01101.ARW":       {},
		"PANO_0001_edit.jpg": {},
	} {
		kind, number, ok := FrameFile(name)
		if kind != want.kind || number != want.number || ok != want.ok {
			t.Errorf("FrameFile(%q) = %q, %d, %v", name, kind, number, ok)
		}
	}
}

func TestFlatFrame(t *testing.T) {
	for name, want := range map[string]string{
		"TIMELAPSE_0001.JPG":   "timelapse",
		"timelapse_0002_1.jpg": "timelapse",
		"PANO_0003.DNG":        "panorama",
		"TIMELAPSE_0001.MP4":   "",
		"TIMELAPSE_0001.xmp":   "",
		"TIMELAPSE_001.JPG":    "",
		"IMG_0001.JPG":         "",
	} {
		kind, _, ok := FlatFrame(name)
		if kind != want || ok != (want != "") {
			t.Errorf("FlatFrame(%q) = %q, %v, want %q", name, kind, ok, want)
		}
	}
}

func TestIsFrameSetFolder(t *testing.T) {
	for folder, want := range map[string]bool{
		"001_0189":                          true,
		"timelapse_DJI-Pocket-3_001_0189":   true,
		"panorama_FC_3582_001_0023":         true,
		"2026/08/timelapse/PP-101_001_0275": true,
		"2026/08/panorama/PP-101_001_0295":  true,
		"PP-101_001_0275":                   false,
		"2026/08/photos/PP-101_001_0275":    false,
		"2026/08/timelapse/_001_0275":       false,
		"08":                                false,
		"timelapse_favourites":              false,
		"2026-08-10_DJI":                    false,
	} {
		if got := IsFrameSetFolder(folder); got != want {
			t.Errorf("IsFrameSetFolder(%q) = %v, want %v", folder, got, want)
		}
	}
}

func TestRenderPathKeepingSetFolder(t *testing.T) {
	capturedAt := time.Date(2026, time.August, 16, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, tpl, folder, sourceDir, file, want string
	}{
		{
			name:   "filed timelapse with media_type",
			tpl:    "{yyyy}/{mm}/{media_type}/{original_name}",
			folder: "timelapse_PP-101_001_0275",
			file:   "TIMELAPSE_0001.DNG",
			want:   "2026/08/timelapse/PP-101_001_0275/TIMELAPSE_0001.DNG",
		},
		{
			name:      "unprefixed timelapse without media_type",
			tpl:       "{yyyy}/{mm}/{original_name}",
			folder:    "PP-101_001_0275",
			sourceDir: "2026/08/timelapse/PP-101_001_0275",
			file:      "TIMELAPSE_0001.DNG",
			want:      "2026/08/timelapse_PP-101_001_0275/TIMELAPSE_0001.DNG",
		},
		{
			name:   "filed panorama without media_type",
			tpl:    "{yyyy}/{mm}/{original_name}",
			folder: "panorama_Osmo_001_0023",
			file:   "PANO_0001.DNG",
			want:   "2026/08/panorama_Osmo_001_0023/PANO_0001.DNG",
		},
		{
			name:   "filed frame flat template",
			tpl:    "{original_name}",
			folder: "timelapse_PP-101_001_0275",
			file:   "TIMELAPSE_0001.DNG",
			want:   "timelapse_PP-101_001_0275/TIMELAPSE_0001.DNG",
		},
		{
			name:   "raw card folder",
			tpl:    "{yyyy}/{mm}/{media_type}/{original_name}",
			folder: "001_0189",
			file:   "TIMELAPSE_0001.JPG",
			want:   "2026/08/timelapse/DJI-Pocket-3_001_0189/TIMELAPSE_0001.JPG",
		},
		{
			name:   "regular photo",
			tpl:    "{yyyy}/{mm}/{media_type}/{original_name}",
			folder: "2026-08-16_DJI-Pocket-3",
			file:   "DSC01234.ARW",
			want:   "2026/08/photo/DSC01234.ARW",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := RenderPathKeepingSetFolder(tc.tpl, TemplateVars{
				CapturedAt:   capturedAt,
				CameraModel:  "DJI-Pocket-3",
				OriginalName: tc.file,
				SourceFolder: tc.folder,
				SourceDir:    tc.sourceDir,
			})
			if got != tc.want {
				t.Errorf("RenderPathKeepingSetFolder(%q, %q/%q) = %q, want %q", tc.tpl, tc.folder, tc.file, got, tc.want)
			}
		})
	}
}

func TestRenderPathMediaTypeFolder(t *testing.T) {
	capturedAt := time.Date(2026, time.August, 16, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, tpl, folder, file, want string
	}{
		{
			name:   "timelapse nested media_type",
			tpl:    "{yyyy}/{mm}/{media_type}/{original_name}",
			folder: "001_0275",
			file:   "TIMELAPSE_0001.DNG",
			want:   "2026/08/timelapse/PP-101_001_0275/TIMELAPSE_0001.DNG",
		},
		{
			name:   "panorama nested media_type",
			tpl:    "{yyyy}/{mm}/{media_type}/{original_name}",
			folder: "001_0295",
			file:   "PANO_0001.DNG",
			want:   "2026/08/panorama/PP-101_001_0295/PANO_0001.DNG",
		},
		{
			name:   "timelapse leading media_type",
			tpl:    "{media_type}/{yyyy}/{original_name}",
			folder: "001_0275",
			file:   "TIMELAPSE_0001.DNG",
			want:   "timelapse/2026/PP-101_001_0275/TIMELAPSE_0001.DNG",
		},
		{
			name:   "panorama leading media_type",
			tpl:    "{media_type}/{yyyy}/{original_name}",
			folder: "001_0295",
			file:   "PANO_0001.DNG",
			want:   "panorama/2026/PP-101_001_0295/PANO_0001.DNG",
		},
		{
			name:   "timelapse without media_type",
			tpl:    "{yyyy}/{mm}/{original_name}",
			folder: "001_0275",
			file:   "TIMELAPSE_0001.DNG",
			want:   "2026/08/timelapse_PP-101_001_0275/TIMELAPSE_0001.DNG",
		},
		{
			name:   "panorama without media_type",
			tpl:    "{yyyy}/{mm}/{original_name}",
			folder: "001_0295",
			file:   "PANO_0001.DNG",
			want:   "2026/08/panorama_PP-101_001_0295/PANO_0001.DNG",
		},
		{
			name:   "timelapse mixed media_type segment",
			tpl:    "{yyyy}-{media_type}/{original_name}",
			folder: "001_0275",
			file:   "TIMELAPSE_0001.DNG",
			want:   "2026-timelapse/timelapse_PP-101_001_0275/TIMELAPSE_0001.DNG",
		},
		{
			name:   "panorama mixed media_type segment",
			tpl:    "{yyyy}-{media_type}/{original_name}",
			folder: "001_0295",
			file:   "PANO_0001.DNG",
			want:   "2026-panorama/panorama_PP-101_001_0295/PANO_0001.DNG",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := RenderPath(tc.tpl, TemplateVars{
				CapturedAt:   capturedAt,
				CameraModel:  "PP-101",
				OriginalName: tc.file,
				SourceFolder: tc.folder,
			})
			if got != tc.want {
				t.Errorf("RenderPath(%q, %s/%s) = %q, want %q", tc.tpl, tc.folder, tc.file, got, tc.want)
			}
		})
	}
}
