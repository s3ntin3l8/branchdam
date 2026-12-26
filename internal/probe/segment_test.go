package probe

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// The source is only ever ffmpeg's -i value, and the display transform comes
// before the scale.
func TestSegmentArgs(t *testing.T) {
	for _, path := range adversarialPaths {
		args := segmentArgs(path, "/cache/out.mp4", 1500, 2000, SegmentPreview, []string{"lut3d=file=x"})
		i := slices.Index(args, "-i")
		if i < 0 || args[i+1] != path || slices.Index(args, "-ss") > i {
			t.Errorf("path %q is not the -i value after -ss in %v", path, args)
		}
		if vf := args[slices.Index(args, "-vf")+1]; !strings.HasPrefix(vf, "lut3d=file=x,scale=") {
			t.Errorf("-vf = %q", vf)
		}
		if args[len(args)-1] != "/cache/out.mp4" {
			t.Errorf("output is not last in %v", args)
		}
	}
}

func TestClampSegment(t *testing.T) {
	ptr := func(f float64) *float64 { return &f }
	info := &FFProbeResult{DurationSeconds: ptr(12), VideoDurationSeconds: ptr(10), FPS: ptr(25)}
	for _, tc := range []struct{ from, to, start, dur int64 }{
		{0, 5000, 0, 5000},
		{4000, 60000, 4000, 6000},
		{9999, 11000, 9959, 41},
	} {
		start, dur, err := clampSegment(info, tc.from, tc.to)
		if err != nil || start != tc.start || dur != tc.dur {
			t.Errorf("clampSegment(%d, %d) = %d, %d, %v; want %d, %d", tc.from, tc.to, start, dur, err, tc.start, tc.dur)
		}
	}
	if _, _, err := clampSegment(info, 10000, 11000); !errors.Is(err, ErrSegmentRange) {
		t.Errorf("a range past the picture: err = %v, want ErrSegmentRange", err)
	}
	if _, _, err := clampSegment(&FFProbeResult{}, 0, 1000); err == nil || errors.Is(err, ErrSegmentRange) {
		t.Errorf("unknown duration: err = %v", err)
	}
}
