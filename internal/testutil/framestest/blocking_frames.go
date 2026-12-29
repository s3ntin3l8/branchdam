// Package framestest holds faces.FrameSource fakes. It is separate from
// testutil because it needs thumbs, whose own tests import testutil.
package framestest

import (
	"context"
	"image"

	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

// BlockingFrames is a faces.FrameSource whose Block call ("duration",
// "frame" or "still") hangs until its ctx ends, like ffmpeg on a stalled
// mount. The other calls succeed at once.
type BlockingFrames struct {
	Block string
	// Started, when set, receives as the blocking call begins.
	Started chan struct{}
}

func (b BlockingFrames) wait(ctx context.Context, call string) error {
	if b.Block != call {
		return nil
	}
	if b.Started != nil {
		b.Started <- struct{}{}
	}
	<-ctx.Done()
	return ctx.Err()
}

// Duration implements faces.FrameSource.
func (b BlockingFrames) Duration(ctx context.Context, _ string) float64 {
	if b.wait(ctx, "duration") != nil {
		return 0
	}
	return 30
}

// VideoFrame implements faces.FrameSource.
func (b BlockingFrames) VideoFrame(ctx context.Context, _ string, _ float64, _ int) ([]byte, error) {
	return nil, b.wait(ctx, "frame")
}

// Still implements faces.FrameSource.
func (b BlockingFrames) Still(ctx context.Context, _ string, _ int) (thumbs.Still, error) {
	if err := b.wait(ctx, "still"); err != nil {
		return thumbs.Still{}, err
	}
	return thumbs.Still{Image: image.NewRGBA(image.Rect(0, 0, 4, 4))}, nil
}

// HasFFmpeg reports that video frames can be extracted.
func (BlockingFrames) HasFFmpeg() bool { return true }
