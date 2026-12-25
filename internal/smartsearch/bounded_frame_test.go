package smartsearch

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/probe/probetest"
)

type overLimitFrames struct {
	countingFrames
	data []byte
}

func (f *overLimitFrames) VideoFrame(context.Context, string, float64, int) ([]byte, error) {
	return f.data, nil
}

func TestOverLimitFrameIsNotDecoded(t *testing.T) {
	e := newEnv(t)
	clip := filepath.Join(e.root, "archive", "take.mp4")
	touch(t, clip)
	id := e.node(clip, e.locID)
	w := NewWorker(e.db, nil, nil, nil, e.idx, e.config, 1, nil,
		WithFrameSource(&overLimitFrames{data: probetest.OverLimitJPEG(t)}))
	probetest.RequireSmallAlloc(t, func() {
		if _, err := w.Run(context.Background()); err != nil {
			t.Error(err)
		}
	})
	if st := e.states()[id]; st.State != "SKIPPED" {
		t.Fatalf("scan state %+v, want SKIPPED", st)
	}
}
