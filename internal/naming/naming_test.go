package naming

import (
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

// TestRenderPathRejectsRelativeSegments: a rendered path must never
// contain a ".." segment. The camera model comes from EXIF metadata,
// which the file's author controls, and the naming template is
// operator-configurable -- so "{camera_model}/{original_name}" with a
// camera model of ".." would render "../IMG.jpg" and walk out of the
// directory the template meant to name.
func TestRenderPathRejectsRelativeSegments(t *testing.T) {
	capturedAt := time.Date(2026, time.August, 29, 14, 30, 0, 0, time.UTC)
	tpl := "{camera_model}/{original_name}"

	for _, model := range []string{"..", ".", "...", "../..", ".. ", " ..", ". ."} {
		got := RenderPath(tpl, TemplateVars{
			CapturedAt:   capturedAt,
			CameraModel:  model,
			OriginalName: "IMG_001.JPG",
		})
		for _, seg := range strings.Split(got, "/") {
			if seg == "." || seg == ".." {
				t.Errorf("RenderPath with camera model %q = %q, which contains the relative segment %q",
					model, got, seg)
			}
		}
	}
}

func TestRenderPathRejectsHostileMake(t *testing.T) {
	capturedAt := time.Date(2026, time.August, 29, 14, 30, 0, 0, time.UTC)
	tpl := "{camera_make}/{original_name}"

	for _, make := range []string{"..", ".", "...", "../..", ".. ", " ..", ". .", "DJI/Neo", `DJI\Neo`} {
		got := RenderPath(tpl, TemplateVars{
			CapturedAt:   capturedAt,
			CameraMake:   make,
			OriginalName: "IMG_001.JPG",
		})
		segs := strings.Split(got, "/")
		if len(segs) != 2 {
			t.Errorf("RenderPath with camera make %q = %q, expected 2 path segments", make, got)
		}
		for _, seg := range segs {
			if seg == "." || seg == ".." {
				t.Errorf("RenderPath with camera make %q = %q, which contains the relative segment %q",
					make, got, seg)
			}
		}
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
