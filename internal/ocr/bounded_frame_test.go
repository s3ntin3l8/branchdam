package ocr

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/probe/probetest"
)

type overLimitFrames struct {
	*fakeFrames
	data []byte
}

func (f overLimitFrames) VideoFrame(context.Context, string, float64, int) ([]byte, error) {
	return f.data, nil
}

func TestOverLimitFrameIsNotDecoded(t *testing.T) {
	e := newOcrEnv(t)
	clip := filepath.Join(e.root, "archive", "slate.mp4")
	e.write(clip)
	id := e.node(clip, 0.4)
	w := e.worker(overLimitFrames{e.frames, probetest.OverLimitJPEG(t)})
	probetest.RequireSmallAlloc(t, func() {
		if _, err := w.Run(context.Background()); err != nil {
			t.Error(err)
		}
	})
	if sc, ok := e.scans()[id]; !ok || sc.State == "DONE" {
		t.Fatalf("scan row %+v (present %t), want a recorded non-DONE state", sc, ok)
	}
}
