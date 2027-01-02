package probe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"

	"github.com/s3ntin3l8/branchdam/internal/decodebudget"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// ExtractPreviewJPEG extracts a decodable embedded preview image from path
// via exiftool, trying -PreviewImage, then -JpgFromRaw, then -ThumbnailImage
// in order and returning the bytes of the first one that both produces
// output and decodes successfully via Go's standard image library (a tag
// can be present but corrupt or empty for a given camera/format, so a
// decode failure falls through to the next tag rather than returning bad
// bytes; so does a preview over MaxDecodePixels or MaxToolOutputBytes).
// A HEIC/HEIF file with none of those is decoded by ffmpeg instead (see
// extractHEICStill).
// Returns nil, nil -- not an error -- when the tools are unavailable or
// yield no decodable image; that is the normal case for a file with no
// embedded preview, not a failure.
func (p *Prober) ExtractPreviewJPEG(ctx context.Context, path string) ([]byte, error) {
	preview, _, share, err := p.extractPreview(ctx, path, decodebudget.Use{})
	share.Release()
	if errors.Is(err, ErrPreviewOverLimit) {
		return nil, nil
	}
	return preview, err
}

// ExtractPreviewImage is ExtractPreviewJPEG returning the decoded image, so
// callers that need the pixels do not decode the preview a second time.
// Returns nil, nil when there is no usable preview, and ErrPreviewOverLimit
// when the only previews found exceed a limit. The image holds a share of the
// decode budget: release it once the image and anything scaled from it at
// full size are gone, and before decoding anything else.
func (p *Prober) ExtractPreviewImage(ctx context.Context, path string, use decodebudget.Use) (image.Image, *decodebudget.Share, error) {
	_, img, share, err := p.extractPreview(ctx, path, use)
	return img, share, err
}

func (p *Prober) extractPreview(ctx context.Context, path string, use decodebudget.Use) ([]byte, image.Image, *decodebudget.Share, error) {
	var overLimit error
	if p.HasExiftool() {
		for _, argsFn := range []func(string) []string{previewImageArgs, jpgFromRawArgs, thumbnailImageArgs} {
			response, err := p.readExiftool(ctx, argsFn(path))
			if errors.Is(err, ErrExiftoolOutputTooLarge) {
				overLimit = ErrPreviewOverLimit
				continue
			}
			if err != nil {
				return nil, nil, nil, fmt.Errorf("probe: exiftool preview %s: %w", path, err)
			}
			if response.status != 0 || len(response.stdout) == 0 {
				continue
			}
			img, _, share, err := DecodeBounded(ctx, bytes.NewReader(response.stdout), use)
			if err != nil {
				// A wait for the budget that was cut off is not an
				// undecodable preview.
				if ctxErr := ctx.Err(); ctxErr != nil {
					return nil, nil, nil, fmt.Errorf("probe: preview %s: %w", path, ctxErr)
				}
				if errors.Is(err, ErrImageTooLarge) {
					overLimit = ErrPreviewOverLimit
				}
				continue
			}
			return response.stdout, img, share, nil
		}
	}
	if p.HasFFmpeg() && mediatype.IsHEIC(filepath.Ext(path)) {
		still, img, share, err := p.extractHEICStill(ctx, path, use)
		if err != nil || img != nil {
			return still, img, share, err
		}
	}
	return nil, nil, nil, overLimit
}

// extractHEICStill decodes a HEIC/HEIF still through ffmpeg, which stitches
// the HEVC tile grid an iPhone stores; such a file carries no JPEG preview.
// The pixels come back unrotated, so the caller applies the EXIF orientation
// as for any other preview. Returns nil, nil, nil when ffmpeg cannot decode
// the file.
func (p *Prober) extractHEICStill(ctx context.Context, path string, use decodebudget.Use) ([]byte, image.Image, *decodebudget.Share, error) {
	still, err := p.runFFmpegImage(ctx, path, heicStillArgs(path))
	if err != nil || len(still) == 0 {
		return nil, nil, nil, err
	}
	img, _, share, err := DecodeBounded(ctx, bytes.NewReader(still), use)
	if errors.Is(err, ErrImageTooLarge) {
		return nil, nil, nil, ErrPreviewOverLimit
	}
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, nil, nil, fmt.Errorf("probe: still %s: %w", path, ctxErr)
		}
		return nil, nil, nil, nil //nolint:nilerr // an undecodable still means no preview
	}
	return still, img, share, nil
}

// heicStillArgs builds ffmpeg's argv for one full-size JPEG of a HEIC/HEIF
// still. -noautorotate covers a single-image file only: ffmpeg 9 rotates a
// tile grid under a separate per-stream-group option, so the first few
// groups (the picture and any auxiliary grids) are switched off as well. An
// index with no group is ignored with a warning.
func heicStillArgs(path string) []string {
	return []string{
		"-y", "-nostdin", "-v", "error",
		"-noautorotate",
		"-noautorotate:g:0", "-noautorotate:g:1", "-noautorotate:g:2", "-noautorotate:g:3",
		"-i", path,
		"-frames:v", "1",
		"-q:v", "2",
		"-f", "image2pipe",
		"-vcodec", "mjpeg",
		"pipe:1",
	}
}

// ExtractVideoFrame extracts the frame at seekSeconds from the video at path
// as a JPEG (internal/faces samples several per clip). It uses the same
// argv shape as the poster frame: input-side seek, one frame, MJPEG on
// stdout, never touching the source. Returns nil, nil when ffmpeg is
// missing or produced nothing at that time (past the end, an undecodable
// codec); a ctx cancellation is returned as an error.
func (p *Prober) ExtractVideoFrame(ctx context.Context, path string, seekSeconds float64) ([]byte, error) {
	return p.ExtractVideoFrameWithTransform(ctx, path, seekSeconds, nil)
}

// ExtractScaledVideoFrame is ExtractVideoFrame with ffmpeg scaling the frame
// so its longest edge is at most maxEdge pixels, never upscaling, so a
// caller that only needs a model-sized frame never decodes the source size.
// maxEdge <= 0 keeps the source size.
func (p *Prober) ExtractScaledVideoFrame(ctx context.Context, path string, seekSeconds float64, maxEdge int) ([]byte, error) {
	return p.ExtractVideoFrameWithTransform(ctx, path, seekSeconds, scaledFilters(nil, maxEdge))
}

// scaledFilters is vfPrefix followed by the filter that bounds the longest
// edge to maxEdge. The display transform stays first: it is defined on the
// source pixels. maxEdge <= 0 adds nothing; 1 is treated as 2, because -2
// would make the other edge of an edge-1 frame 0 pixels and ffmpeg fails.
func scaledFilters(vfPrefix []string, maxEdge int) []string {
	if maxEdge <= 0 {
		return vfPrefix
	}
	n := strconv.Itoa(max(maxEdge, 2))
	return append(slices.Clone(vfPrefix),
		// A frame already within the limit keeps iw x ih: -2 alone would
		// round an odd short edge up.
		"scale='if(gt(max(iw,ih),"+n+"),if(gt(iw,ih),"+n+",-2),iw)':'if(gt(max(iw,ih),"+n+"),if(gt(iw,ih),-2,"+n+"),ih)'")
}

// ExtractVideoFrameWithTransform is ExtractVideoFrame with the display
// transform (see DisplayTransform) applied as a leading filter, so log and
// HDR footage comes out the way the poster path renders it. A nil or empty
// vfPrefix behaves exactly like ExtractVideoFrame. The ffmpeg process is
// killed when ctx ends.
func (p *Prober) ExtractVideoFrameWithTransform(ctx context.Context, path string, seekSeconds float64, vfPrefix []string) ([]byte, error) {
	if !p.HasFFmpeg() {
		return nil, nil
	}
	if seekSeconds < 0 {
		seekSeconds = 0
	}
	frame, err := p.runFrame(ctx, path, strconv.FormatFloat(seekSeconds, 'f', 3, 64), vfPrefix)
	if errors.Is(err, ErrPreviewOverLimit) {
		return nil, nil
	}
	return frame, err
}

// runFrame runs ffmpeg for one JPEG frame of a video; see runFFmpegImage.
func (p *Prober) runFrame(ctx context.Context, path, seek string, vfPrefix []string) ([]byte, error) {
	return p.runFFmpegImage(ctx, path, videoPosterArgs(path, seek, vfPrefix...))
}

// runFFmpegImage runs ffmpeg with args, which write one JPEG to stdout, and
// returns it, or nil when ffmpeg failed. The only errors are a ctx
// cancellation and ErrPreviewOverLimit for output over MaxToolOutputBytes.
func (p *Prober) runFFmpegImage(ctx context.Context, path string, args []string) ([]byte, error) {
	stdout := cappedBuffer{limit: p.maxFrameOutput}
	if stdout.limit <= 0 {
		stdout.limit = MaxToolOutputBytes
	}
	cmd := p.command(ctx, p.ffmpegPath, args...)
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("probe: ffmpeg %s: %w", path, ctxErr)
		}
		if stdout.exceeded {
			return nil, ErrPreviewOverLimit
		}
		return nil, nil
	}
	return stdout.buf.Bytes(), nil
}

// DefaultAudioTempDir is where ExtractAudio writes its scratch WAV files:
// the /data volume the process already owns (thumbnail cache, database), so
// a transcription never leaves a file on a storage-location mount.
const DefaultAudioTempDir = "/data/tmp"

// ExtractAudio decodes path's audio to a mono 16 kHz WAV under dir and
// returns the temporary file's path. dir defaults to DefaultAudioTempDir.
// The caller must remove the returned file when done (success or failure);
// a failed extraction removes its own partial file before returning.
//
// The file at path must already have been opened through storage.Guard by
// the caller (this package never learns about storage locations); ffmpeg
// itself only reads it. ctx bounds the subprocess, so a cancelled scan or
// shutdown kills ffmpeg instead of waiting for a long clip.
func (p *Prober) ExtractAudio(ctx context.Context, path, dir string) (string, error) {
	if !p.HasFFmpeg() {
		return "", fmt.Errorf("%w: ffmpeg", ErrToolUnavailable)
	}
	if dir == "" {
		dir = DefaultAudioTempDir
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("probe: audio temp dir %s: %w", dir, err)
	}
	f, err := os.CreateTemp(dir, "transcribe-*.wav")
	if err != nil {
		return "", fmt.Errorf("probe: audio temp file: %w", err)
	}
	out := f.Name()
	if err := f.Close(); err != nil {
		_ = os.Remove(out)
		return "", fmt.Errorf("probe: audio temp file: %w", err)
	}
	cmd := p.command(ctx, p.ffmpegPath, audioExtractArgs(path, out)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		_ = os.Remove(out)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", fmt.Errorf("probe: ffmpeg %s: %w", path, ctxErr)
		}
		return "", fmt.Errorf("probe: ffmpeg extract audio %s: %w (stderr: %s)", path, err, stderr.String())
	}
	info, err := os.Stat(out)
	if err != nil {
		_ = os.Remove(out)
		return "", fmt.Errorf("probe: extracted audio %s: %w", out, err)
	}
	if info.Size() == 0 {
		_ = os.Remove(out)
		return "", fmt.Errorf("probe: ffmpeg wrote no audio for %s", path)
	}
	return out, nil
}

// ExtractVideoPoster extracts a single representative frame from a video at
// path via ffmpeg, encoded as a JPEG, trying videoPosterSeekOffsets in order
// (one second in, then the very first frame) and returning the bytes of the
// first attempt that both produces output and decodes successfully via Go's
// standard image library -- the same "try a few things, verify decodability,
// fall through" shape as ExtractPreviewJPEG above, and for the same reason: a
// seek target past a very short clip's end (or a corrupt/truncated file)
// yields nothing usable from that attempt without making the file itself an
// error.
//
// Returns nil, nil -- not an error -- when ffmpeg is unavailable or every
// seek attempt genuinely produced nothing usable; that is the normal case
// for a non-video/unreadable file, not a failure. This is a single-frame
// poster image only (#224's stated scope) -- no animated preview or contact
// sheet.
//
// A ctx cancellation or deadline is deliberately NOT folded into that
// nil-nil "nothing usable" case, unlike a plain ffmpeg failure (bad codec,
// truncated file, etc.) -- ctx.Err() is checked after every failed attempt
// and, if set, returned as a real error immediately rather than falling
// through to try the next seek offset (which would fail instantly anyway,
// against an already-dead context) or exhausting the loop silently. This
// matters to internal/thumbs.Cache.Generate's caller: a nil-nil result maps
// to the terminal, never-retried UNSUPPORTED thumb_state, while a real error
// maps to FAILED, which IS retried up to the worker's max-attempts bound --
// a shutdown or slow-storage timeout mid-video (the slowest file type this
// package handles, and thus the most likely to be mid-flight when either
// happens) must land on the latter, not silently and permanently give up on
// that node.
func (p *Prober) ExtractVideoPoster(ctx context.Context, path string) ([]byte, error) {
	return p.ExtractVideoPosterWithTransform(ctx, path, nil)
}

// ExtractVideoPosterWithTransform extracts a single representative frame from
// the video at path, prepending vfPrefix to ffmpeg's -vf chain when non-empty.
func (p *Prober) ExtractVideoPosterWithTransform(ctx context.Context, path string, vfPrefix []string) ([]byte, error) {
	poster, _, share, _, err := p.extractVideoPosterWithSeek(ctx, path, vfPrefix, decodebudget.Use{})
	share.Release()
	if errors.Is(err, ErrPreviewOverLimit) {
		return nil, nil
	}
	return poster, err
}

// ExtractVideoPosterImage is ExtractVideoPosterWithTransform returning the
// decoded frame, so callers that need the pixels do not decode it a second
// time. Returns nil, nil when there is no usable frame, and
// ErrPreviewOverLimit when the only frames found exceed a limit. The share is
// released like ExtractPreviewImage's.
func (p *Prober) ExtractVideoPosterImage(ctx context.Context, path string, vfPrefix []string, use decodebudget.Use) (image.Image, *decodebudget.Share, error) {
	_, img, share, _, err := p.extractVideoPosterWithSeek(ctx, path, vfPrefix, use)
	return img, share, err
}

func (p *Prober) extractVideoPosterWithSeek(ctx context.Context, path string, vfPrefix []string, use decodebudget.Use) ([]byte, image.Image, *decodebudget.Share, string, error) {
	if !p.HasFFmpeg() {
		return nil, nil, nil, "", nil
	}
	var overLimit error
	for _, seek := range videoPosterSeekOffsets {
		frame, err := p.runFrame(ctx, path, seek, vfPrefix)
		if errors.Is(err, ErrPreviewOverLimit) {
			overLimit = err
			continue
		}
		if err != nil {
			return nil, nil, nil, "", err
		}
		if len(frame) == 0 {
			continue
		}
		img, _, share, err := DecodeBounded(ctx, bytes.NewReader(frame), use)
		if err != nil {
			if errors.Is(err, ErrImageTooLarge) {
				overLimit = ErrPreviewOverLimit
			}
			continue
		}
		return frame, img, share, seek, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, nil, nil, "", fmt.Errorf("probe: ffmpeg %s: %w", path, ctxErr)
	}
	return nil, nil, nil, "", overLimit
}

// ExtractVideoPHash computes a perceptual hash for the video at path by
// decoding one representative frame via ffmpeg and running hashing.PerceptualHash.
//
// When durationSeconds is positive, it samples at 10% of the duration (skipping
// black lead-in frames). If that seek yields nothing usable (or
// durationSeconds is nil / <= 0), it falls back to ExtractVideoPoster's seek
// offsets ("1", then "0").
//
// Returns (phash, source, nil) on success where source is "video_frame@<ms>".
// Returns (nil, "", nil) when ffmpeg is unavailable or no frame could be
// decoded. A context cancellation/deadline is returned as an error.
func (p *Prober) ExtractVideoPHash(ctx context.Context, path string, durationSeconds *float64) (*int64, string, error) {
	if !p.HasFFmpeg() {
		return nil, "", nil
	}

	if durationSeconds != nil && *durationSeconds > 0 {
		seekSec := *durationSeconds * 0.10
		frame, err := p.ExtractVideoFrame(ctx, path, seekSec)
		if err != nil {
			return nil, "", err
		}
		ph, ok := hashDecodedJPEG(ctx, frame)
		if err := ctx.Err(); err != nil {
			return nil, "", fmt.Errorf("probe: video phash %s: %w", path, err)
		}
		if ok {
			ms := int64(math.Round(seekSec * 1000))
			return ph, fmt.Sprintf("video_frame@%d", ms), nil
		}
	}

	_, poster, share, seek, err := p.extractVideoPosterWithSeek(ctx, path, nil, decodebudget.Use{PHash: true})
	defer share.Release()
	if err != nil && !errors.Is(err, ErrPreviewOverLimit) {
		return nil, "", err
	}
	if ph, ok := hashFrame(poster); ok {
		var ms int64
		if s, parseErr := strconv.ParseFloat(seek, 64); parseErr == nil {
			ms = int64(math.Round(s * 1000))
		}
		return ph, fmt.Sprintf("video_frame@%d", ms), nil
	}
	return nil, "", nil
}

func hashDecodedJPEG(ctx context.Context, data []byte) (*int64, bool) {
	if len(data) == 0 {
		return nil, false
	}
	img, _, share, err := DecodeBounded(ctx, bytes.NewReader(data), decodebudget.Use{PHash: true})
	if err != nil {
		return nil, false
	}
	defer share.Release()
	return hashFrame(img)
}

func hashFrame(img image.Image) (*int64, bool) {
	if img == nil {
		return nil, false
	}
	// Near-uniform frames (all-black lead-ins, fades, solid title slates)
	// produce zero AC DCT coefficients and therefore the exact same constant
	// perceptual hash regardless of content, causing unrelated clips to match
	// at Hamming distance 0. Reject them so callers fall through to poster
	// offsets or leave phash unset.
	if isNearUniform(img) {
		return nil, false
	}
	hash, err := hashing.PerceptualHash(img)
	if err != nil {
		return nil, false
	}
	return &hash, true
}

// minFrameLuminanceVariance is the minimum sampled luminance variance (on a
// 0-255 scale) required for a video frame to be considered non-uniform.
// Solid/fade frames have variance ~0 (or < 1.0 with JPEG ringing), whereas
// real scenes have variance orders of magnitude higher.
const minFrameLuminanceVariance = 4.0

func isNearUniform(img image.Image) bool {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return true
	}
	stepX := max(1, w/64)
	stepY := max(1, h/64)
	var sum, sumSq float64
	var count int
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		for x := b.Min.X; x < b.Max.X; x += stepX {
			r, g, bl, _ := img.At(x, y).RGBA()
			// RGBA() returns 16-bit premultiplied values [0, 65535]; shift to [0, 255].
			lum := 0.299*float64(r>>8) + 0.587*float64(g>>8) + 0.114*float64(bl>>8)
			sum += lum
			sumSq += lum * lum
			count++
		}
	}
	if count == 0 {
		return true
	}
	mean := sum / float64(count)
	variance := sumSq/float64(count) - mean*mean
	return variance < minFrameLuminanceVariance
}

// ExtractPHash attempts to compute a perceptual hash (pHash) for path.
// It first attempts direct image decoding using Go's standard image library.
// If direct decoding fails (e.g. for camera RAW files like .ARW, .CR2, .NEF, .DNG),
// it falls back to ExtractPreviewJPEG and computes pHash over the decoded
// preview image. Returns nil, nil if the file is not an image or if pHash
// extraction is unsupported.
//
// Note: prior to the ExtractPreviewJPEG extraction (lifted out for reuse by
// internal/thumbs), a failed hash computation after a successful decode
// would try the next exiftool tag; it no longer does, since retrying a
// different tag to work around a hashing-library failure on an already
// -- successfully decoded image is not something a shared preview extractor
// should encode. hashing.PerceptualHash failing on a validly decoded image
// is not observed in practice.
func (p *Prober) ExtractPHash(ctx context.Context, path string) (*int64, error) {
	return p.ExtractPHashWithOrientation(ctx, path, 0)
}

// ExtractPHashWithOrientation is ExtractPHash using a caller-supplied EXIF
// orientation (1-8) so callers that already ran Exif do not spawn a second
// exiftool process. Pass 0 when orientation is unknown.
func (p *Prober) ExtractPHashWithOrientation(ctx context.Context, path string, orientation int) (*int64, error) {
	ph, err := p.decodeFileAndHash(ctx, path, orientation)
	if err == nil {
		return ph, nil
	}
	var unknown *storage.ErrUnknownLocation
	if errors.Is(err, ErrNoGuard) || errors.As(err, &unknown) {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("probe: phash %s: %w", path, err)
	}

	// Read before the preview is decoded: a slow read must not hold a share.
	if orientation == 0 && p.HasExiftool() && mediatype.IsImage(filepath.Ext(path)) {
		if ori, err := p.ExifOrientation(ctx, path); err == nil && ori != 0 {
			orientation = ori
		}
	}
	img, share, err := p.ExtractPreviewImage(ctx, path, decodebudget.Use{PHash: true})
	defer share.Release()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, fmt.Errorf("probe: phash %s: %w", path, ctxErr)
	}
	if err != nil || img == nil {
		return nil, nil //nolint:nilerr // the perceptual hash is optional
	}
	img = orientForPHash(img, orientation)
	hash, err := hashing.PerceptualHash(img)
	if err != nil {
		return nil, nil //nolint:nilerr // the perceptual hash is optional
	}
	return &hash, nil
}

func (p *Prober) decodeFileAndHash(ctx context.Context, path string, orientation int) (*int64, error) {
	f, err := p.openRead(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	if orientation == 0 {
		orientation = ReadExifOrientation(f)
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
	}

	img, _, share, err := DecodeBoundedForPath(ctx, f, path, decodebudget.Use{PHash: true})
	if err != nil {
		return nil, err
	}
	defer share.Release()
	img = orientForPHash(img, orientation)
	hash, err := hashing.PerceptualHash(img)
	if err != nil {
		return nil, err
	}
	return &hash, nil
}

// MaxDecodePixels caps the decoded size of an image the server will
// rasterize (~150 megapixels; a 100MP medium-format RAW-derived JPEG fits).
// A tiny file can declare enormous dimensions, and image.Decode would
// allocate width*height*4 bytes for it.
const MaxDecodePixels = 150_000_000

// ErrImageTooLarge is returned by DecodeBounded when the declared dimensions
// exceed MaxDecodePixels.
var ErrImageTooLarge = errors.New("probe: image dimensions exceed decode limit")

// ErrPreviewOverLimit reports that a file's embedded previews or video frames
// were refused because they exceed MaxDecodePixels or MaxToolOutputBytes.
var ErrPreviewOverLimit = errors.New("probe: preview exceeds decode or size limit")

// errRawTIFF is returned internally by decodeBounded when a camera RAW filename
// has a TIFF header, so callers fall back to ExtractPreviewJPEG instead of
// decoding an uncompressed CFA mosaic.
var errRawTIFF = errors.New("probe: skipping native TIFF decode for camera RAW file")

// DecodeBounded is image.Decode that first reads only the header
// (image.DecodeConfig) and refuses images over MaxDecodePixels, so a
// decompression bomb never reaches the allocating decode. Before allocating it
// takes a share of the process's decode budget, sized from the header and use,
// waiting if need be; the caller releases the share once the image is gone,
// and must not hold one already (internal/decodebudget). On error no share is
// held.
func DecodeBounded(ctx context.Context, r io.ReadSeeker, use decodebudget.Use) (image.Image, string, *decodebudget.Share, error) {
	return decodeBounded(ctx, r, true, use)
}

// DecodeBoundedForPath is DecodeBounded that also refuses native TIFF decoding
// for camera RAW extensions (mediatype.IsRaw), preventing uncompressed DNG/RAW
// IFD0 mosaics from bypassing embedded-preview extraction.
func DecodeBoundedForPath(ctx context.Context, r io.ReadSeeker, path string, use decodebudget.Use) (image.Image, string, *decodebudget.Share, error) {
	return decodeBounded(ctx, r, !mediatype.IsRaw(filepath.Ext(path)), use)
}

func decodeBounded(ctx context.Context, r io.ReadSeeker, allowRawTIFF bool, use decodebudget.Use) (image.Image, string, *decodebudget.Share, error) {
	cfg, format, err := image.DecodeConfig(r)
	if err != nil {
		return nil, "", nil, err
	}
	if !allowRawTIFF && format == "tiff" {
		return nil, "", nil, errRawTIFF
	}
	if int64(cfg.Width)*int64(cfg.Height) > MaxDecodePixels {
		return nil, "", nil, ErrImageTooLarge
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, "", nil, err
	}
	var frame decodebudget.JPEGFrame
	if format == "jpeg" {
		frame = decodebudget.ReadJPEGFrame(r)
		if _, err := r.Seek(0, io.SeekStart); err != nil {
			return nil, "", nil, err
		}
	}
	cost := decodebudget.Cost(cfg, use, frame)
	// An encoded image already in memory (a preview, a frame) is held too.
	if buffered, ok := r.(*bytes.Reader); ok {
		cost += buffered.Size()
	}
	share, err := decodebudget.Default().Acquire(ctx, cost)
	if err != nil {
		return nil, "", nil, fmt.Errorf("probe: waiting for decode budget: %w", err)
	}
	// Deferred, so a decoder that panics on a malformed file (the HTTP
	// server recovers) does not keep the share for good.
	decoded := false
	defer func() {
		if !decoded {
			share.Release()
		}
	}()
	img, format, err := image.Decode(r)
	if err != nil {
		return nil, "", nil, err
	}
	decoded = true
	return img, format, share, nil
}
