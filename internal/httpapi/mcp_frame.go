package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"

	"github.com/s3ntin3l8/branchdam/internal/mcp"
)

// getFrameJPEGQuality is the quality get_frame encodes its picture at.
const getFrameJPEGQuality = 85

// GetFrame returns one clean frame of a video. It resolves and reads the file
// like ViewFrames and shares its concurrency slots and time budget. Nothing
// is cached.
func (b mcpBackend) GetFrame(ctx context.Context, in mcp.GetFrameInput) (mcp.Frame, error) {
	ctx, cancel := frameCallContext(ctx)
	defer cancel()

	result, err := b.getFrame(ctx, in)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return mcp.Frame{}, fmt.Errorf("get_frame timed out: %w", ctx.Err())
	}
	return result, err
}

func (b mcpBackend) getFrame(ctx context.Context, in mcp.GetFrameInput) (mcp.Frame, error) {
	node, err := b.videoNode(ctx, "get_frame", in.ID)
	if err != nil {
		return mcp.Frame{}, err
	}
	maxEdge := mcp.DefaultFrameEdge
	if in.MaxEdge != nil {
		maxEdge = *in.MaxEdge
	}
	switch maxEdge {
	case 384, 640, 1280:
	default:
		return mcp.Frame{}, fmt.Errorf("maxEdge must be 384, 640 or 1280, not %d", maxEdge)
	}
	if in.Ms < 0 {
		return mcp.Frame{}, errors.New("ms must not be negative")
	}
	clip, release, err := b.openClip(ctx, "get_frame", node)
	if err != nil {
		return mcp.Frame{}, err
	}
	defer release()
	vf, err := b.clipFilters(ctx, node, maxEdge)
	if err != nil {
		return mcp.Frame{}, err
	}
	img, ms, err := clip.frameAt(ctx, min(in.Ms, clip.durMs), vf)
	if err != nil {
		return mcp.Frame{}, fmt.Errorf("get_frame: extracting the frame: %w", err)
	}
	if img == nil {
		return mcp.Frame{}, fmt.Errorf("no frame could be decoded at %d ms; request a time inside the clip's picture", in.Ms)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: getFrameJPEGQuality}); err != nil {
		return mcp.Frame{}, fmt.Errorf("get_frame: encode: %w", err)
	}
	size := img.Bounds().Size()
	return mcp.Frame{JPEG: buf.Bytes(), Ms: ms, Width: size.X, Height: size.Y}, nil
}
