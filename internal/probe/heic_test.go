package probe

import (
	"errors"
	"image/color"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/decodebudget"

	"github.com/s3ntin3l8/branchdam/internal/probe/probetest"
)

const heicFixture = "testdata/heic_grid.heic"

func TestExtractPreviewImageHEICStitchesUnrotated(t *testing.T) {
	probetest.RequireHEIC(t, heicFixture)
	img, _, err := New().ExtractPreviewImage(t.Context(), heicFixture, decodebudget.Use{})
	if err != nil || img == nil {
		t.Fatalf("ExtractPreviewImage = %v, %v", img, err)
	}
	if b := img.Bounds(); b.Dx() != probetest.HEICFixtureSize || b.Dy() != probetest.HEICFixtureSize {
		t.Fatalf("bounds = %v, want the stitched grid", b)
	}
	// Stored order: the caller, not ffmpeg, applies the EXIF orientation.
	probetest.RequireColor(t, img, 100, 100, color.RGBA{R: 255, A: 255})
	probetest.RequireColor(t, img, 900, 900, color.RGBA{R: 255, G: 255, B: 255, A: 255})
}

func TestExtractPHashHEIC(t *testing.T) {
	probetest.RequireHEIC(t, heicFixture)
	hash, err := New().WithGuard(guardForRoot(t, filepath.Dir(heicFixture))).ExtractPHash(t.Context(), heicFixture)
	if err != nil || hash == nil {
		t.Fatalf("ExtractPHash = %v, %v; want a hash", hash, err)
	}
}

func TestExtractPreviewHEICOverLimit(t *testing.T) {
	probetest.RequireHEIC(t, heicFixture)
	p := New()
	p.maxFrameOutput = 16
	if _, _, err := p.ExtractPreviewImage(t.Context(), heicFixture, decodebudget.Use{}); !errors.Is(err, ErrPreviewOverLimit) {
		t.Fatalf("err = %v, want ErrPreviewOverLimit", err)
	}
}

func TestExtractPreviewHEICWithoutFFmpeg(t *testing.T) {
	p := New()
	p.ffmpegPath = ""
	if img, _, err := p.ExtractPreviewImage(t.Context(), heicFixture, decodebudget.Use{}); img != nil || err != nil {
		t.Fatalf("ExtractPreviewImage = %v, %v; want nil, nil", img, err)
	}
}

func TestExtractPreviewRunsFFmpegOnlyForHEIC(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell script stand-in for ffmpeg")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "ran")
	fake := filepath.Join(dir, "ffmpeg")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\n: > '"+log+"'\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	p := New()
	p.ffmpegPath = fake
	for _, tc := range []struct {
		name string
		want bool
	}{{"x.arw", false}, {"x.dng", false}, {"x.jpg", false}, {"x.HEIC", true}, {"x.heif", true}} {
		_ = os.Remove(log)
		path := filepath.Join(dir, tc.name)
		if err := os.WriteFile(path, []byte("not an image"), 0o600); err != nil {
			t.Fatal(err)
		}
		if img, _, err := p.ExtractPreviewImage(t.Context(), path, decodebudget.Use{}); img != nil || err != nil {
			t.Errorf("%s: ExtractPreviewImage = %v, %v; want nil, nil", tc.name, img, err)
		}
		_, statErr := os.Stat(log)
		if ran := statErr == nil; ran != tc.want {
			t.Errorf("%s: ffmpeg ran = %v, want %v", tc.name, ran, tc.want)
		}
	}
}
