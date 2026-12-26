package probe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

type FFProbeResult struct {
	FormatName      string
	DurationSeconds *float64
	// VideoDurationSeconds is the first video stream's own duration, nil when
	// ffprobe reports none ("N/A"). It can be shorter than DurationSeconds
	// when the audio or an edit list runs past the picture.
	VideoDurationSeconds *float64
	SizeBytes            *int64
	VideoCodec           string
	Width, Height        int
	AudioCodec           string
	RawJSON              string

	// Video production fields (#741), all from the first video stream unless
	// noted. Empty / nil / zero means ffprobe did not report the field.

	// FrameRate and AvgFrameRate are ffprobe's r_frame_rate and
	// avg_frame_rate rationals ("30000/1001"); only a valid rational (both
	// sides positive) is kept. FPS is their decimal value, avg_frame_rate
	// preferred (r_frame_rate is the stream's base rate, which a
	// variable-frame-rate phone clip reports as 90000/1 or similar).
	FrameRate    string
	AvgFrameRate string
	FPS          *float64
	// StartTimecode is tags.timecode from the video stream, then any other
	// stream (a QuickTime tmcd data track), then the container.
	StartTimecode string
	// Rotation is the clockwise display rotation in degrees, 0-359: the
	// legacy "rotate" stream tag, or the negated Display Matrix side-data
	// rotation (which is counter-clockwise). Nil when neither is present.
	Rotation       *int
	ColorTransfer  string
	ColorPrimaries string
	ColorSpace     string
	PixFmt         string
	// BitDepth is bits_per_raw_sample, or else derived from PixFmt. 0 when
	// neither tells.
	BitDepth int
	// AudioChannels and AudioSampleRate come from the first audio stream.
	AudioChannels   int
	AudioSampleRate int
	// ColorProfile is the camera-recorded colour profile decoded from a DJI
	// djmd metadata stream ("normal", "hlg", "dlog_m"), or "" when absent or
	// unrecognised.
	ColorProfile string
	// DJIExposure is the clip-level exposure summary decoded from a DJI djmd
	// metadata stream via exiftool -ee3, or nil when absent.
	DJIExposure *DJIExposureSummary
	// DJIExposureErr records a non-fatal failure from reading the optional
	// -ee3 exposure track (e.g. exiftool timeout on a long clip or malformed
	// JSON) so callers can debug-log it without discarding the rest of the
	// FFProbeResult.
	DJIExposureErr error

	hasDJMDStream   bool
	djmdStreamIndex int
}

// node_metadata keys (source 'ffprobe') for the video production fields
// (#741). docs/schema.md "Video production fields" lists them; the web UI
// mirrors them in web/src/lib/videoMetadata.ts.
const (
	FFProbeKeyFPS             = "ffprobe:fps"
	FFProbeKeyFrameRate       = "ffprobe:frame_rate"
	FFProbeKeyAvgFrameRate    = "ffprobe:avg_frame_rate"
	FFProbeKeyStartTimecode   = "ffprobe:start_timecode"
	FFProbeKeyRotation        = "ffprobe:rotation"
	FFProbeKeyColorTransfer   = "ffprobe:color_transfer"
	FFProbeKeyColorPrimaries  = "ffprobe:color_primaries"
	FFProbeKeyColorSpace      = "ffprobe:color_space"
	FFProbeKeyPixFmt          = "ffprobe:pix_fmt"
	FFProbeKeyBitDepth        = "ffprobe:bit_depth"
	FFProbeKeyHDR             = "ffprobe:hdr"
	FFProbeKeyAudioChannels   = "ffprobe:audio_channels"
	FFProbeKeyAudioSampleRate = "ffprobe:audio_sample_rate"
)

// HDR classifications of a video's transfer characteristics (#741), stored
// as node_metadata ffprobe:hdr.
const (
	HDRPQ   = "pq"
	HDRHLG  = "hlg"
	HDRNone = "none"
)

// HDR classifies the video's transfer characteristics: SMPTE ST 2084 is PQ
// (HDR10, Dolby Vision), ARIB STD-B67 is HLG, anything else -- including an
// unreported transfer -- is "none". Empty when the file has no video stream.
func (r *FFProbeResult) HDR() string {
	if r == nil || r.VideoCodec == "" {
		return ""
	}
	switch r.ColorTransfer {
	case "smpte2084":
		return HDRPQ
	case "arib-std-b67":
		return HDRHLG
	default:
		return HDRNone
	}
}

type ffprobeStream struct {
	Index            int         `json:"index"`
	CodecName        string      `json:"codec_name"`
	CodecType        string      `json:"codec_type"`
	CodecTagString   string      `json:"codec_tag_string"`
	Width            int         `json:"width"`
	Height           int         `json:"height"`
	RFrameRate       string      `json:"r_frame_rate"`
	AvgFrameRate     string      `json:"avg_frame_rate"`
	PixFmt           string      `json:"pix_fmt"`
	BitsPerRawSample string      `json:"bits_per_raw_sample"`
	ColorTransfer    string      `json:"color_transfer"`
	ColorPrimaries   string      `json:"color_primaries"`
	ColorSpace       string      `json:"color_space"`
	Duration         string      `json:"duration"`
	Channels         int         `json:"channels"`
	SampleRate       string      `json:"sample_rate"`
	Tags             ffprobeTags `json:"tags"`
	Disposition      struct {
		AttachedPic int `json:"attached_pic"`
	} `json:"disposition"`
	SideDataList []ffprobeSideData `json:"side_data_list"`
}

type ffprobeSideData struct {
	SideDataType string   `json:"side_data_type"`
	Rotation     *float64 `json:"rotation"`
}

type ffprobeOutput struct {
	Streams []ffprobeStream `json:"streams"`
	Format  struct {
		FormatName string      `json:"format_name"`
		Duration   string      `json:"duration"`
		Size       string      `json:"size"`
		Tags       ffprobeTags `json:"tags"`
	} `json:"format"`
}

// ffprobeTags is a stream's or the container's tags. ffprobe prints every
// tag value as a string, but it is decoded loosely so one odd value can
// never fail the whole parse (and lose every other ffprobe field).
type ffprobeTags map[string]any

func (t ffprobeTags) get(key string) string {
	if s, ok := t[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

// probeStreams is FFProbe without the DJI metadata reads, which can take long
// on a big clip.
func (p *Prober) probeStreams(ctx context.Context, path string) (*FFProbeResult, error) {
	if !p.HasFFProbe() {
		return nil, fmt.Errorf("%w: ffprobe", ErrToolUnavailable)
	}

	cmd := p.command(ctx, p.ffprobePath, ffprobeArgs(path)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("probe: ffprobe %s: %w (stderr: %s)", path, err, stderr.String())
	}

	result, err := parseFFProbeJSON(stdout.Bytes())
	if err != nil {
		return nil, fmt.Errorf("probe: parse ffprobe output for %s: %w", path, err)
	}
	return result, nil
}

// FFProbe runs ffprobe against path and parses its JSON output. Same ctx
// contract as Exif.
func (p *Prober) FFProbe(ctx context.Context, path string) (*FFProbeResult, error) {
	result, err := p.probeStreams(ctx, path)
	if err != nil {
		return nil, err
	}
	if result.hasDJMDStream {
		pkt, err := p.readDJMDFirstPacket(ctx, path, result.djmdStreamIndex)
		if err != nil {
			return nil, err
		}
		if len(pkt) > 0 {
			result.ColorProfile = DJIColorProfile(pkt)
		}
		exposure, err := p.readDJIExposure(ctx, path)
		if err != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return nil, err
			}
			result.DJIExposureErr = err
		} else {
			result.DJIExposure = exposure
		}
	}
	return result, nil
}

// parseFFProbeJSON turns ffprobe's -print_format json -show_format
// -show_streams output into an FFProbeResult.
func parseFFProbeJSON(raw []byte) (*FFProbeResult, error) {
	var parsed ffprobeOutput
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}

	result := &FFProbeResult{
		FormatName: parsed.Format.FormatName,
		RawJSON:    string(raw),
	}
	if parsed.Format.Duration != "" {
		if d, err := strconv.ParseFloat(parsed.Format.Duration, 64); err == nil {
			result.DurationSeconds = &d
		}
	}
	if parsed.Format.Size != "" {
		if sz, err := strconv.ParseInt(parsed.Format.Size, 10, 64); err == nil {
			result.SizeBytes = &sz
		}
	}
	videoSeen, audioSeen := false, false
	for _, s := range parsed.Streams {
		if !result.hasDJMDStream && s.CodecTagString == "djmd" {
			result.hasDJMDStream = true
			result.djmdStreamIndex = s.Index
		}
		switch s.CodecType {
		case "video":
			// An attached picture (cover art) is a "video" stream too, with
			// a placeholder 90000/1 rate: never the clip's picture.
			if !videoSeen && s.Disposition.AttachedPic == 0 {
				videoSeen = true
				applyVideoStream(result, s)
			}
		case "audio":
			if !audioSeen {
				audioSeen = true
				result.AudioCodec = s.CodecName
				if s.Channels > 0 {
					result.AudioChannels = s.Channels
				}
				if sr, err := strconv.Atoi(s.SampleRate); err == nil && sr > 0 {
					result.AudioSampleRate = sr
				}
			}
		}
	}
	// A timecode on the video stream wins (set by applyVideoStream); then
	// any other stream's (QuickTime's tmcd data track carries it), then the
	// container's.
	if result.StartTimecode == "" {
		for _, s := range parsed.Streams {
			if tc := s.Tags.get("timecode"); tc != "" {
				result.StartTimecode = tc
				break
			}
		}
	}
	if result.StartTimecode == "" {
		result.StartTimecode = parsed.Format.Tags.get("timecode")
	}

	return result, nil
}

// applyVideoStream copies the first video stream's fields onto result.
func applyVideoStream(result *FFProbeResult, s ffprobeStream) {
	result.VideoCodec = s.CodecName
	result.Width = s.Width
	result.Height = s.Height
	if d, err := strconv.ParseFloat(s.Duration, 64); err == nil && d > 0 {
		result.VideoDurationSeconds = &d
	}

	if validRational(s.RFrameRate) {
		result.FrameRate = s.RFrameRate
	}
	if validRational(s.AvgFrameRate) {
		result.AvgFrameRate = s.AvgFrameRate
	}
	for _, r := range []string{result.AvgFrameRate, result.FrameRate} {
		if f, ok := rationalValue(r); ok && f <= maxPlausibleFPS {
			result.FPS = &f
			break
		}
	}

	result.StartTimecode = s.Tags.get("timecode")
	result.Rotation = streamRotation(s)

	result.ColorTransfer = knownColorValue(s.ColorTransfer)
	result.ColorPrimaries = knownColorValue(s.ColorPrimaries)
	result.ColorSpace = knownColorValue(s.ColorSpace)
	result.PixFmt = s.PixFmt
	if n, err := strconv.Atoi(s.BitsPerRawSample); err == nil && n > 0 {
		result.BitDepth = n
	} else {
		result.BitDepth = pixFmtBitDepth(s.PixFmt)
	}
}

// maxPlausibleFPS bounds the decimal frame rate: a timebase-like rate such
// as a variable-frame-rate stream's r_frame_rate of 90000/1 is not a frame
// rate (high-speed cameras top out around 1000 fps).
const maxPlausibleFPS = 1000

// knownColorValue drops the placeholders ffprobe prints for an unset colour
// property, so they are not stored as if they were a value.
func knownColorValue(v string) string {
	switch v {
	case "", "unknown", "unspecified", "reserved":
		return ""
	}
	return v
}

// validRational reports whether r is "num/den" with both sides positive
// integers. ffprobe reports "0/0" for an unknown rate.
func validRational(r string) bool {
	_, ok := rationalValue(r)
	return ok
}

func rationalValue(r string) (float64, bool) {
	num, den, ok := strings.Cut(r, "/")
	if !ok {
		return 0, false
	}
	n, err1 := strconv.ParseInt(num, 10, 64)
	d, err2 := strconv.ParseInt(den, 10, 64)
	if err1 != nil || err2 != nil || n <= 0 || d <= 0 {
		return 0, false
	}
	return float64(n) / float64(d), true
}

// streamRotation reads the clockwise rotation in degrees (0-359): the
// legacy "rotate" tag (clockwise) first, then a Display Matrix side-data
// rotation, which ffprobe reports counter-clockwise (an iPhone portrait clip
// is -90 there and rotate=90 in the tag).
func streamRotation(s ffprobeStream) *int {
	if v := s.Tags.get("rotate"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			deg := normalizeDegrees(f)
			return &deg
		}
	}
	for _, sd := range s.SideDataList {
		if sd.SideDataType == "Display Matrix" && sd.Rotation != nil {
			deg := normalizeDegrees(-*sd.Rotation)
			return &deg
		}
	}
	return nil
}

func normalizeDegrees(f float64) int {
	deg := int(math.Round(f)) % 360
	if deg < 0 {
		deg += 360
	}
	return deg
}

// pixFmtBitDepth derives the per-component bit depth from an ffmpeg pixel
// format name when bits_per_raw_sample is absent (HEVC/ProRes often omit
// it): "yuv420p10le" and "p010le" are 10-bit, a plain planar YUV or NV12
// format is 8-bit. Anything else (packed RGB formats name a whole-pixel
// size) returns 0, unknown.
func pixFmtBitDepth(pixFmt string) int {
	if m := pixFmtDepthRE.FindStringSubmatch(pixFmt); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 9 && n <= 16 {
			return n
		}
		return 0
	}
	switch {
	case strings.HasPrefix(pixFmt, "yuv") && strings.HasSuffix(pixFmt, "p"),
		strings.HasPrefix(pixFmt, "yuvj"),
		pixFmt == "nv12", pixFmt == "nv21", pixFmt == "nv16", pixFmt == "gray":
		return 8
	}
	return 0
}

var pixFmtDepthRE = regexp.MustCompile(`p0?(\d{1,2})(?:le|be)$`)
