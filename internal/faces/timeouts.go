package faces

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/decodebudget"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

// Default per-call budgets for a FrameSource.
const (
	defaultFrameTimeout = 60 * time.Second
	// A still may run up to three exiftool previews and one HEIC decode.
	defaultStillTimeout = 2 * time.Minute
)

// SourceTimeouts bounds each FrameSource call of a background worker, so a
// hung ffmpeg or ffprobe cannot park it. A zero field takes its default.
//
// Every method returns the parent ctx's error when the parent has ended
// (shutdown: record nothing), and otherwise an error naming the timeout when
// only the per-call deadline fired (record the item as FAILED).
//
// The budgets act through ctx, so they kill subprocesses but cannot interrupt
// a file read or an in-process image decode.
type SourceTimeouts struct {
	Probe, Frame, Decode time.Duration
}

// Duration is src.Duration under the probe budget.
func (t SourceTimeouts) Duration(ctx context.Context, src FrameSource, path string) (float64, error) {
	limit := orDefault(t.Probe, probe.ProbeTimeout)
	cctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	dur := src.Duration(cctx, path)
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if dur <= 0 && errors.Is(cctx.Err(), context.DeadlineExceeded) {
		return 0, fmt.Errorf("probe: timed out after %s", limit)
	}
	return dur, nil
}

// VideoFrame is src.VideoFrame under the frame budget.
func (t SourceTimeouts) VideoFrame(ctx context.Context, src FrameSource, path string, sec float64, maxPx int) ([]byte, error) {
	limit := orDefault(t.Frame, defaultFrameTimeout)
	cctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	data, err := src.VideoFrame(cctx, path, sec, maxPx)
	if perr := ctx.Err(); perr != nil {
		return nil, perr
	}
	if (err != nil || len(data) == 0) && errors.Is(cctx.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("extract frame at %.3fs: timed out after %s", sec, limit)
	}
	return data, err
}

// Still is src.Still under the still-decode budget. Waiting for the decode
// budget does not count against it. An image returned after
// the budget ran out is refused too: thumbs.Cache.Frame ignores a failed
// orientation read, so its orientation may be missing.
func (t SourceTimeouts) Still(ctx context.Context, src FrameSource, path string, maxPx int) (thumbs.Still, error) {
	limit := orDefault(t.Decode, defaultStillTimeout)
	cctx, cancel := decodebudget.WithTimeout(ctx, limit)
	defer cancel()
	img, err := src.Still(cctx, path, maxPx)
	if perr := ctx.Err(); perr != nil {
		img.Release()
		return thumbs.Still{}, perr
	}
	if errors.Is(cctx.Err(), context.DeadlineExceeded) {
		img.Release()
		return thumbs.Still{}, fmt.Errorf("decode still: timed out after %s", limit)
	}
	return img, err
}

func orDefault(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}
