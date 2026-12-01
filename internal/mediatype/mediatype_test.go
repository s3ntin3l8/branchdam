package mediatype

import (
	"slices"
	"strings"
	"testing"
)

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
		{"raw", IsRaw, []string{"arw", "cr2", "cr3", "nef", "dng", "raf", "rw2", "orf", "pef", "srw"}},
		{"camera raw video", IsCameraRawVideo, []string{"braw", "r3d", "crm", "ari", "mxf"}},
		{"sidecar", IsSidecar, []string{"xmp", "srt"}},
	}

	extensions := map[string]bool{}
	for _, group := range []map[string]bool{videoExts, imageExts, rawExts, cameraRawVideoExts, sidecarExts} {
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
