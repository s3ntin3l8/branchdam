package probe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"

	"github.com/s3ntin3l8/branchdam/internal/decodebudget"
)

// PreviewJPEG is one embedded JPEG preview and the size of its pixels.
type PreviewJPEG struct {
	Data          []byte
	Width, Height int
}

// ExtractLargestPreviewJPEG returns the largest JPEG among the previews
// ExtractPreviewJPEG looks at. Many cameras put a small PreviewImage beside a
// full-size JpgFromRaw, so the first one found is not good enough to show a
// person. Returns nil, nil when there is none, and ErrPreviewOverLimit when
// the only ones exceed a limit.
func (p *Prober) ExtractLargestPreviewJPEG(ctx context.Context, path string) (*PreviewJPEG, error) {
	if !p.HasExiftool() {
		return nil, fmt.Errorf("%w: exiftool", ErrToolUnavailable)
	}
	var best *PreviewJPEG
	var overLimit error
	for _, argsFn := range []func(string) []string{previewImageArgs, jpgFromRawArgs, thumbnailImageArgs} {
		response, err := p.readExiftool(ctx, argsFn(path))
		if errors.Is(err, ErrExiftoolOutputTooLarge) {
			overLimit = ErrPreviewOverLimit
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("probe: exiftool preview %s: %w", path, err)
		}
		// A file without the tag exits 0 with no output, so this is a failed
		// read, not a missing preview.
		if response.status != 0 {
			return nil, fmt.Errorf("probe: exiftool preview %s: exit status %d (stderr: %s)", path, response.status, response.stderr)
		}
		if len(response.stdout) == 0 {
			continue
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(response.stdout))
		if err != nil || format != "jpeg" {
			continue
		}
		if best != nil && max(cfg.Width, cfg.Height) <= max(best.Width, best.Height) {
			continue
		}
		// A whole decode: a truncated preview has a readable header.
		_, _, share, err := DecodeBounded(ctx, bytes.NewReader(response.stdout), decodebudget.Use{})
		share.Release()
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, fmt.Errorf("probe: preview %s: %w", path, ctxErr)
			}
			if errors.Is(err, ErrImageTooLarge) {
				overLimit = ErrPreviewOverLimit
			}
			continue
		}
		best = &PreviewJPEG{Data: response.stdout, Width: cfg.Width, Height: cfg.Height}
	}
	if best != nil {
		return best, nil
	}
	return nil, overLimit
}
