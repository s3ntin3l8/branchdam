package thumbs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// PreviewClipVersion must change whenever a change alters what a preview
// clip looks like (length, start, size, codec, bit rate). Bumping it makes
// ClipWorker regenerate READY clips, each old clip staying servable until
// replaced.
const PreviewClipVersion = "2"

// clipsDir is the preview clips' shard tree inside the cache directory.
const clipsDir = "clips"

// ClipPath returns where nodeUUID's preview clip lives, whether or not it
// currently exists.
func (c *Cache) ClipPath(nodeUUID string) string {
	shard, err := filepath.Rel(c.root, c.shardDir(nodeUUID))
	if err != nil {
		shard = "short"
	}
	return filepath.Join(c.root, clipsDir, shard, nodeUUID+".mp4")
}

// SegmentDir is where a video segment is encoded before it is served. Its
// files live only as long as their request.
func (c *Cache) SegmentDir() string { return filepath.Join(c.root, "segments") }

func (c *Cache) hasFFmpeg() bool { return c.prober != nil && c.prober.HasFFmpeg() }

func (c *Cache) clipCapability() string {
	ffmpeg := c.hasFFmpeg()
	ffprobe := c.prober != nil && c.prober.HasFFProbe()
	return fmt.Sprintf("%s;ffmpeg=%t;ffprobe=%t", PreviewClipVersion, ffmpeg, ffprobe)
}

// GenerateClip writes nodeUUID's preview clip of the video at filePath:
// into a temp file in the destination shard directory, then renamed, so a
// reader never sees a partial clip. The source is checked through
// guard.OpenMedia before ffmpeg reads it. Returns ErrUnsupported when no clip
// can ever come of this file with the tools present.
func (c *Cache) GenerateClip(ctx context.Context, filePath, nodeUUID string) error {
	return c.GenerateClipForColor(ctx, filePath, nodeUUID, "", "", "")
}

// GenerateClipForColor writes nodeUUID's preview clip of the video at
// filePath, applying any display transform required for colorProfile and hdr. camera is
// the node's camera_model, which picks a camera-specific LUT.
func (c *Cache) GenerateClipForColor(ctx context.Context, filePath, nodeUUID, colorProfile, hdr, camera string) error {
	if c.prober == nil || !c.prober.HasFFmpeg() {
		return fmt.Errorf("%w: %w", ErrUnsupported, probe.ErrToolUnavailable)
	}
	src, err := c.guard.OpenMedia(filePath)
	if err != nil {
		return fmt.Errorf("thumbs: open source: %w", err)
	}
	_ = src.Close()

	dest := c.ClipPath(nodeUUID)
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return fmt.Errorf("thumbs: mkdir clip shard dir: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), nodeUUID+".*.tmp")
	if err != nil {
		return fmt.Errorf("thumbs: create temp clip: %w", err)
	}
	tmpPath := tmp.Name()
	// Gone already after a successful rename.
	defer func() { _ = os.Remove(tmpPath) }()
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("thumbs: close temp clip: %w", err)
	}

	vf := probe.DisplayTransform(colorProfile, hdr, c.lutPath(colorProfile, camera))
	if err := c.prober.ExtractPreviewClipWithTransform(ctx, filePath, tmpPath, vf); err != nil {
		if errors.Is(err, probe.ErrNoVideoStream) {
			return fmt.Errorf("%w: %w", ErrUnsupported, err)
		}
		return err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		return fmt.Errorf("thumbs: rename clip into place: %w", err)
	}
	return nil
}
