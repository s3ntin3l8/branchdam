package probe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ErrSegmentRange is returned by ExtractSegment for a range that holds no
// picture, such as one that starts after the end of the video.
var ErrSegmentRange = errors.New("probe: no picture in the requested range")

// SegmentQuality is the size and bit rate a segment is encoded at.
type SegmentQuality int

const (
	// SegmentPreview is at most 1280 px on the long edge, about 3 Mbit/s.
	SegmentPreview SegmentQuality = iota
	// SegmentHigh is at most 3840 px on the long edge, visually lossless.
	SegmentHigh
)

func (q SegmentQuality) maxEdge() int {
	if q == SegmentHigh {
		return 3840
	}
	return 1280
}

func (q SegmentQuality) rateArgs() []string {
	if q == SegmentHigh {
		return []string{"-crf", "16"}
	}
	return []string{"-b:v", "3M", "-maxrate", "4500k", "-bufsize", "6M"}
}

// segmentScaleFilter limits the long edge to maxEdge without upscaling and
// keeps both sides even, as yuv420p needs.
func segmentScaleFilter(maxEdge int) string {
	return fmt.Sprintf("scale=w='if(gte(iw,ih),max(2,trunc(min(%[1]d,iw)/2)*2),-2)':h='if(gte(iw,ih),-2,max(2,trunc(min(%[1]d,ih)/2)*2))'", maxEdge)
}

func msSeconds(ms int64) string { return strconv.FormatFloat(float64(ms)/1000, 'f', 3, 64) }

// segmentArgs builds ffmpeg's argv for the durMs of path from startMs: H.264
// yuv420p and stereo AAC in a faststart MP4 without the source's metadata.
// Seeking before -i while re-encoding decodes from the previous keyframe and
// drops every frame before startMs. ffmpeg applies the rotation before the
// filters. "V" leaves out cover art; apad keeps the audio track as long as the
// picture where the source's own audio ends early. path is only read.
func segmentArgs(path, out string, startMs, durMs int64, quality SegmentQuality, vfPrefix []string) []string {
	filters := append(append([]string{}, vfPrefix...), segmentScaleFilter(quality.maxEdge()))
	args := []string{
		"-y", "-nostdin", "-v", "error",
		"-ss", msSeconds(startMs),
		"-i", path,
		"-t", msSeconds(durMs),
		"-map", "0:V:0", "-map", "0:a:0?", "-sn", "-dn",
		"-map_metadata", "-1", "-map_chapters", "-1",
		"-vf", strings.Join(filters, ","),
		"-c:v", "libx264", "-preset", "veryfast", "-pix_fmt", "yuv420p",
	}
	args = append(args, quality.rateArgs()...)
	return append(args,
		"-af", "apad", "-c:a", "aac", "-ac", "2", "-b:a", "192k",
		"-movflags", "+faststart",
		"-f", "mp4",
		out,
	)
}

// clampSegment limits [fromMs, toMs) to the video and returns its start and
// length. A start inside the last frame interval, where no further frame
// begins, moves back to the last frame.
func clampSegment(info *FFProbeResult, fromMs, toMs int64) (startMs, durMs int64, err error) {
	if info.DurationSeconds == nil || *info.DurationSeconds <= 0 {
		return 0, 0, errors.New("probe: the video's duration could not be read")
	}
	// Audio or an edit list can run past the last picture.
	seconds := *info.DurationSeconds
	if info.VideoDurationSeconds != nil {
		seconds = min(seconds, *info.VideoDurationSeconds)
	}
	end := int64(math.Ceil(seconds * 1000))
	toMs = min(toMs, end)
	if fromMs >= toMs {
		return 0, 0, ErrSegmentRange
	}
	frameMs := int64(100)
	if info.FPS != nil && *info.FPS > 0 {
		frameMs = int64(math.Ceil(1000 / *info.FPS))
	}
	startMs = min(fromMs, max(0, end-frameMs-1))
	return startMs, toMs - startMs, nil
}

// ExtractSegment encodes [fromMs, toMs) of the video at path into out, which
// the caller owns (and removes on error). Times past the end are clamped;
// vfPrefix is the display transform. The first frame is the first one at or
// after fromMs, as for a single extracted frame. The caller must already have
// opened path through storage.Guard. Returns ErrToolUnavailable without ffmpeg
// or ffprobe, ErrNoVideoStream for a file with no picture and ErrSegmentRange
// for a range without one. The subprocesses are killed when ctx ends.
func (p *Prober) ExtractSegment(ctx context.Context, path, out string, fromMs, toMs int64, quality SegmentQuality, vfPrefix []string) error {
	if !p.HasFFmpeg() {
		return fmt.Errorf("%w: ffmpeg", ErrToolUnavailable)
	}
	info, err := p.probeStreams(ctx, path)
	if err != nil {
		return err
	}
	if info.VideoCodec == "" {
		return fmt.Errorf("%w: %s", ErrNoVideoStream, path)
	}
	startMs, durMs, err := clampSegment(info, fromMs, toMs)
	if err != nil {
		return err
	}

	cmd := p.command(ctx, p.ffmpegPath, segmentArgs(path, out, startMs, durMs, quality, vfPrefix)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("probe: ffmpeg %s: %w", path, ctxErr)
		}
		return fmt.Errorf("probe: ffmpeg segment %s: %w (stderr: %s)", path, err, stderr.String())
	}
	// ffmpeg succeeds without writing a video track when no frame falls in the
	// range, as in a gap of a variable-frame-rate clip.
	written, err := p.probeStreams(ctx, out)
	if err != nil {
		return err
	}
	if written.VideoCodec == "" {
		return ErrSegmentRange
	}
	return nil
}
