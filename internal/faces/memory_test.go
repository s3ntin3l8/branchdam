package faces

import (
	"context"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

// uhdFrames ignores the requested size, so the worker first decodes full UHD
// frames: the worst case for what it holds.
type uhdFrames struct {
	*world
	data  []byte
	small []byte
	heap  *testutil.HeapWatch
	calls int
	edges map[int]bool
}

func (f *uhdFrames) Duration(context.Context, string) float64 { return 2000 }

func (f *uhdFrames) VideoFrame(_ context.Context, _ string, _ float64, maxEdge int) ([]byte, error) {
	f.calls++
	f.edges[maxEdge] = true
	data := f.data
	if f.calls > testutil.UHDFrames {
		data = f.small
	}
	return data, f.heap.Sample()
}

// oneFace finds the same person in every frame.
type oneFace struct{ *world }

func (oneFace) Detect(context.Context, []byte) ([]Detection, error) {
	return []Detection{{Box: Box{X1: 8, Y1: 8, X2: 24, Y2: 24}, Score: 0.9, Embedding: person(1, 0)}}, nil
}

func TestScanDoesNotHoldDecodedFrames(t *testing.T) {
	e := newEnv(t)
	e.cfg.MaxFramesPerClip = 200
	id, _ := e.node(".mp4", e.locID, []int{1})
	frames := &uhdFrames{world: e.world, data: testutil.UHDFrame(t), small: testutil.SmallFrame(t), heap: testutil.NewHeapWatch(64 << 20), edges: map[int]bool{}}
	w := e.worker(WithFrameSource(frames), WithDetector(func(Config) Detector { return oneFace{e.world} }))
	s, err := w.Run(context.Background())
	frames.heap.Check(t)
	if err != nil || s.Done != 1 || frames.calls != 200 {
		t.Errorf("Run = %+v, %v after %d extractions; want node %d done after 200", s, err, frames.calls, id)
	}
	if len(frames.edges) != 1 || !frames.edges[1600] {
		t.Errorf("requested frame sizes %v, want 1600", frames.edges)
	}
}
