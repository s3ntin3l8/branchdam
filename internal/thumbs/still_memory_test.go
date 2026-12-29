package thumbs

import (
	"context"
	"image"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/probe/probetest"
)

// A rotated 42 MP photo (a Sony A7R portrait) must be shrunk before it is
// turned: turning it first cost 1.5 GB per photo and got the server killed
// (#1845). The counter is process-wide, so this test is not parallel.
func TestRotatedStillIsScaledBeforeItIsRotated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "portrait.jpg")
	src := image.NewYCbCr(image.Rect(0, 0, 7952, 5304), image.YCbCrSubsampleRatio420)
	for i := range src.Y {
		src.Y[i] = uint8(i)
	}
	if err := os.WriteFile(path, probetest.OrientedJPEG(t, src, 8), 0o644); err != nil {
		t.Fatal(err)
	}
	cache := New(t.TempDir(), tempDirGuard(t), nil, 0)

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	still, err := cache.Frame(context.Background(), path, 1600)
	if err != nil {
		t.Fatal(err)
	}
	frame := still.Oriented(1600)
	runtime.ReadMemStats(&after)

	if b := frame.Bounds(); b.Dx() != 1067 || b.Dy() != 1600 {
		t.Errorf("frame = %dx%d, want 1067x1600", b.Dx(), b.Dy())
	}
	got := after.TotalAlloc - before.TotalAlloc
	t.Logf("allocated %d MB", got/1_000_000)
	if got > 400_000_000 {
		t.Errorf("allocated %d MB, want at most 400 MB", got/1_000_000)
	}
}
