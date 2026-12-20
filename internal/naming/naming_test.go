package naming

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestStem(t *testing.T) {
	cases := map[string]string{
		"DSC01234.ARW":        "dsc01234",
		"DSC01234_edited.jpg": "dsc01234_edited", // not a recognized suffix -- only the exact patterns below are stripped
		"render_v1_proxy.jpg": "render",
		"IMG_0001-2.jpg":      "img_0001",
		"IMG_0001 copy.jpg":   "img_0001",
		"IMG_0001(1).jpg":     "img_0001",
		"plain.jpg":           "plain",
		"no_extension_at_all": "no_extension_at_all",
		"x_edit_1.jpg":        "x",
		"x_edit_12.jpg":       "x",
		"x_edit_123.jpg":      "x",
		"x 2.jpg":             "x",
		"x copy 2.jpg":        "x",
		"Photo 2026.jpg":      "photo 2026",
		"IMG 1234.jpg":        "img 1234",

		// H3 regression: a camera's own hyphen-numbered default naming
		// (Sony DSC-NNNN, some IMG-NNNN variants) must NOT collapse to a
		// bare "dsc"/"img" shared by every file in the shoot -- the -\d+
		// suffix branch is bounded to 1-2 digits precisely so these stay
		// distinct. See indexSuffixRe's doc comment.
		"DSC-0001.JPG": "dsc-0001",
		"IMG-1234.jpg": "img-1234",
		// The genuine "-N" duplicate-index case (OS auto-renaming, always
		// small) is still stripped -- 1-2 digits is the intended bound, not
		// a regression in disguise.
		"photo-2.jpg":  "photo",
		"photo-12.jpg": "photo",
		// 3+ digits after a hyphen reads as a camera serial/frame number,
		// not a duplicate index, and is deliberately left alone.
		"photo-123.jpg": "photo-123",

		// Issue #132: an unpadded 1-2 digit hyphen-numbering scheme -- a
		// camera counter that never reaches 3 digits, or a human numbering
		// a batch "trip-1.jpg".."trip-45.jpg" -- still reads as the "-N
		// duplicate index" pattern and collapses to a shared stem, same as
		// before. What's new is that Kind (TestSuffixKind below) now tells
		// internal/graph's FilenameStemResolver this collapse happened via
		// an index marker, so the resolver can gate on it (require a bare
		// anchor file, cap confidence below auto-accept) instead of trusting
		// the collapsed stem outright.
		"DSC-01.JPG": "dsc",
		"DSC-99.JPG": "dsc",
	}
	for in, want := range cases {
		if got := Stem(in); got != want {
			t.Errorf("Stem(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestSuffixKind asserts Analyze's classification of the suffix it stripped
// (if any) -- the signal internal/graph's FilenameStemResolver gates
// AUTO_ACCEPTED on for issue #132.
func TestSuffixKind(t *testing.T) {
	cases := map[string]SuffixKind{
		// index markers -- duplicate-index suffixes
		"DSC-01.JPG":      SuffixIndex,
		"photo-2.jpg":     SuffixIndex,
		"photo-12.jpg":    SuffixIndex,
		"IMG_0001-2.jpg":  SuffixIndex,
		"IMG_0001(1).jpg": SuffixIndex,
		"x 2.jpg":         SuffixIndex,
		"x copy 2.jpg":    SuffixIndex,

		// role markers -- derivation-role suffixes
		"render_v1_proxy.jpg": SuffixRole,
		"IMG_0001 copy.jpg":   SuffixRole,
		"x_edit_1.jpg":        SuffixRole,
		"x_edit_12.jpg":       SuffixRole,
		"x_edit_123.jpg":      SuffixRole,

		// nothing stripped
		"DSC-0001.JPG":   SuffixNone,
		"plain.jpg":      SuffixNone,
		"photo-123.jpg":  SuffixNone,
		"Photo 2026.jpg": SuffixNone,
		"IMG 1234.jpg":   SuffixNone,

		// mixed: both an index and a role marker stripped -- index
		// ambiguity dominates, since that's the one the resolver gates on,
		// regardless of which marker was adjacent to the stem in the
		// original filename.
		"photo-2_edit.jpg": SuffixIndex, // index marker adjacent to the stem
		// The reverse order: role marker adjacent to the stem, index marker
		// further out. Still SuffixIndex here (Analyze always tries the
		// index alternative first each loop iteration, so ordering in the
		// original filename doesn't change the result) -- this is the case
		// migration 00006's doc comment documents as its one conservative
		// miss: the migration's SQL only inspects the single character
		// immediately after the stored stem ('_' here, not '-'/'('), so it
		// can't see the index marker that a mixed-order filename like this
		// one stripped further out. The Go-side Kind classification pinned
		// here is what future resolves rely on regardless.
		"photo_edit-2.jpg": SuffixIndex,
	}
	for in, want := range cases {
		if got := Kind(in); got != want {
			t.Errorf("Kind(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestValidatePathTemplate(t *testing.T) {
	const dotError = "Path segments \".\" and \"..\" are forbidden."
	const filenameError = "The final segment must include {original_name} or {stem}."
	cases := []struct {
		name     string
		template string
		want     []string
	}{
		{name: "default"},
		{"middle dot", "photos/./{original_name}", []string{dotError}},
		{"middle dot-dot", "photos/../{original_name}", []string{dotError}},
		{"final dot", "photos/{stem}/.", []string{dotError, filenameError}},
		{"final dot-dot", "photos/{stem}/..", []string{dotError, filenameError}},
		{"trailing slash", "photos/{stem}/", []string{filenameError}},
		{"repeated unknown token", "{camera}/{camera}/{original_name}", []string{`Unknown token "{camera}".`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ValidatePathTemplate(tc.template); !slices.Equal(got, tc.want) {
				t.Errorf("ValidatePathTemplate(%q) = %q, want %q", tc.template, got, tc.want)
			}
		})
	}
}

func TestSupportedTokensValidateAndRender(t *testing.T) {
	var placeholders, examples []string
	for _, token := range SupportedTokens() {
		placeholders = append(placeholders, "{"+token.Name+"}")
		examples = append(examples, token.Example)
	}
	template := strings.Join(placeholders, "-")
	if problems := ValidatePathTemplate(template); len(problems) != 0 {
		t.Fatalf("the full token catalog should validate: %v", problems)
	}
	if got, want := RenderPath(template, ExampleTemplateVars()), strings.Join(examples, "-"); got != want {
		t.Errorf("RenderPath(%q) = %q, want %q", template, got, want)
	}
}

func TestRenderPath(t *testing.T) {
	capturedAt := time.Date(2026, time.August, 29, 14, 30, 0, 0, time.UTC)
	vars := TemplateVars{
		CapturedAt:   capturedAt,
		CameraMake:   "Sony",
		CameraModel:  "Sony ILCE-7M4",
		OriginalName: "DSC01234.ARW",
	}

	got := RenderPath("", vars)
	want := "2026/2026-08-29_Sony ILCE-7M4/DSC01234.ARW"
	if got != want {
		t.Errorf("RenderPath default = %q, want %q", got, want)
	}

	customTpl := "{yyyy}/{mm}/{camera_make}/{camera_model}/{stem}_processed.{ext}"
	gotCustom := RenderPath(customTpl, vars)
	wantCustom := "2026/08/Sony/Sony ILCE-7M4/DSC01234_processed.ARW"
	if gotCustom != wantCustom {
		t.Errorf("RenderPath custom = %q, want %q", gotCustom, wantCustom)
	}

	// Test fallback for missing camera model and missing camera make
	varsNoCam := TemplateVars{
		CapturedAt:   capturedAt,
		CameraMake:   "",
		CameraModel:  "",
		OriginalName: "IMG_001.JPG",
	}
	gotNoCam := RenderPath("", varsNoCam)
	wantNoCam := "2026/2026-08-29_unknown_camera/IMG_001.JPG"
	if gotNoCam != wantNoCam {
		t.Errorf("RenderPath no camera = %q, want %q", gotNoCam, wantNoCam)
	}
	gotNoMake := RenderPath("{camera_make}/{original_name}", varsNoCam)
	wantNoMake := "unknown_make/IMG_001.JPG"
	if gotNoMake != wantNoMake {
		t.Errorf("RenderPath no make = %q, want %q", gotNoMake, wantNoMake)
	}
}

func TestRenderPathTimeMediaTypeAndLens(t *testing.T) {
	capturedAt := time.Date(2026, time.August, 30, 1, 2, 3, 0, time.FixedZone("UTC+2", 2*60*60))
	const tpl = "{yyyy}-{mm}-{dd}/{hh}-{min}-{ss}/{media_type}/{lens_model}/{original_name}"
	for _, tc := range []struct {
		name     string
		lens     string
		wantTail string
	}{
		{"clip.MP4", "24/70mm", "video/24_70mm/clip.MP4"},
		{"clip.R3D", "", "video/unknown_lens/clip.R3D"},
		{"photo.JPG", "../..", "photo/.._../photo.JPG"},
		{"photo.ARW", "  ", "photo/unknown_lens/photo.ARW"},
		{"clip.SRT", "", "other/unknown_lens/clip.SRT"},
		{"untitled", "", "other/unknown_lens/untitled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := RenderPath(tpl, TemplateVars{
				CapturedAt:   capturedAt,
				LensModel:    tc.lens,
				OriginalName: tc.name,
			})
			want := "2026-08-29/23-02-03/" + tc.wantTail
			if got != want {
				t.Errorf("RenderPath = %q, want %q", got, want)
			}
		})
	}
}

func TestRenderPathMediaType(t *testing.T) {
	for want, exts := range map[string][]string{
		"audio": {"mp3", "wav", "flac", "m4a", "aac", "ogg", "oga", "opus", "wma", "aif", "aiff", "alac"},
		"video": {"mp4", "lrf", "braw"},
		"photo": {"jpg", "arw"},
		"other": {"srt", "xmp", "txt"},
	} {
		for _, ext := range exts {
			for _, e := range []string{ext, strings.ToUpper(ext)} {
				name := "file." + e
				if got := RenderPath("{media_type}/{original_name}", TemplateVars{OriginalName: name}); got != want+"/"+name {
					t.Errorf("RenderPath(%q) = %q, want %q", name, got, want+"/"+name)
				}
			}
		}
	}
}

// EXIF-derived directory names must stay within a single path segment and
// cannot refer to the current or parent directory.
func TestRenderPathRejectsRelativeSegments(t *testing.T) {
	capturedAt := time.Date(2026, time.August, 29, 14, 30, 0, 0, time.UTC)
	for _, token := range []string{"{camera_model}", "{camera_make}", "{lens_model}"} {
		t.Run(token, func(t *testing.T) {
			for _, value := range []string{"..", ".", "...", "../..", ".. ", " ..", ". .", "DJI/Neo", `DJI\Neo`} {
				got := RenderPath(token+"/{original_name}", TemplateVars{
					CapturedAt:   capturedAt,
					CameraModel:  value,
					CameraMake:   value,
					LensModel:    value,
					OriginalName: "IMG_001.JPG",
				})
				segments := strings.Split(got, "/")
				if len(segments) != 2 {
					t.Errorf("RenderPath with %q = %q, expected 2 path segments", value, got)
				}
				for _, segment := range segments {
					if segment == "." || segment == ".." {
						t.Errorf("RenderPath with %q = %q contains relative segment %q", value, got, segment)
					}
				}
			}
		})
	}
}

// TestSanitizeSegmentKeepsOrdinaryNames pins that the dot rule only
// catches a segment made ENTIRELY of dots: a name that merely contains
// dots is an ordinary filename and must survive untouched.
func TestSanitizeSegmentKeepsOrdinaryNames(t *testing.T) {
	cases := map[string]string{
		"Sony ILCE-7M4":  "Sony ILCE-7M4",
		"DSC01234.ARW":   "DSC01234.ARW",
		"photo..jpg":     "photo..jpg",
		"..leading":      "..leading",
		"trailing..":     "trailing..",
		"a.b.c":          "a.b.c",
		"":               "",
		"with/slash":     "with_slash",
		`with\backslash`: `with_backslash`,
	}
	for in, want := range cases {
		if got := sanitizeSegment(in); got != want {
			t.Errorf("sanitizeSegment(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestSanitizeSegmentRejectsWindowsTrimmedSegments pins the trailing-byte
// variant of the relative-segment rule.
//
// Win32 strips trailing dots and trailing spaces from a path segment before
// it resolves it, so a camera model of ".. " is ".." to the filesystem -- and
// filepath.IsLocal, which compares a segment to ".." exactly, lets it
// through. A segment that is nothing but dots and spaces must be replaced
// here, where it can still be.
func TestSanitizeSegmentRejectsWindowsTrimmedSegments(t *testing.T) {
	cases := map[string]string{
		".. ": "___",
		" ..": "___",
		". .": "___",
		"  ":  "__",
		" ":   "_",
	}
	for in, want := range cases {
		if got := sanitizeSegment(in); got != want {
			t.Errorf("sanitizeSegment(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCaptureTimeFromFilename(t *testing.T) {
	d := func(y int, mo time.Month, day, h, mi, s int) time.Time {
		return time.Date(y, mo, day, h, mi, s, 0, time.UTC)
	}
	tests := []struct {
		name string
		want time.Time
		ok   bool
	}{
		{"IMG-20260817-WA0002.jpg", d(2026, 8, 17, 12, 0, 0), true},
		{"VID-20260817-WA0001.mp4", d(2026, 8, 17, 12, 0, 0), true},
		{"Screenshot_20260817-143005.png", d(2026, 8, 17, 14, 30, 5), true},
		{"Screenshot_2026-08-17-14-30-05-123_app.jpg", d(2026, 8, 17, 14, 30, 5), true},
		{"PXL_20260817_143005123.jpg", d(2026, 8, 17, 14, 30, 5), true},
		{"PXL_20260817_143005123.MP.jpg", d(2026, 8, 17, 14, 30, 5), true},
		{"IMG_20260817_143005.jpg", d(2026, 8, 17, 14, 30, 5), true},
		{"IMG_20260817_143005_1.jpg", d(2026, 8, 17, 14, 30, 5), true},
		{"sub/dir/IMG-20260817-WA0002.jpg", d(2026, 8, 17, 12, 0, 0), true},
		// Near misses.
		{"IMG-20261317-WA0002.jpg", time.Time{}, false},   // month 13
		{"IMG-20260230-WA0002.jpg", time.Time{}, false},   // Feb 30
		{"IMG-20260817-WB0002.jpg", time.Time{}, false},   // not WhatsApp
		{"IMG-20260817-WA02.jpg", time.Time{}, false},     // short counter
		{"IMG-202608170-WA0002.jpg", time.Time{}, false},  // extra digit
		{"IMG_20260817_250505.jpg", time.Time{}, false},   // hour 25
		{"IMG_20260817_1430051.jpg", time.Time{}, false},  // extra digit
		{"IMG_20260817.jpg", time.Time{}, false},          // no time
		{"PXL_20260817_143005.jpg", time.Time{}, false},   // no millis
		{"Screenshot_20260817.png", time.Time{}, false},   // no time
		{"Screenshot_2026-08-17.png", time.Time{}, false}, // no time
		{"MyIMG_20260817_143005.jpg", time.Time{}, false}, // not anchored
		{"IMG_18000101_000000.jpg", time.Time{}, false},   // implausible year
		{"DSC_0001.jpg", time.Time{}, false},
		{"", time.Time{}, false},
	}
	for _, tc := range tests {
		got, ok := CaptureTimeFromFilename(tc.name)
		if ok != tc.ok || !got.Equal(tc.want) {
			t.Errorf("CaptureTimeFromFilename(%q) = %v, %v; want %v, %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

func TestPixelRawBurstStem(t *testing.T) {
	const want = "pxl_20260824_170617340"
	for _, name := range []string{
		"PXL_20260824_170617340.RAW-01.COVER.jpg",
		"PXL_20260824_170617340.RAW-01.MP.COVER.jpg",
		"PXL_20260824_170617340.RAW-01.jpg",
		"PXL_20260824_170617340.RAW-02.ORIGINAL.dng",
		"pxl_20260824_170617340.raw-01.mp.jpg",
	} {
		stem, kind := Analyze(name)
		if stem != want || kind != SuffixNone {
			t.Errorf("Analyze(%q) = %q, %v; want %q, SuffixNone", name, stem, kind, want)
		}
		if !IsPixelRawBurst(name) {
			t.Errorf("IsPixelRawBurst(%q) = false", name)
		}
	}
	for name, want := range map[string]struct {
		stem string
		kind SuffixKind
	}{
		"holiday.raw-01.jpg": {"holiday.raw", SuffixIndex},
		"DSC-0001.JPG":       {"dsc-0001", SuffixNone},
		"photo-2.jpg":        {"photo", SuffixIndex},
		"PXL_1.RAW-01x.jpg":  {"pxl_1.raw-01x", SuffixNone},
	} {
		stem, kind := Analyze(name)
		if stem != want.stem || kind != want.kind {
			t.Errorf("Analyze(%q) = %q, %v; want %q, %v", name, stem, kind, want.stem, want.kind)
		}
		if IsPixelRawBurst(name) {
			t.Errorf("IsPixelRawBurst(%q) = true", name)
		}
	}
}

func TestStemEditorSuffixes(t *testing.T) {
	cases := map[string]string{
		"X_0008_D_PANORAMA.tiff": "x_0008_d",
		"IMG_1_panorama.tif":     "img_1",
		"IMG_1_pano.tif":         "img_1",
		"IMG_1-Pano.dng":         "img_1",
		"IMG_1_upscale.jpg":      "img_1",
		"IMG_1_Upscaled.jpg":     "img_1",
		"IMG_1-HDR.dng":          "img_1",
		"IMG_1_hdr.jpg":          "img_1",
		"IMG_1-HDR-Pano.dng":     "img_1",
		"IMG_1-Enhanced.dng":     "img_1",
		"IMG_1-Enhanced-NR.dng":  "img_1",
		"IMG_1-Enhanced-SR.dng":  "img_1",
		"IMG_1-Enhanced-RD.dng":  "img_1",
		"IMG_1-Edit.tif":         "img_1",
		// A marker must be preceded by other characters, and be the whole suffix.
		"DSC-0001.jpg":          "dsc-0001",
		"Photo 2026.jpg":        "photo 2026",
		"pano.jpg":              "pano",
		"hdr.jpg":               "hdr",
		"IMG_1_panoramic.jpg":   "img_1_panoramic",
		"IMG_1_upscaler.jpg":    "img_1_upscaler",
		"IMG_1-Enhanced-XX.jpg": "img_1-enhanced-xx",
	}
	for name, want := range cases {
		if got := Stem(name); got != want {
			t.Errorf("Stem(%q) = %q, want %q", name, got, want)
		}
	}
	for _, name := range []string{"X_pano.jpg", "X-HDR-Pano.dng", "X-Enhanced-NR.dng", "X_upscale.jpg"} {
		if got := Kind(name); got != SuffixRole {
			t.Errorf("Kind(%q) = %v, want SuffixRole", name, got)
		}
	}
	for _, name := range []string{"pano.jpg", "hdr.jpg", "DSC-0001.jpg"} {
		if got := Kind(name); got != SuffixNone {
			t.Errorf("Kind(%q) = %v, want SuffixNone", name, got)
		}
	}
}

// TestStemContractFixture runs every case of the fixture branchdam-agent's
// port of Stem is tested against.
func TestStemContractFixture(t *testing.T) {
	raw, err := os.ReadFile("../../docs/contract/fixtures/filename_stems.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		FileName string `json:"fileName"`
		Stem     string `json:"stem"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("fixture has no cases")
	}
	for _, c := range cases {
		if got := Stem(c.FileName); got != c.Stem {
			t.Errorf("Stem(%q) = %q, fixture says %q", c.FileName, got, c.Stem)
		}
	}
}
