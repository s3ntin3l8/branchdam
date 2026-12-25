package probe

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// tagAssignmentRe matches exiftool's -TAG=VALUE write syntax, e.g.
// "-EXIF:Make=SONY" or "-overwrite_original" style bare write flags.
var tagAssignmentRe = regexp.MustCompile(`^-[A-Za-z0-9:_-]+#?=`)

// adversarialPaths includes paths crafted to look like exiftool flags, to
// prove "--" actually stops them from being parsed as such rather than
// relying on exiftool happening to reject them.
var adversarialPaths = []string{
	"/normal/path/DSC001.ARW",
	"-overwrite_original",
	"-TAG=value.jpg",
	"-EXIF:Make=HACKED",
	"--exec=rm -rf /",
	"-j",
	"-a",
	"",
}

// TestExiftoolArgsNeverWrite is the load-bearing test for the storage.Guard
// invariant this package must uphold on its own: exiftool defaults to
// writing files in place, so the constructed argv must never contain a
// write flag or a tag assignment, for ANY path input -- including a path
// that is itself crafted to look like a flag. The "--" separator is what
// makes that safe; this test proves it holds across the whole allowlist.
func TestExiftoolArgsNeverWrite(t *testing.T) {
	for _, tc := range []struct {
		name  string
		build func(string) []string
	}{
		{"exiftoolArgs", exiftoolArgs},
		{"djiExiftoolArgs", djiExiftoolArgs},
	} {
		for _, path := range adversarialPaths {
			args := exiftoolReadArgs(tc.build(path))

			// Only the portion BEFORE "--" matters for this check: anything
			// after it (including a path deliberately crafted to look like a
			// flag, e.g. "-overwrite_original" as a *filename*) is safe by
			// construction -- exiftool treats it as a literal positional
			// argument, never as a flag. Flagging matches in that region would
			// fail on the very adversarial inputs this test exists to prove
			// are handled safely.
			sawSeparator := false
			for i, a := range args {
				if a == "--" {
					sawSeparator = true
					continue
				}
				if sawSeparator {
					continue
				}
				if a == "-overwrite_original" {
					t.Errorf("%s(%q) contains -overwrite_original before --: %v", tc.name, path, args)
				}
				if a == "-api" && (i+1 == len(args) || args[i+1] != "LargeFileSupport=1") {
					t.Errorf("%s(%q) contains an unexpected API option: %v", tc.name, path, args)
				}
				if tagAssignmentRe.MatchString(a) {
					t.Errorf("%s(%q) contains a tag assignment before --: %v", tc.name, path, args)
				}
			}
			if !sawSeparator {
				t.Errorf("%s(%q) has no -- separator: %v", tc.name, path, args)
			}
			// The path itself must be the last argument, after --, so it can
			// never be merged with or mistaken for a preceding flag.
			if args[len(args)-1] != path {
				t.Errorf("%s(%q) does not end with the path: %v", tc.name, path, args)
			}
		}
	}
}

func TestExiftoolLargeFileSupportReadArgs(t *testing.T) {
	exiftool := requireTool(t, "exiftool")
	path := makeFixtureJPEG(t, t.TempDir())
	// Force Exif to issue a separate sidecar read.
	if err := os.WriteFile(stemSidecarPath(path), []byte("<x:xmpmeta xmlns:x=\"adobe:ns:meta/\"/>"), 0o600); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	wrapper := filepath.Join(dir, "exiftool")
	logPath := filepath.Join(dir, "args.log")
	t.Setenv("REAL_EXIFTOOL", exiftool)
	t.Setenv("EXIFTOOL_ARG_LOG", logPath)
	script := `#!/bin/sh
if [ "$1" = "-stay_open" ]; then
    while IFS= read -r arg; do
        printf '%s\n' "$arg" >> "$EXIFTOOL_ARG_LOG"
        printf '%s\n' "$arg"
        [ "$arg" != "False" ] || break
    done | "$REAL_EXIFTOOL" "$@"
else
    printf '%s\n' "$@" >> "$EXIFTOOL_ARG_LOG"
    exec "$REAL_EXIFTOOL" "$@"
fi
`
	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	for _, mode := range []struct {
		name string
		pool int
	}{{"one-shot", 0}, {"stay-open", 1}} {
		t.Run(mode.name, func(t *testing.T) {
			p := pooledProber(t, mode.pool)
			ctx := exiftoolTestContext(t)
			reads := []struct {
				name string
				run  func() error
				want int
			}{
				{"metadata and sidecar", func() error { _, err := p.Exif(ctx, path); return err }, 2},
				{"orientation", func() error { _, err := p.ExifOrientation(ctx, path); return err }, 1},
				{"preview fallbacks", func() error { _, err := p.ExtractPreviewJPEG(ctx, path); return err }, 3},
			}
			for _, read := range reads {
				if err := os.WriteFile(logPath, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := read.run(); err != nil {
					t.Fatalf("%s: %v", read.name, err)
				}
				log, err := os.ReadFile(logPath)
				if err != nil {
					t.Fatal(err)
				}
				if got := strings.Count(string(log), "-api\nLargeFileSupport=1\n"); got != read.want {
					t.Errorf("%s: got %d LargeFileSupport options, want %d in %q", read.name, got, read.want, log)
				}
			}
		})
	}
}

func TestExiftoolWriteArgsAllowlist(t *testing.T) {
	t.Parallel()
	// Only allowlisted tags may be emitted.
	allowlistOK := map[string]string{
		"EXIF:Make":                       "SONY",
		"EXIF:Model":                      "ILCE-7M4",
		"EXIF:LensModel":                  "FE 24-70mm F2.8 GM",
		"EXIF:SerialNumber":               "1234567",
		"EXIF:DateTimeOriginal":           "2026:07:15 14:30:00",
		"EXIF:OffsetTimeOriginal":         "+02:00",
		"Composite:GPSLatitude":           "-33.9151",
		"Composite:GPSLongitude":          "18.4115",
		"XMP-dc:Identifier":               "uuid-abc",
		"XMP-xmpMM:DerivedFromDocumentID": "uuid-parent",
		// The resolved place of the asset (#673).
		"XMP-iptcExt:LocationShownCity": "Berlin",
		"XMP-photoshop:City":            "Berlin",
		"XMP-photoshop:State":           "Berlin",
		"XMP-photoshop:Country":         "Germany",
		"XMP-iptcCore:CountryCode":      "DE",
		"EXIF:Orientation#":             "6",
	}
	args, err := exiftoolWriteArgs(allowlistOK, "/path/shot.jpg")
	if err != nil {
		t.Fatalf("exiftoolWriteArgs(allowlisted): %v", err)
	}
	sawOverwrite := false
	sawSep := false
	sawLargeFile := false
	for i, a := range args {
		if a == "-overwrite_original" {
			sawOverwrite = true
			continue
		}
		if a == "-api" && !sawSep && i+1 < len(args) && args[i+1] == "LargeFileSupport=1" {
			sawLargeFile = true
			continue
		}
		if a == "LargeFileSupport=1" && i > 0 && args[i-1] == "-api" && !sawSep {
			continue
		}
		if a == "--" {
			sawSep = true
			continue
		}
		if sawSep {
			continue // the path (and anything after --) is a literal positional arg
		}
		if !tagAssignmentRe.MatchString(a) {
			t.Errorf("write argv contains unexpected argument %q", a)
			continue
		}
		tag := a[1:indexOf(a, '=')]
		if !exiftoolWriteAllowlist[tag] {
			t.Errorf("write argv contains non-allowlisted tag %q", tag)
		}
	}
	if !sawOverwrite {
		t.Error("write argv missing -overwrite_original")
	}
	if !sawLargeFile {
		t.Error("write argv missing -api LargeFileSupport=1 before the -- separator")
	}
	if !sawSep {
		t.Error("write argv missing -- separator")
	}
	if args[len(args)-1] != "/path/shot.jpg" {
		t.Errorf("write argv does not end with the path: %v", args)
	}

	// A disallowed tag is a hard error, not a silent drop.
	if _, err := exiftoolWriteArgs(map[string]string{"EXIF:MakerNotes": "hack"}, "/x.jpg"); !errors.Is(err, ErrTagNotAllowed) {
		t.Errorf("disallowed tag error = %v, want ErrTagNotAllowed", err)
	}
}

func indexOf(s string, r rune) int {
	for i, c := range s {
		if c == r {
			return i
		}
	}
	return -1
}

// TestSidecarCandidates is deliberately case-preserving: on a
// case-sensitive filesystem, a sidecar an editor actually wrote alongside
// "DSC01234.ARW" is named "DSC01234.xmp" (or "DSC01234.ARW.xmp"), never the
// lowercased "dsc01234.xmp" internal/naming.Stem would produce (naming.Stem
// exists for graph-identity comparisons, not on-disk lookups -- see
// stemSidecarPath's doc comment). The "<name>.<ext>.xmp" form comes first:
// it is the preferred one when both exist.
func TestSidecarCandidates(t *testing.T) {
	t.Parallel()
	cases := map[string][]string{
		"/media/DSC01234.ARW":        {"/media/DSC01234.ARW.xmp", "/media/DSC01234.xmp"},
		"/media/DSC01234.arw":        {"/media/DSC01234.arw.xmp", "/media/DSC01234.xmp"},
		"/media/trip/IMG_0001.CR2":   {"/media/trip/IMG_0001.CR2.xmp", "/media/trip/IMG_0001.xmp"},
		"/media/no_extension_at_all": {"/media/no_extension_at_all.xmp"},
	}
	for path, want := range cases {
		if got := sidecarCandidates(path); !slices.Equal(got, want) {
			t.Errorf("sidecarCandidates(%q) = %q, want %q", path, got, want)
		}
	}
}

// TestSidecarPathPrefersFullName proves the on-disk resolution: either
// naming form alone is found, the "<name>.<ext>.xmp" form wins when both
// exist, and a symlink or directory at a candidate path is never returned.
func TestSidecarPathPrefersFullName(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	raw := filepath.Join(dir, "IMG_1.CR2")
	stem := filepath.Join(dir, "IMG_1.xmp")
	full := filepath.Join(dir, "IMG_1.CR2.xmp")
	write := func(p string) {
		t.Helper()
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(raw)

	if got := SidecarPath(raw); got != "" {
		t.Errorf("no sidecar: SidecarPath = %q, want \"\"", got)
	}
	write(stem)
	if got := SidecarPath(raw); got != stem {
		t.Errorf("stem form only: SidecarPath = %q, want %q", got, stem)
	}
	write(full)
	if got := SidecarPath(raw); got != full {
		t.Errorf("both forms: SidecarPath = %q, want %q (full-name form preferred)", got, full)
	}
	if err := os.Remove(stem); err != nil {
		t.Fatal(err)
	}
	if got := SidecarPath(raw); got != full {
		t.Errorf("full-name form only: SidecarPath = %q, want %q", got, full)
	}

	other := filepath.Join(dir, "OTHER.CR2")
	write(other)
	if err := os.Symlink(full, other+".xmp"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "OTHER.xmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := SidecarPath(other); got != "" {
		t.Errorf("symlink/dir candidates: SidecarPath = %q, want \"\"", got)
	}
}

// TestMergeSidecarRow proves the precedence match to exiftool's own
// -tagsFromFile default ("-all": every source tag overwrites the same-
// named destination tag), while sidecar bookkeeping about the sidecar file
// itself (File:*, ExifTool:*, SourceFile) never leaks into the RAW's row.
func TestMergeSidecarRow(t *testing.T) {
	t.Parallel()
	row := map[string]any{
		"EXIF:Make":              "SONY",
		"XMP:OriginalDocumentID": "raw-orig-id",
		"File:FileName":          "raw.arw",
		"File:FileSize":          float64(123),
	}
	sidecar := map[string]any{
		"SourceFile":               "raw.xmp",
		"File:FileName":            "raw.xmp",
		"ExifTool:ExifToolVersion": 12.76,
		"XMP:OriginalDocumentID":   "sidecar-orig-id",
		"XMP:Subject":              "sidecar-keyword",
	}

	mergeSidecarRow(row, sidecar)

	if row["XMP:OriginalDocumentID"] != "sidecar-orig-id" {
		t.Errorf("OriginalDocumentID = %v, want sidecar-orig-id (sidecar must win)", row["XMP:OriginalDocumentID"])
	}
	if row["XMP:Subject"] != "sidecar-keyword" {
		t.Errorf("XMP:Subject = %v, want sidecar-keyword (sidecar-only tag must be merged in)", row["XMP:Subject"])
	}
	if row["EXIF:Make"] != "SONY" {
		t.Errorf("EXIF:Make = %v, want SONY (RAW-only tag must survive the merge)", row["EXIF:Make"])
	}
	if row["File:FileName"] != "raw.arw" {
		t.Errorf("File:FileName = %v, want raw.arw (sidecar bookkeeping must not overwrite the RAW's own)", row["File:FileName"])
	}
	if _, ok := row["ExifTool:ExifToolVersion"]; ok {
		t.Error("ExifTool:ExifToolVersion leaked from sidecar bookkeeping into row")
	}
	if row["File:FileSize"] != float64(123) {
		t.Errorf("File:FileSize = %v, want 123 (RAW's own file bookkeeping must survive)", row["File:FileSize"])
	}
}

func TestSidecarCaptureTime(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		fileTime    string
		fileOffset  string
		sidecarTime string
		wantTime    string
		wantSource  string
		conflict    MetadataConflict
	}{
		{
			name: "same wall time with zone-less sidecar", fileTime: "2025:01:02 11:30:00", fileOffset: "+01:00",
			sidecarTime: "2025:01:02 11:30:00", wantTime: "2025-01-02T10:30:00Z", wantSource: CaptureSourceExifOffset,
		},
		{
			name: "different wall time with zone-less sidecar", fileTime: "2025:01:02 11:30:00", fileOffset: "+01:00",
			sidecarTime: "2025:01:02 11:45:00", wantTime: "2025-01-02T10:30:00Z", wantSource: CaptureSourceExifOffset,
			conflict: MetadataConflict{Embedded: "2025-01-02T11:30:00", Sidecar: "2025-01-02T11:45:00"},
		},
		{
			name: "same instant with different offsets", fileTime: "2025:01:02 11:30:00", fileOffset: "+01:00",
			sidecarTime: "2025:01:02 10:30:00Z", wantTime: "2025-01-02T10:30:00Z", wantSource: CaptureSourceXMP,
		},
		{
			name: "different instant with same wall time", fileTime: "2025:01:02 11:30:00", fileOffset: "+01:00",
			sidecarTime: "2025:01:02 11:30:00Z", wantTime: "2025-01-02T11:30:00Z", wantSource: CaptureSourceXMP,
			conflict: MetadataConflict{Embedded: "2025-01-02T10:30:00Z", Sidecar: "2025-01-02T11:30:00Z"},
		},
		{
			name: "same wall time with zone-less embedded time", fileTime: "2025:01:02 11:30:00",
			sidecarTime: "2025:01:02 11:30:00+01:00", wantTime: "2025-01-02T10:30:00Z", wantSource: CaptureSourceXMP,
		},
		{
			name: "different wall times without offsets", fileTime: "2025:01:02 11:30:00",
			sidecarTime: "2025:01:02 11:45:00", wantTime: "2025-01-02T11:45:00Z", wantSource: CaptureSourceExifLocal,
			conflict: MetadataConflict{Embedded: "2025-01-02T11:30:00", Sidecar: "2025-01-02T11:45:00"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			embedded := map[string]any{"EXIF:DateTimeOriginal": tc.fileTime, "EXIF:OffsetTimeOriginal": tc.fileOffset}
			sidecar := map[string]any{"XMP:DateTimeOriginal": tc.sidecarTime}
			got := exifResultWithSidecar(embedded, sidecar)
			if got.CapturedAt == nil || got.CapturedAt.UTC().Format(time.RFC3339) != tc.wantTime || got.CapturedAtSource != tc.wantSource {
				t.Errorf("capture time = %v (%s), want %s (%s)", got.CapturedAt, got.CapturedAtSource, tc.wantTime, tc.wantSource)
			}
			if conflict, ok := got.MetadataConflicts["captureTime"]; conflict != tc.conflict || ok != (tc.conflict != (MetadataConflict{})) {
				t.Errorf("capture time conflict = %+v (present: %t), want %+v", conflict, ok, tc.conflict)
			}
		})
	}
}

func TestMergeSidecarMetadataConflicts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		embedded  map[string]any
		sidecar   map[string]any
		conflicts map[string]MetadataConflict
	}{
		{
			name:      "different ratings",
			embedded:  map[string]any{"XMP:Rating": float64(5)},
			sidecar:   map[string]any{"XMP:Rating": float64(1)},
			conflicts: map[string]MetadataConflict{"rating": {Embedded: "5", Sidecar: "1"}},
		},
		{
			name:     "equal ratings and different unsupported tags",
			embedded: map[string]any{"EXIF:Rating": float64(5), "XMP:DocumentID": "raw"},
			sidecar:  map[string]any{"XMP:Rating": float64(5), "XMP:DocumentID": "sidecar", "XMP:Label": "Red"},
		},
		{
			name:     "same keyword set in a different order",
			embedded: map[string]any{"IPTC:Keywords": []any{"beach", "rocks"}},
			sidecar:  map[string]any{"XMP:Subject": []any{"rocks", "beach"}},
		},
		{
			name:     "independent flat and hierarchical keyword lists",
			embedded: map[string]any{"XMP:Subject": "approved"},
			sidecar:  map[string]any{"XMP:HierarchicalSubject": "Places|Coast"},
		},
		{
			name: "different tags for the same fields",
			embedded: map[string]any{
				"IPTC:ObjectName": "Original title", "EXIF:ImageDescription": "Original caption",
				"XMP:Label": "Red", "IPTC:Keywords": "Beach",
				"EXIF:DateTimeOriginal": "2025:01:02 11:30:00", "EXIF:OffsetTimeOriginal": "+01:00",
				"Composite:GPSLatitude": 40.1, "Composite:GPSLongitude": 3.2,
			},
			sidecar: map[string]any{
				"XMP:Title": "Edited title", "XMP:Description": "Edited caption",
				"XMP:Label": "Green", "XMP:Subject": "Cliffs",
				"XMP:DateTimeOriginal": "2025:01:02 10:00:00Z",
				"XMP:GPSLatitude":      41.1, "XMP:GPSLongitude": -3.2,
			},
			conflicts: map[string]MetadataConflict{
				"title":       {Embedded: "Original title", Sidecar: "Edited title"},
				"description": {Embedded: "Original caption", Sidecar: "Edited caption"},
				"label":       {Embedded: "Red", Sidecar: "Green"},
				"keywords":    {Embedded: `["Beach"]`, Sidecar: `["Cliffs"]`},
				"captureTime": {Embedded: "2025-01-02T10:30:00Z", Sidecar: "2025-01-02T10:00:00Z"},
				"gps":         {Embedded: "40.1, 3.2", Sidecar: "41.1, -3.2"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := mergeSidecarRow(tc.embedded, tc.sidecar)
			if !maps.Equal(got, tc.conflicts) {
				t.Errorf("merge conflicts = %v, want %v", got, tc.conflicts)
			}
			if rating, ok := tc.sidecar["XMP:Rating"]; ok && tc.embedded["XMP:Rating"] != rating {
				t.Errorf("merged XMP:Rating = %v, want sidecar rating %v", tc.embedded["XMP:Rating"], rating)
			}
			if _, conflict := got["keywords"]; conflict && tc.embedded["IPTC:Keywords"] != nil {
				t.Error("overridden embedded keywords survived the merge")
			}
			if tc.name == "independent flat and hierarchical keyword lists" && tc.embedded["XMP:Subject"] != "approved" {
				t.Error("embedded flat keywords were removed by a hierarchical list")
			}
		})
	}
}

func TestFFProbeArgsPathAfterSeparator(t *testing.T) {
	t.Parallel()
	for _, path := range adversarialPaths {
		args := ffprobeArgs(path)
		sawSeparator := false
		for _, a := range args {
			if a == "--" {
				sawSeparator = true
			}
		}
		if !sawSeparator {
			t.Errorf("ffprobeArgs(%q) has no -- separator: %v", path, args)
		}
		if args[len(args)-1] != path {
			t.Errorf("ffprobeArgs(%q) does not end with the path: %v", path, args)
		}
	}
}

func TestPreviewImageArgsNeverWrite(t *testing.T) {
	t.Parallel()
	for _, fn := range []func(string) []string{previewImageArgs, jpgFromRawArgs, thumbnailImageArgs} {
		for _, path := range adversarialPaths {
			args := fn(path)
			sawSeparator := false
			for _, a := range args {
				if a == "--" {
					sawSeparator = true
					continue
				}
				if sawSeparator {
					continue
				}
				if a == "-overwrite_original" {
					t.Errorf("args(%q) contains -overwrite_original before --: %v", path, args)
				}
				if tagAssignmentRe.MatchString(a) {
					t.Errorf("args(%q) contains tag assignment before --: %v", path, args)
				}
			}
			if !sawSeparator {
				t.Errorf("args(%q) has no -- separator: %v", path, args)
			}
			if args[len(args)-1] != path {
				t.Errorf("args(%q) does not end with path: %v", path, args)
			}
		}
	}
}

// TestVideoPosterArgsPathAfterInputFlag proves path always lands directly
// after "-i" -- ffmpeg consumes the argument immediately following a flag
// like -i positionally, as that flag's own required value, never re-parsing
// it as a flag itself, so this is the ffmpeg-side analogue of exiftool's "--"
// separator proof above: even an adversarial path can't be misread as an
// option.
func TestVideoPosterArgsPathAfterInputFlag(t *testing.T) {
	t.Parallel()
	for _, seek := range videoPosterSeekOffsets {
		for _, path := range adversarialPaths {
			args := videoPosterArgs(path, seek)

			idx := -1
			for i, a := range args {
				if a == "-i" {
					idx = i
					break
				}
			}
			if idx == -1 {
				t.Fatalf("videoPosterArgs(%q, %q) has no -i flag: %v", path, seek, args)
			}
			if idx+1 >= len(args) || args[idx+1] != path {
				t.Errorf("videoPosterArgs(%q, %q) does not place path immediately after -i: %v", path, seek, args)
			}
		}
	}
}

// TestVideoPosterArgsNeverInteractive proves the constructed argv can never
// block waiting on a TTY prompt or stdin: -y (auto-confirm any overwrite
// prompt, even though there is no output file to overwrite here) and
// -nostdin (never read from stdin) must always be present, since this
// argv's stdout is itself the JPEG payload -- there is no terminal attached
// to answer a prompt in the worker's actual runtime.
func TestVideoPosterArgsNeverInteractive(t *testing.T) {
	t.Parallel()
	for _, seek := range videoPosterSeekOffsets {
		args := videoPosterArgs("/some/video.mp4", seek)
		var sawY, sawNostdin bool
		for _, a := range args {
			switch a {
			case "-y":
				sawY = true
			case "-nostdin":
				sawNostdin = true
			}
		}
		if !sawY {
			t.Errorf("videoPosterArgs(seek=%q) missing -y: %v", seek, args)
		}
		if !sawNostdin {
			t.Errorf("videoPosterArgs(seek=%q) missing -nostdin: %v", seek, args)
		}
	}
}

// TestVideoPosterArgsOutputsToStdout proves the argv writes its single-frame
// JPEG to stdout (pipe:1) rather than a file on disk -- ExtractVideoPoster
// reads cmd.Stdout directly, so a change here that redirected output to a
// file would silently make every call return empty bytes.
func TestVideoPosterArgsOutputsToStdout(t *testing.T) {
	t.Parallel()
	args := videoPosterArgs("/some/video.mov", "1")
	if got := args[len(args)-1]; got != "pipe:1" {
		t.Errorf("videoPosterArgs last arg = %q, want pipe:1", got)
	}
}

// TestVideoPosterSeekOffsetsFallsBackToFirstFrame proves the seek schedule
// tries a non-zero offset (to skip a likely black/fade-in opening frame)
// before falling back to "0" -- the one offset guaranteed to exist in any
// video with at least one frame, however short.
func TestVideoPosterSeekOffsetsFallsBackToFirstFrame(t *testing.T) {
	t.Parallel()
	if len(videoPosterSeekOffsets) == 0 {
		t.Fatal("videoPosterSeekOffsets is empty, want at least one offset")
	}
	last := videoPosterSeekOffsets[len(videoPosterSeekOffsets)-1]
	if last != "0" {
		t.Errorf("last videoPosterSeekOffsets entry = %q, want \"0\" (guaranteed fallback)", last)
	}
}

func FuzzArgvConstructors(f *testing.F) {
	for _, path := range adversarialPaths {
		f.Add(path)
	}
	f.Fuzz(func(t *testing.T, path string) {
		for _, fn := range []func(string) []string{exiftoolArgs, ffprobeArgs, previewImageArgs, jpgFromRawArgs, thumbnailImageArgs} {
			args := fn(path)
			if len(args) == 0 {
				t.Errorf("empty args for path %q", path)
			}
			if args[len(args)-1] != path {
				t.Errorf("args for path %q does not end with path: %v", path, args)
			}
			sawSep := false
			for _, a := range args {
				if a == "--" {
					sawSep = true
					break
				}
			}
			if !sawSep {
				t.Errorf("args for path %q missing -- separator: %v", path, args)
			}
		}
	})
}
