package faces

import (
	"context"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/probe/probetest"
)

type overLimitFrames struct {
	*world
	data []byte
}

func (f overLimitFrames) VideoFrame(context.Context, string, float64, int) ([]byte, error) {
	return f.data, nil
}

func TestOverLimitFrameIsNotDecoded(t *testing.T) {
	e := newEnv(t)
	e.node(".mp4", e.locID, []int{1})
	w := e.worker(WithFrameSource(overLimitFrames{e.world, probetest.OverLimitJPEG(t)}))
	probetest.RequireSmallAlloc(t, func() {
		if s, err := w.Run(context.Background()); err != nil || s.Skipped != 1 {
			t.Errorf("Run = %+v, %v; want one skipped", s, err)
		}
	})
}
