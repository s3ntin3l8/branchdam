package probe

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestPreviewClipStart(t *testing.T) {
	for _, tc := range []struct{ duration, want float64 }{
		{0, 0}, {3, 0}, {6, 0}, {6.5, 0.5}, {100, 10},
	} {
		if got := previewClipStart(tc.duration); got != tc.want {
			t.Errorf("previewClipStart(%v) = %v, want %v", tc.duration, got, tc.want)
		}
	}
}

// The source is only ever ffmpeg's -i value, and the output carries no
// audio or metadata.
func TestPreviewClipArgs(t *testing.T) {
	for _, path := range adversarialPaths {
		args := previewClipArgs(path, "/cache/out.tmp", 1.5)
		if i := slices.Index(args, "-i"); i < 0 || args[i+1] != path {
			t.Errorf("path %q is not the -i value in %v", path, args)
		}
		if args[len(args)-1] != "/cache/out.tmp" || !slices.Contains(args, "-an") || !slices.Contains(args, "-map_metadata") {
			t.Errorf("unexpected argv %v", args)
		}
	}
}

func TestExtractPreviewClipWithoutFFmpeg(t *testing.T) {
	err := (&Prober{}).ExtractPreviewClip(context.Background(), "/a.mp4", "/b.mp4")
	if !errors.Is(err, ErrToolUnavailable) {
		t.Errorf("err = %v, want ErrToolUnavailable", err)
	}
}
