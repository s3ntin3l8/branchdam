package mediatype

import (
	"slices"
	"strings"
	"testing"
)

func TestClassify(t *testing.T) {
	for _, tc := range []struct {
		folder, name, want string
	}{
		{"DJI_001", "DJI_0001.JPG", "photo"},
		{"DJI_001", "DJI_0001.DNG", "photo"},
		{"DJI_001", "DJI_0001.MP4", "video"},
		{"DJI_001", "DJI_0001.AAC", "audio"},
		{"DJI_001", "DJI_0001.SRT", "other"},
		{"001_0189", "TIMELAPSE_0001.JPG", "timelapse"},
		{"timelapse_DJI-Pocket-3_001_0189", "TIMELAPSE_0001.JPG", "timelapse"},
		{"timelapse_DJI-Pocket-3_001_0189", "timelapse_0001_1.JPG", "timelapse"},
		{"001_0023", "PANO_0003.DNG", "panorama"},
		{"panorama_DJI_001_0023", "PANO_0003.DNG", "panorama"},
		{"DJI_001", "TIMELAPSE_0001.JPG", "photo"},
		{"001_0189", "TIMELAPSE_0001.MP4", "video"},
		{"panorama_DJI_001_0189", "TIMELAPSE_0001.JPG", "photo"},
		{"2026/08/timelapse/PP-101_001_0275", "TIMELAPSE_0001.DNG", "timelapse"},
		{"2026/08/panorama/PP-101_001_0295", "PANO_0001.DNG", "panorama"},
		{"2026/08/panorama/PP-101_001_0275", "TIMELAPSE_0001.DNG", "photo"},
		{"PP-101_001_0275", "TIMELAPSE_0001.DNG", "photo"},
	} {
		if got := Classify(tc.folder, tc.name); got != tc.want {
			t.Errorf("Classify(%q, %q) = %q, want %q", tc.folder, tc.name, got, tc.want)
		}
	}
}

// TestTranscribableExtensions pins the set the transcription candidate query
// receives: every video extension (camera-original included) plus standalone
// audio, sorted and without duplicates.
func TestTranscribableExtensions(t *testing.T) {
	got := TranscribableExtensions()
	want := map[string]bool{}
	for _, group := range []map[string]bool{videoExts, cameraRawVideoExts, audioExts} {
		for ext := range group {
			want[ext] = true
		}
	}
	if len(got) != len(want) {
		t.Fatalf("TranscribableExtensions returned %d entries, want %d", len(got), len(want))
	}
	for i, ext := range got {
		if !want[ext] {
			t.Errorf("unexpected extension %q", ext)
		}
		if i > 0 && got[i-1] >= ext {
			t.Errorf("extensions are not strictly sorted: %q before %q", got[i-1], ext)
		}
	}
}

// TestOcrExtensions pins the set the OCR candidate query receives: every
// video extension (camera-original included) plus still images and RAW,
// sorted and without duplicates. Audio and sidecars carry no picture.
func TestOcrExtensions(t *testing.T) {
	got := OcrExtensions()
	want := map[string]bool{}
	for _, group := range []map[string]bool{videoExts, cameraRawVideoExts, imageExts, rawExts} {
		for ext := range group {
			want[ext] = true
		}
	}
	if len(got) != len(want) {
		t.Fatalf("OcrExtensions returned %d entries, want %d", len(got), len(want))
	}
	for i, ext := range got {
		if !want[ext] {
			t.Errorf("unexpected extension %q", ext)
		}
		if i > 0 && got[i-1] >= ext {
			t.Errorf("extensions are not strictly sorted: %q before %q", got[i-1], ext)
		}
	}
	for _, ext := range []string{"mp3", "wav", "xmp", "srt"} {
		if slices.Contains(got, ext) {
			t.Errorf("OcrExtensions includes non-picture extension %q", ext)
		}
	}
}

// TestLocatableExtensions pins the set the location-suggestion candidate
// queries receive: every photo and video extension (IsImage / IsVideo),
// sorted and without duplicates, excluding sidecars, audio and project files.
func TestLocatableExtensions(t *testing.T) {
	got := LocatableExtensions()
	want := map[string]bool{}
	for _, group := range []map[string]bool{videoExts, cameraRawVideoExts, imageExts, rawExts} {
		for ext := range group {
			want[ext] = true
		}
	}
	if len(got) != len(want) {
		t.Fatalf("LocatableExtensions returned %d entries, want %d", len(got), len(want))
	}
	for i, ext := range got {
		if !want[ext] {
			t.Errorf("unexpected extension %q", ext)
		}
		if !IsImage(ext) && !IsVideo(ext) {
			t.Errorf("LocatableExtensions entry %q is neither image nor video", ext)
		}
		if i > 0 && got[i-1] >= ext {
			t.Errorf("extensions are not strictly sorted: %q before %q", got[i-1], ext)
		}
	}
	for _, ext := range []string{"mp3", "wav", "xmp", "srt", "drp", "fcpxml", "edl", "prproj"} {
		if slices.Contains(got, ext) {
			t.Errorf("LocatableExtensions includes non-photo/video extension %q", ext)
		}
	}
}

func TestExtensionSets(t *testing.T) {
	sets := []struct {
		name    string
		matches func(string) bool
		want    []string
	}{
		{
			"video", IsVideo,
			[]string{"mp4", "mov", "m4v", "mkv", "avi", "webm", "wmv", "mts", "m2ts", "ts",
				"3gp", "flv", "mpg", "mpeg", "lrf", "braw", "r3d", "crm", "ari", "mxf"},
		},
		{
			"image", IsImage,
			[]string{"jpg", "jpeg", "png", "gif", "webp", "tif", "tiff", "bmp", "heic", "heif",
				"arw", "cr2", "cr3", "nef", "dng", "raf", "rw2", "orf", "pef", "srw"},
		},
		{"audio", IsAudio,
			[]string{"mp3", "wav", "flac", "m4a", "aac", "ogg", "oga", "opus", "wma", "aif", "aiff", "alac"}},
		{"raw", IsRaw, []string{"arw", "cr2", "cr3", "nef", "dng", "raf", "rw2", "orf", "pef", "srw"}},
		{"camera raw video", IsCameraRawVideo, []string{"braw", "r3d", "crm", "ari", "mxf"}},
		{"sidecar", IsSidecar, []string{"xmp", "srt"}},
	}

	extensions := map[string]bool{}
	for _, group := range []map[string]bool{videoExts, imageExts, rawExts, cameraRawVideoExts, sidecarExts, audioExts} {
		for ext := range group {
			extensions[ext] = true
		}
	}
	for _, set := range sets {
		for _, ext := range set.want {
			extensions[ext] = true
		}
	}
	for _, ext := range []string{"", ".", "mp3", "txt", "dam.json"} {
		extensions[ext] = true
	}

	for _, set := range sets {
		t.Run(set.name, func(t *testing.T) {
			for ext := range extensions {
				want := slices.Contains(set.want, ext)
				for _, input := range []string{ext, "." + ext, strings.ToUpper(ext), "." + strings.ToUpper(ext)} {
					if got := set.matches(input); got != want {
						t.Errorf("membership for %q = %v, want %v", input, got, want)
					}
				}
			}
		})
	}
}

func TestKind(t *testing.T) {
	cases := []struct {
		ext  string
		want string
	}{
		{"jpg", "photo"},
		{".JPEG", "photo"},
		{"ARW", "raw"},
		{".dng", "raw"},
		{"mp4", "video"},
		{"braw", "video"},
		{"lrf", "proxy"},
		{".LRF", "proxy"},
		{"mp3", "audio"},
		{"wav", "audio"},
		{"xmp", "sidecar"},
		{"SRT", "sidecar"},
		{"drp", "project"},
		{".PRPROJ", "project"},
		{"fcpxml", "project"},
		{"edl", "project"},
		{"dam.json", "project"},
		{"txt", "other"},
		{"", "other"},
	}
	for _, tc := range cases {
		if got := Kind(tc.ext); got != tc.want {
			t.Errorf("Kind(%q) = %q, want %q", tc.ext, got, tc.want)
		}
	}
}

func TestIsHousekeepingFile(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		// Camera preview files
		{"DJI_20260829120000_0001_D.THM", true},
		{"DJI_20260829120000_0001_D.thm", true},
		{"PANO_0001.Thm", true},
		{"DJI_20260829120000_0001_D.SCR", true},
		{"DJI_20260829120000_0001_D.scr", true},
		{"PANO_0001.Scr", true},
		// Camera gallery index databases
		{"PP-101.db", true},
		{"pp-101.DB", true},
		{"AC203.db", true},
		{"OA-1024.db", true},
		{"ABCD12.db", true},
		// OS housekeeping files
		{"Thumbs.db", true},
		{"thumbs.db", true},
		{"THUMBS.DB", true},
		{"desktop.ini", true},
		{"Desktop.INI", true},
		// Path inputs use basename
		{"DCIM/DJI_001/PP-101.db", true},
		{`DCIM\DJI_001\DJI_0001_D.SCR`, true},
		// Non-housekeeping .db and .ini files must not match
		{"branchdam.db", false},
		{"library.db", false},
		{"my-notes.db", false},
		{"a12.db", false},
		{"ABCDE-101.db", false},
		{"PP-1.db", false},
		{"PP-12345.db", false},
		{"PP-101.db.bak", false},
		{"config.ini", false},
		// Real media and sidecars
		{"DJI_0001_D.MP4", false},
		{"DJI_0001_D.LRF", false},
		{"DJI_0001_D.SRT", false},
		{"DJI_0001_D.DNG", false},
		{"DJI_0001_D.JPG", false},
		{"DJI_0001_D.XMP", false},
		{"DJI_0001_D.AAC", false},
		{"", false},
		{".", false},
	}
	for _, tc := range cases {
		if got := IsHousekeepingFile(tc.name); got != tc.want {
			t.Errorf("IsHousekeepingFile(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestIsHousekeepingFileExcludesMediaAndSidecars(t *testing.T) {
	var all []string
	all = append(all, PhotoExtensions()...)
	all = append(all, VideoExtensions()...)
	all = append(all, AudioExtensions()...)
	all = append(all, "srt", "lrf", "xmp", "aac")

	for _, ext := range all {
		for _, name := range []string{"sample." + ext, "SAMPLE." + strings.ToUpper(ext)} {
			if IsHousekeepingFile(name) {
				t.Errorf("IsHousekeepingFile(%q) = true, must be false for media/sidecar extension %q", name, ext)
			}
		}
	}
}
