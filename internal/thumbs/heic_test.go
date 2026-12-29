package thumbs

import (
	"bytes"
	"context"
	"errors"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/probe/probetest"
)

var (
	heicRed   = color.RGBA{R: 255, A: 255}
	heicWhite = color.RGBA{R: 255, G: 255, B: 255, A: 255}
)

func copyHEICFixture(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../probe/testdata/heic_grid.heic")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "IMG_0001.HEIC")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestGenerateHEICAppliesOrientationOnce(t *testing.T) {
	path := copyHEICFixture(t)
	probetest.RequireHEIC(t, path)
	data, err := New(t.TempDir(), tempDirGuard(t), probe.New(), 0).Generate(t.Context(), path)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode thumbnail: %v", err)
	}
	// Orientation 3 turns the stored red top-left to the bottom-right. Zero
	// or two rotations would leave it where it was.
	probetest.RequireColor(t, img, 50, 50, heicWhite)
	probetest.RequireColor(t, img, 460, 460, heicRed)
}

func TestFrameHEICReturnsStitchedImage(t *testing.T) {
	path := copyHEICFixture(t)
	probetest.RequireHEIC(t, path)
	still, err := New(t.TempDir(), tempDirGuard(t), probe.New(), 0).Frame(t.Context(), path, 1600)
	if err != nil {
		t.Fatalf("Frame: %v", err)
	}
	img := still.Oriented(probetest.HEICFixtureSize)
	if b := img.Bounds(); b.Dx() != probetest.HEICFixtureSize || b.Dy() != probetest.HEICFixtureSize {
		t.Fatalf("bounds = %v, want the stitched grid", b)
	}
	probetest.RequireColor(t, img, 100, 100, heicWhite)
	probetest.RequireColor(t, img, 900, 900, heicRed)
}

func TestGenerateHEICWithoutToolsIsUnsupported(t *testing.T) {
	path := copyHEICFixture(t)
	cache := New(t.TempDir(), tempDirGuard(t), nil, 0)
	t.Setenv("PATH", t.TempDir())
	cache.prober = probe.New()
	if _, err := cache.Generate(t.Context(), path); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Generate = %v, want ErrUnsupported", err)
	}
}

func TestWorkerRequeuesUnsupportedFromPreviousCapability(t *testing.T) {
	ctx := context.Background()
	database := openWorkerTestDB(t)
	dir := t.TempDir()
	locationID := seedTestLocation(t, database, dir)
	node := seedTestNode(t, database, locationID, "a1", filepath.Join(dir, "IMG_0001.HEIC"))
	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.SetThumbState(ctx, sqlcgen.SetThumbStateParams{
			ID: node.ID, ThumbState: "UNSUPPORTED", ThumbCapability: cache.capabilityFingerprint("1"),
		})
	}); err != nil {
		t.Fatal(err)
	}
	if err := NewWorker(database, cache, nil).requeueStaleTerminal(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := database.Reader.GetMediaNodeByID(ctx, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ThumbState != "PENDING" {
		t.Errorf("thumb_state = %q, want PENDING", got.ThumbState)
	}
}
