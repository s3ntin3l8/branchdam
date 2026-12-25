package smartsearch

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

// uhdFrames ignores the requested size, so the worker first decodes full UHD
// frames: the worst case for what it holds.
type uhdFrames struct {
	countingFrames
	data  []byte
	small []byte
	heap  *testutil.HeapWatch
	calls int
	edges map[int]bool
}

func (f *uhdFrames) Duration(context.Context, string) float64 { return 3600 }

func (f *uhdFrames) VideoFrame(_ context.Context, _ string, _ float64, maxEdge int) ([]byte, error) {
	f.calls++
	f.edges[maxEdge] = true
	data := f.data
	if f.calls > testutil.UHDFrames {
		data = f.small
	}
	return data, f.heap.Sample()
}

func TestScanDoesNotHoldDecodedFrames(t *testing.T) {
	e := newEnv(t)
	e.cfg.MaxFramesPerClip = 360
	clip := filepath.Join(e.root, "archive", "take.mp4")
	touch(t, clip)
	id := e.node(clip, e.locID)
	frames := &uhdFrames{data: testutil.UHDFrame(t), small: testutil.SmallFrame(t), heap: testutil.NewHeapWatch(64 << 20), edges: map[int]bool{}}
	w := NewWorker(e.db, nil, nil, nil, e.idx, e.config, 1, nil, WithFrameSource(frames))
	if _, err := w.Run(context.Background()); err != nil {
		t.Error(err)
	}
	frames.heap.Check(t)
	if st := e.states()[id]; st.State != "DONE" || st.Frames != 360 || frames.calls != 360 {
		t.Errorf("state %+v after %d extractions, want DONE with 360 frames", st, frames.calls)
	}
	if len(frames.edges) != 1 || !frames.edges[512] {
		t.Errorf("requested frame sizes %v, want 512", frames.edges)
	}
}
