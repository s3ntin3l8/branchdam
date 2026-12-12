package mediatype

import (
	"slices"
	"strings"
	"testing"
)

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
