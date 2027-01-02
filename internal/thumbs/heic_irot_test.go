package thumbs

import (
	"bytes"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/probe/probetest"
)

func TestHEICContainerRotationOnly(t *testing.T) {
	data, err := os.ReadFile("../probe/testdata/heic_grid_irot.heic")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "IMG_0002.HEIC")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	probetest.RequireHEIC(t, path)
	guard := tempDirGuard(t)
	prober := probe.New().WithGuard(guard)

	thumb, err := New(t.TempDir(), guard, prober, 0).Generate(t.Context(), path)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	img, err := jpeg.Decode(bytes.NewReader(thumb))
	if err != nil {
		t.Fatalf("decode thumbnail: %v", err)
	}
	// A quarter turn clockwise moves the stored bottom-left (blue) to the
	// top-left.
	probetest.RequireColor(t, img, 50, 50, color.RGBA{B: 255, A: 255})
	probetest.RequireColor(t, img, 460, 50, heicRed)
	probetest.RequireColor(t, img, 50, 460, heicWhite)
	probetest.RequireColor(t, img, 460, 460, color.RGBA{G: 255, A: 255})

	hash := func(orientation int) int64 {
		t.Helper()
		h, err := prober.ExtractPHashWithOrientation(t.Context(), path, orientation)
		if err != nil || h == nil {
			t.Fatalf("pHash at orientation %d = %v, %v", orientation, h, err)
		}
		return *h
	}
	got, err := prober.ExtractPHash(t.Context(), path)
	if err != nil || got == nil {
		t.Fatalf("ExtractPHash = %v, %v", got, err)
	}
	if *got != hash(6) || *got == hash(1) {
		t.Errorf("ExtractPHash = %x, want the hash turned 90 degrees clockwise", *got)
	}
}
