package faces

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/decodebudget"
	"github.com/s3ntin3l8/branchdam/internal/probe/probetest"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

// realStill decodes path through the real thumbnail cache, whatever node the
// worker asks about.
type realStill struct {
	*world
	cache *thumbs.Cache
	path  string
}

func (f realStill) Still(ctx context.Context, _ string, maxPx int) (thumbs.Still, error) {
	return f.cache.Frame(ctx, f.path, maxPx)
}

// redFinder reports one face in the middle of the frame's red quadrant and
// keeps the frame it was shown.
type redFinder struct {
	*world
	frame []byte
}

func (d *redFinder) Detect(_ context.Context, data []byte) ([]Detection, error) {
	d.frame = data
	// Detection can take minutes, so the worker must hold no decode share.
	if used := decodebudget.Default().Stats().Used; used != 0 {
		return nil, fmt.Errorf("detecting while holding %d bytes of the decode budget", used)
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	for _, p := range []image.Point{{w / 4, h / 4}, {3 * w / 4, h / 4}, {w / 4, 3 * h / 4}, {3 * w / 4, 3 * h / 4}} {
		if r, g, b, _ := img.At(p.X, p.Y).RGBA(); r > 0x8000 && g < 0x8000 && b < 0x8000 {
			box := Box{X1: float64(p.X - 10), Y1: float64(p.Y - 10), X2: float64(p.X + 10), Y2: float64(p.Y + 10)}
			return []Detection{{Box: box, Score: 0.9, Embedding: person(1, 0)}}, nil
		}
	}
	return nil, fmt.Errorf("no red quadrant")
}

func TestRotatedStillReachesDetectionUpright(t *testing.T) {
	// Room for one share at a time: a path holding two would hang.
	budget, restore := decodebudget.SetForTest(1)
	t.Cleanup(restore)
	for o := 1; o <= 8; o++ {
		t.Run(fmt.Sprint(o), func(t *testing.T) {
			e := newEnv(t)
			e.cfg.FrameMaxPx = 300
			e.node(".jpg", e.locID, []int{1})
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "photo.jpg")
			if err := os.WriteFile(path, probetest.OrientedJPEG(t, probetest.Quadrants(1200, 800), o), 0o600); err != nil {
				t.Fatal(err)
			}
			guard := storage.NewGuard([]storage.Location{{ID: 1, Name: "tmp", RootPath: dir, Tier: "TIER3_MASTER_ARCHIVE"}})
			det := &redFinder{world: e.world}
			w := e.worker(
				WithFrameSource(realStill{e.world, thumbs.New(t.TempDir(), guard, nil, 0), path}),
				WithDetector(func(Config) Detector { return det }))
			if s, err := w.Run(context.Background()); err != nil || s.Done != 1 {
				t.Fatalf("Run = %+v, %v", s, err)
			}
			if got := budget.Stats(); got.Used != 0 || got.Peak != 1 {
				t.Errorf("budget = %+v, want the still decoded through it", got)
			}
			probetest.RequireUpright(t, det.frame, o, 300, 200)

			// The crop is cut with the box from the frame the detector saw,
			// so it shows red only if the two line up.
			var crops []string
			if err := filepath.WalkDir(e.crops.root, func(p string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					crops = append(crops, p)
				}
				return err
			}); err != nil || len(crops) != 1 {
				t.Fatalf("crops = %v, %v; want one", crops, err)
			}
			data, err := os.ReadFile(crops[0])
			if err != nil {
				t.Fatal(err)
			}
			crop, err := jpeg.Decode(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			probetest.RequireColor(t, crop, crop.Bounds().Dx()/2, crop.Bounds().Dy()/2, color.RGBA{R: 255, A: 255})
		})
	}
}
