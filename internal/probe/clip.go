package probe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	// PreviewClipSeconds is a preview clip's length; a shorter video is
	// used whole.
	PreviewClipSeconds = 6
	// previewClipTimeout bounds one ffprobe plus ffmpeg run.
	previewClipTimeout = 5 * time.Minute
	// previewClipWaitDelay closes ffmpeg's pipes if it outlives the kill.
	previewClipWaitDelay = 10 * time.Second
)

// ErrNoVideoStream is returned by ExtractPreviewClip for a file ffprobe
// reads but finds no picture in.
var ErrNoVideoStream = errors.New("probe: no video stream")

// previewClipStart is 10% into the video, moved earlier when that would cut
// the clip short, and 0 for a video no longer than a clip or of unknown
// length.
func previewClipStart(duration float64) float64 {
	if !(duration > PreviewClipSeconds) {
		return 0
	}
	return min(duration*0.1, duration-PreviewClipSeconds)
}

const previewClipScaleFilter = "scale=w='if(gte(iw,ih),max(2,trunc(min(640,iw)/2)*2),-2)':h='if(gte(iw,ih),-2,max(2,trunc(min(640,ih)/2)*2))'"

// previewClipArgs builds ffmpeg's argv for a preview clip: H.264 yuv420p,
// no audio, at most 640 px on the long edge (never upscaled, even sides),
// about 600 kbit/s, faststart MP4. ffmpeg applies the source's rotation
// before the filter, so the scale sees the picture as shown. Metadata is
// dropped so the clip carries no GPS position. path is only read.
func previewClipArgs(path, out string, start float64, vfPrefix ...string) []string {
	filters := make([]string, 0, len(vfPrefix)+1)
	filters = append(filters, vfPrefix...)
	filters = append(filters, previewClipScaleFilter)
	return []string{
		"-y", "-nostdin", "-v", "error",
		"-ss", strconv.FormatFloat(start, 'f', 3, 64),
		"-i", path,
		"-t", strconv.Itoa(PreviewClipSeconds),
		"-map", "0:v:0", "-an", "-sn", "-dn", "-map_metadata", "-1",
		"-vf", strings.Join(filters, ","),
		"-c:v", "libx264", "-preset", "veryfast", "-pix_fmt", "yuv420p",
		"-b:v", "600k", "-maxrate", "900k", "-bufsize", "1200k",
		"-movflags", "+faststart",
		"-f", "mp4",
		out,
	}
}

// ExtractPreviewClip writes a preview clip of the video at path to out,
// which the caller owns (and removes on error). The caller must already
// have opened path through storage.Guard. Returns ErrToolUnavailable without
// ffmpeg and ErrNoVideoStream for a file with no picture. ctx and an own
// timeout bound both subprocesses; a hung one is killed.
func (p *Prober) ExtractPreviewClip(ctx context.Context, path, out string) error {
	return p.ExtractPreviewClipWithTransform(ctx, path, out, nil)
}

// ExtractPreviewClipWithTransform writes a preview clip of the video at path
// to out, prepending vfPrefix before the scale filter when non-empty.
func (p *Prober) ExtractPreviewClipWithTransform(ctx context.Context, path, out string, vfPrefix []string) error {
	if !p.HasFFmpeg() {
		return fmt.Errorf("%w: ffmpeg", ErrToolUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, previewClipTimeout)
	defer cancel()

	var duration float64
	info, err := p.FFProbe(ctx, path)
	switch {
	case errors.Is(err, ErrToolUnavailable):
	case err != nil:
		return err
	case info.VideoCodec == "":
		return fmt.Errorf("%w: %s", ErrNoVideoStream, path)
	case info.DurationSeconds != nil:
		duration = *info.DurationSeconds
	}

	cmd := exec.CommandContext(ctx, p.ffmpegPath, previewClipArgs(path, out, previewClipStart(duration), vfPrefix...)...)
	cmd.WaitDelay = previewClipWaitDelay
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("probe: ffmpeg %s: %w", path, ctxErr)
		}
		return fmt.Errorf("probe: ffmpeg preview clip %s: %w (stderr: %s)", path, err, stderr.String())
	}
	fi, err := os.Stat(out)
	if err != nil {
		return fmt.Errorf("probe: preview clip %s: %w", out, err)
	}
	if fi.Size() == 0 {
		return fmt.Errorf("probe: ffmpeg wrote no preview clip for %s", path)
	}
	return nil
}
