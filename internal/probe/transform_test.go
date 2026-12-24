package probe

import (
	"bytes"
	"context"
	"image"
	_ "image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

func TestDisplayTransform(t *testing.T) {
	t.Run("dlog_m with LUT returns lut3d prefix", func(t *testing.T) {
		got := DisplayTransform(ColorProfileDLogM, HDRNone, "/data/luts/dlog_m.cube")
		want := []string{"lut3d=file=/data/luts/dlog_m.cube"}
		if !slices.Equal(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})

	t.Run("dlog_m without LUT returns nil", func(t *testing.T) {
		if got := DisplayTransform(ColorProfileDLogM, HDRNone, ""); got != nil {
			t.Errorf("got %v, want nil", got)
		}
	})

	t.Run("dlog_m escapes colon and single quote in LUT path", func(t *testing.T) {
		got := DisplayTransform(ColorProfileDLogM, HDRNone, `/data/luts/a:b'c.cube`)
		if len(got) != 1 || !strings.HasPrefix(got[0], "lut3d=file=") {
			t.Fatalf("unexpected result: %v", got)
		}
		want := `lut3d=file=/data/luts/a\\:b\\\'c.cube`
		if got[0] != want {
			t.Errorf("got %q, want %q", got[0], want)
		}
	})

	t.Run("hlg and pq return tone-map chain", func(t *testing.T) {
		cases := []struct {
			name    string
			profile string
			hdr     string
		}{
			{"internal hlg", ColorProfileHLG, HDRNone},
			{"ffprobe hlg", ColorProfileNormal, HDRHLG},
			{"ffprobe pq", ColorProfileNormal, HDRPQ},
			{"unknown profile with pq", "", HDRPQ},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := DisplayTransform(tc.profile, tc.hdr, "/data/luts/dlog_m.cube")
				joined := strings.Join(got, ",")
				if !strings.Contains(joined, "tonemap=hable") || !strings.Contains(joined, "zscale=") {
					t.Errorf("got %q, want zscale+tonemap chain", joined)
				}
			})
		}
	})

	t.Run("normal returns nil", func(t *testing.T) {
		if got := DisplayTransform(ColorProfileNormal, HDRNone, "/data/luts/dlog_m.cube"); got != nil {
			t.Errorf("got %v, want nil", got)
		}
		if got := DisplayTransform("", "", "/data/luts/dlog_m.cube"); got != nil {
			t.Errorf("got %v, want nil", got)
		}
	})
}

func TestTransformArgsPlacement(t *testing.T) {
	posterArgs := videoPosterArgs("/in.mp4", "1", "lut3d=file=/a.cube")
	vfIdx := slices.Index(posterArgs, "-vf")
	if vfIdx < 0 || vfIdx+1 >= len(posterArgs) || posterArgs[vfIdx+1] != "lut3d=file=/a.cube" {
		t.Errorf("videoPosterArgs missing -vf prefix: %v", posterArgs)
	}

	clipArgs := previewClipArgs("/in.mp4", "/out.mp4", 0, "lut3d=file=/a.cube")
	vfIdx = slices.Index(clipArgs, "-vf")
	if vfIdx < 0 || vfIdx+1 >= len(clipArgs) {
		t.Fatalf("previewClipArgs missing -vf: %v", clipArgs)
	}
	if !strings.HasPrefix(clipArgs[vfIdx+1], "lut3d=file=/a.cube,scale=") {
		t.Errorf("previewClipArgs -vf = %q, want lut3d before scale", clipArgs[vfIdx+1])
	}
}

func TestDisplayTransformFFmpegRoundTrip(t *testing.T) {
	ffmpeg := requireTool(t, "ffmpeg")
	p := New()
	ctx, cancel := context.WithTimeout(context.Background(), testutil.Timeout(t, 30*time.Second))
	defer cancel()

	t.Run("HLG clip tone-mapped poster and preview clip", func(t *testing.T) {
		dir := t.TempDir()
		clipPath := filepath.Join(dir, "hlg.mp4")
		cmd := exec.CommandContext(ctx, ffmpeg,
			"-y", "-nostdin", "-v", "error",
			"-f", "lavfi", "-i", "color=c=red:s=64x64:d=0.3",
			"-vf", "setparams=color_primaries=bt2020:color_trc=arib-std-b67:colorspace=bt2020nc",
			"-pix_fmt", "yuv420p10le",
			"-color_primaries", "bt2020",
			"-color_trc", "arib-std-b67",
			"-colorspace", "bt2020nc",
			"-f", "mp4", clipPath,
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("generate HLG fixture: %v (%s)", err, string(out))
		}

		vf := DisplayTransform(ColorProfileHLG, HDRHLG, "")
		poster, err := p.ExtractVideoPosterWithTransform(ctx, clipPath, vf)
		if err != nil {
			t.Fatalf("ExtractVideoPosterWithTransform(HLG): %v", err)
		}
		if len(poster) == 0 {
			t.Fatal("ExtractVideoPosterWithTransform(HLG) returned empty poster")
		}
		if _, _, err := image.Decode(bytes.NewReader(poster)); err != nil {
			t.Fatalf("decode HLG poster: %v", err)
		}

		outClip := filepath.Join(dir, "out.mp4")
		if err := p.ExtractPreviewClipWithTransform(ctx, clipPath, outClip, vf); err != nil {
			t.Fatalf("ExtractPreviewClipWithTransform(HLG): %v", err)
		}
		if fi, err := os.Stat(outClip); err != nil || fi.Size() == 0 {
			t.Fatalf("preview clip missing or empty: err=%v", err)
		}
	})

	t.Run("D-Log M identity cube LUT with special chars in path", func(t *testing.T) {
		dir := t.TempDir()
		lutPath := filepath.Join(dir, "dlog:m'test.cube")
		cube := "LUT_3D_SIZE 2\n" +
			"0.0 0.0 0.0\n" +
			"1.0 0.0 0.0\n" +
			"0.0 1.0 0.0\n" +
			"1.0 1.0 0.0\n" +
			"0.0 0.0 1.0\n" +
			"1.0 0.0 1.0\n" +
			"0.0 1.0 1.0\n" +
			"1.0 1.0 1.0\n"
		if err := os.WriteFile(lutPath, []byte(cube), 0o600); err != nil {
			t.Fatalf("write cube: %v", err)
		}

		clipPath := filepath.Join(dir, "dlog.mp4")
		cmd := exec.CommandContext(ctx, ffmpeg,
			"-y", "-nostdin", "-v", "error",
			"-f", "lavfi", "-i", "color=c=blue:s=64x64:d=0.3",
			"-f", "mp4", clipPath,
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("generate D-Log M fixture: %v (%s)", err, string(out))
		}

		vf := DisplayTransform(ColorProfileDLogM, HDRNone, lutPath)
		poster, err := p.ExtractVideoPosterWithTransform(ctx, clipPath, vf)
		if err != nil {
			t.Fatalf("ExtractVideoPosterWithTransform(dlog_m): %v", err)
		}
		if _, _, err := image.Decode(bytes.NewReader(poster)); err != nil {
			t.Fatalf("decode dlog_m poster: %v", err)
		}

		outClip := filepath.Join(dir, "out_dlog.mp4")
		if err := p.ExtractPreviewClipWithTransform(ctx, clipPath, outClip, vf); err != nil {
			t.Fatalf("ExtractPreviewClipWithTransform(dlog_m): %v", err)
		}
		if fi, err := os.Stat(outClip); err != nil || fi.Size() == 0 {
			t.Fatalf("preview clip missing or empty: err=%v", err)
		}
	})
}
