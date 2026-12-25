package testutil

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"runtime"
	"testing"
)

// HeapWatch measures how much the live heap grows while a worker processes a
// clip. It is not for parallel tests: the heap is the whole process's.
type HeapWatch struct {
	base, peak, limit uint64
}

// NewHeapWatch allows the live heap to grow by limit bytes over what it is
// at the first Sample.
func NewHeapWatch(limit uint64) *HeapWatch { return &HeapWatch{limit: limit} }

// Sample collects garbage and records the live heap. It returns an error
// once the limit is passed, so a fake can stop a scan that buffers frames
// before it exhausts the machine.
func (h *HeapWatch) Sample() error {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	if h.base == 0 {
		h.base = m.HeapAlloc
		return nil
	}
	if m.HeapAlloc > h.base {
		h.peak = max(h.peak, m.HeapAlloc-h.base)
	}
	if h.peak > h.limit {
		return errors.New("testutil: live heap limit passed")
	}
	return nil
}

// Check fails t when the live heap grew past the limit.
func (h *HeapWatch) Check(t testing.TB) {
	t.Helper()
	if h.peak > h.limit {
		t.Errorf("live heap grew by %d MB, want at most %d MB", h.peak>>20, h.limit>>20)
	}
}

// UHDFrames is how many full-size frames a memory test hands out before it
// switches to SmallFrame: far more than any limit allows a worker to hold,
// while scaling hundreds of them is too slow under the race detector.
const UHDFrames = 8

// SmallFrame is a tiny JPEG for the frames after the first UHDFrames.
func SmallFrame(t testing.TB) []byte {
	t.Helper()
	return grayJPEG(t, 64, 36)
}

// UHDFrame is a 3840x2160 JPEG, 12 MB once decoded.
func UHDFrame(t testing.TB) []byte {
	t.Helper()
	return grayJPEG(t, 3840, 2160)
}

func grayJPEG(t testing.TB, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewYCbCr(image.Rect(0, 0, w, h), image.YCbCrSubsampleRatio420), nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
