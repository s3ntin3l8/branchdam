package probe

import (
	"bytes"
	"image"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestScaledVideoFrameArgs(t *testing.T) {
	args := videoPosterArgs("/in.mp4", "1", scaledFilters([]string{"lut3d=file=/a.cube"}, 448)...)
	i := slices.Index(args, "-vf")
	if i < 0 {
		t.Fatalf("no -vf: %v", args)
	}
	if vf := args[i+1]; !strings.HasPrefix(vf, "lut3d=file=/a.cube,scale=") || !strings.Contains(vf, "gt(max(iw,ih),448)") {
		t.Errorf("-vf = %q, want the display transform first, then a 448 scale", vf)
	}
	if args := videoPosterArgs("/in.mp4", "1", scaledFilters(nil, 0)...); slices.Contains(args, "-vf") {
		t.Errorf("unsized extraction has a filter: %v", args)
	}
}

// The filter is only as good as ffmpeg's reading of it, so run it.
func TestExtractScaledVideoFrame(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	p := New()
	for _, tc := range []struct {
		source       string
		wantW, wantH int
		maxEdge      int
	}{
		{"1920x1080", 448, 252, 448},
		{"1080x1920", 252, 448, 448},
		{"320x240", 320, 240, 448},
		{"640x480", 640, 480, 0},
		{"321x241", 321, 241, 448},
		{"241x321", 241, 321, 448},
		{"320x240", 2, 2, 1},
		{"320x180", 2, 2, 1},
	} {
		path := filepath.Join(t.TempDir(), "clip.mkv")
		if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=s="+tc.source+":d=1,format=yuv444p", "-pix_fmt", "yuv444p", "-c:v", "ffv1", path).CombinedOutput(); err != nil {
			t.Skipf("ffmpeg cannot make a test clip: %v: %s", err, out)
		}
		data, err := p.ExtractScaledVideoFrame(t.Context(), path, 0, tc.maxEdge)
		if err != nil {
			t.Fatal(err)
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s: %v", tc.source, err)
		}
		if cfg.Width != tc.wantW || cfg.Height != tc.wantH {
			t.Errorf("%s bounded to %d = %dx%d, want %dx%d", tc.source, tc.maxEdge, cfg.Width, cfg.Height, tc.wantW, tc.wantH)
		}
	}
}
