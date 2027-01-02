package thumbs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/decodebudget"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/probe/probetest"
	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

// photoJPEG is a w x h 4:2:0 JPEG with the given EXIF orientation.
func photoJPEG(t *testing.T, w, h, orientation int) []byte {
	t.Helper()
	src := image.NewYCbCr(image.Rect(0, 0, w, h), image.YCbCrSubsampleRatio420)
	for i := range src.Y {
		src.Y[i] = uint8(i)
	}
	return probetest.OrientedJPEG(t, src, orientation)
}

func jpegCost(t *testing.T, data []byte, use decodebudget.Use) int64 {
	t.Helper()
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return decodebudget.Cost(cfg, use, decodebudget.ReadJPEGFrame(bytes.NewReader(data)))
}

// The worker decodes with more goroutines than the budget has room for. Not
// parallel: the budget is process-wide.
func TestWorkerDecodesWithinTheBudget(t *testing.T) {
	data := photoJPEG(t, 2000, 1500, 8)
	cost := jpegCost(t, data, decodebudget.Use{MaxEdge: DefaultMaxEdgePx})
	budget, restore := decodebudget.SetForTest(cost * 5 / 2)
	t.Cleanup(restore)

	database := openWorkerTestDB(t)
	root := t.TempDir()
	locationID := seedTestLocation(t, database, root)
	for i := range 8 {
		path := filepath.Join(root, fmt.Sprintf("%d.jpg", i))
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		seedTestNode(t, database, locationID, fmt.Sprintf("%012d", i), path)
	}
	cache := New(t.TempDir(), tempDirGuard(t), nil, 0)
	stats, err := NewWorker(database, cache, nil, WithConcurrency(6)).ProcessPending(context.Background())
	if err != nil || stats.Generated != 8 {
		t.Fatalf("ProcessPending = %+v, %v; want 8 ready", stats, err)
	}
	got := budget.Stats()
	if got.Peak > got.Capacity || got.Peak < cost || got.Used != 0 {
		t.Errorf("budget = %+v, one image costs %d", got, cost)
	}
}

// With room for less than one image, every share is the whole budget, so a
// path that takes a second share while holding one would hang here.
func TestNoThumbnailPathNestsShares(t *testing.T) {
	budget, restore := decodebudget.SetForTest(1)
	t.Cleanup(restore)
	ctx, cancel := context.WithTimeout(context.Background(), testutil.Timeout(t, 30*time.Second))
	defer cancel()

	dir := t.TempDir()
	preview := filepath.Join(dir, "preview.jpg")
	writeFile := func(path string, data []byte) string {
		if err := os.WriteFile(path, data, 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	writeFile(preview, photoJPEG(t, 640, 480, 6))
	// Both tools print the JPEG: exiftool as an embedded preview, ffmpeg as
	// a video frame.
	for _, tool := range []string{"exiftool", "ffmpeg"} {
		writeFile(filepath.Join(dir, tool), []byte("#!/bin/sh\nexec /bin/cat '"+preview+"'\n"))
	}
	t.Setenv("PATH", dir)
	photo := writeFile(filepath.Join(dir, "photo.jpg"), photoJPEG(t, 640, 480, 8))
	raw := writeFile(filepath.Join(dir, "shot.arw"), []byte("raw"))
	video := writeFile(filepath.Join(dir, "clip.mp4"), []byte("video"))

	guard := tempDirGuard(t)
	prober := probe.New().WithGuard(guard)
	cache := New(t.TempDir(), guard, prober, 0)
	for _, path := range []string{photo, raw, video} {
		if _, err := cache.Generate(ctx, path); err != nil {
			t.Errorf("Generate(%s): %v", filepath.Base(path), err)
		}
	}
	for _, path := range []string{photo, raw} {
		still, err := cache.Frame(ctx, path, 320)
		if err != nil {
			t.Fatalf("Frame(%s): %v", filepath.Base(path), err)
		}
		still.Release()
		if ph, err := prober.ExtractPHash(ctx, path); err != nil || ph == nil {
			t.Errorf("ExtractPHash(%s) = %v, %v", filepath.Base(path), ph, err)
		}
		if _, err := prober.ExtractPreviewJPEG(ctx, path); err != nil {
			t.Errorf("ExtractPreviewJPEG(%s): %v", filepath.Base(path), err)
		}
	}
	if _, _, err := prober.ExtractVideoPHash(ctx, video, nil); err != nil {
		t.Errorf("ExtractVideoPHash: %v", err)
	}
	if _, err := prober.ExtractLargestPreviewJPEG(ctx, raw); err != nil {
		t.Errorf("ExtractLargestPreviewJPEG: %v", err)
	}
	if got := budget.Stats(); got.Used != 0 || got.Peak != 1 {
		t.Errorf("budget = %+v, want every share returned", got)
	}
}

// A decode that cannot get its share before shutdown is not an unsupported
// file, which the worker would never retry.
func TestCancelledBudgetWaitIsNotUnsupported(t *testing.T) {
	budget, restore := decodebudget.SetForTest(1)
	t.Cleanup(restore)
	held, err := budget.Acquire(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	path := filepath.Join(t.TempDir(), "photo.jpg")
	if err := os.WriteFile(path, photoJPEG(t, 64, 48, 1), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for budget.Stats().Waiting == 0 && ctx.Err() == nil {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	_, err = New(t.TempDir(), tempDirGuard(t), probe.New(), 0).Generate(ctx, path)
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrUnsupported) {
		t.Errorf("Generate = %v, want context.Canceled", err)
	}
}

// The weights are estimates from the image header. Check them against what a
// decode really allocates. The counter is process-wide, so not parallel.
func TestCostMatchesAllocations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "photo.jpg")
	data := photoJPEG(t, 4000, 3000, 8)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	cache := New(t.TempDir(), tempDirGuard(t), nil, 0)
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		use  decodebudget.Use
		run  func() error
	}{
		{"thumbnail", decodebudget.Use{MaxEdge: DefaultMaxEdgePx}, func() error {
			_, err := cache.Generate(ctx, path)
			return err
		}},
		{"frame", decodebudget.Use{MaxEdge: 1600}, func() error {
			still, err := cache.Frame(ctx, path, 1600)
			if err != nil {
				return err
			}
			defer still.Release()
			still.Oriented(1600)
			return nil
		}},
		{"phash", decodebudget.Use{PHash: true}, func() error {
			_, err := probe.New().WithGuard(tempDirGuard(t)).ExtractPHash(ctx, path)
			return err
		}},
	} {
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		if err := tc.run(); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		runtime.ReadMemStats(&after)
		// TotalAlloc counts everything, so it is at least what was live.
		got, cost := int64(after.TotalAlloc-before.TotalAlloc), jpegCost(t, data, tc.use)
		t.Logf("%s: allocated %d MB, cost %d MB", tc.name, got>>20, cost>>20)
		if got > cost*11/10 {
			t.Errorf("%s: allocated %d MB, more than its cost %d MB", tc.name, got>>20, cost>>20)
		}
		if cost > got*2 {
			t.Errorf("%s: cost %d MB is over twice the %d MB allocated", tc.name, cost>>20, got>>20)
		}
	}
}
