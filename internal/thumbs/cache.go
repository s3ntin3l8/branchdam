// Package thumbs generates and caches JPEG thumbnails for media assets.
//
// The cache lives under a configured directory on the app's own /data
// volume, not inside any storage_locations tier, and deliberately does not
// route its writes through storage.Guard -- Guard.Resolve returns
// ErrUnknownLocation for any path outside storage_locations, so routing
// cache writes through it isn't merely unnecessary, it's impossible. The
// cache directory is app state, exactly like branchdam.db, and is the one
// sanctioned os.* write path outside Guard for that reason -- see
// AGENTS.md's Key invariants. Reading the SOURCE media a thumbnail is
// generated from still goes through Guard.OpenRead, since that's a
// storage-location path.
package thumbs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	stddraw "image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"sync"

	_ "golang.org/x/image/bmp"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"

	"github.com/s3ntin3l8/branchdam/internal/decodebudget"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// ErrUnsupported is returned by Generate when path is neither a natively
// decodable image (Go's stdlib image package), a file exiftool can extract a
// decodable embedded preview from, nor a video ffmpeg can extract a
// decodable representative frame from. Distinct from a transient or I/O
// failure. The worker marks the node UNSUPPORTED until it is requeued.
var ErrUnsupported = errors.New("thumbs: no decodable image, embedded preview, or video frame available")

// DefaultMaxEdgePx is the longest-edge target used when Cache is
// constructed with maxEdgePx <= 0.
const DefaultMaxEdgePx = 512

// jpegQuality is the fixed encode quality for generated thumbnails. Not
// configurable: a 512px-longest-edge JPEG is small at any reasonable
// quality, and a single fixed value keeps every cached thumbnail's
// encoding predictable.
const jpegQuality = 80

// Cache generates and stores JPEG thumbnails for media files under a root
// directory on disk, sharded by node UUID so no single directory holds an
// unbounded number of files.
type Cache struct {
	root      string
	lutDir    string
	guard     *storage.Guard
	prober    *probe.Prober
	maxEdgePx int

	lutHashMu sync.Mutex
	lutHashes map[lutHashKey]string
}

func (c *Cache) capabilityFingerprint(version string) string {
	ffmpeg := c.prober != nil && c.prober.HasFFmpeg()
	exiftool := c.prober != nil && c.prober.HasExiftool()
	return fmt.Sprintf("%s;ffmpeg=%t;exiftool=%t", version, ffmpeg, exiftool)
}

// generationVersion is the thumb_version the worker stamps and compares for
// this cache: GenerationVersion plus the max edge, so changing
// thumbnails.maxEdgePx regenerates existing thumbnails. The default edge keeps
// the plain GenerationVersion, which is what rows written before the edge was
// part of the version carry, so upgrading regenerates nothing.
func (c *Cache) generationVersion() string {
	if c.maxEdgePx == DefaultMaxEdgePx {
		return GenerationVersion
	}
	return fmt.Sprintf("%s;edge=%d", GenerationVersion, c.maxEdgePx)
}

// New returns a Cache rooted at root, reading source media through guard
// and falling back to RAW preview extraction via prober. maxEdgePx <= 0
// uses DefaultMaxEdgePx.
func New(root string, guard *storage.Guard, prober *probe.Prober, maxEdgePx int) *Cache {
	if maxEdgePx <= 0 {
		maxEdgePx = DefaultMaxEdgePx
	}
	return &Cache{root: root, guard: guard, prober: prober, maxEdgePx: maxEdgePx}
}

// Path returns the on-disk path a thumbnail for nodeUUID lives at, whether
// or not it currently exists.
func (c *Cache) Path(nodeUUID string) string {
	return filepath.Join(c.shardDir(nodeUUID), nodeUUID+".jpg")
}

// shardDir returns the two-level shard directory for nodeUUID
// (<uuid[0:2]>/<uuid[2:4]>), keeping any one directory small. node_uuid is
// always a 36-character UUIDv7 in practice; the short-uuid fallback below
// only exists so a malformed value degrades to a shared flat directory
// instead of panicking on a slice out of range.
func (c *Cache) shardDir(nodeUUID string) string {
	if len(nodeUUID) < 4 {
		return filepath.Join(c.root, "short")
	}
	return filepath.Join(c.root, nodeUUID[0:2], nodeUUID[2:4])
}

// Generate produces a thumbnail JPEG for the media file at filePath. For still
// images it tries direct decoding (via guard.OpenMedia) first and falls back to
// prober.ExtractPreviewImage for formats Go's stdlib image package can't
// handle (e.g. camera RAW). Video files skip both still-image paths and always
// use prober.ExtractVideoPosterImage (a single representative frame via ffmpeg).
// Returns ErrUnsupported, not a generic error, when the source opened fine but
// the applicable path yields no decodable image; a source that couldn't be
// opened at all (missing, permission denied) is a real error, distinct from
// ErrUnsupported, since there was nothing to even attempt extraction against.
func (c *Cache) Generate(ctx context.Context, filePath string) ([]byte, error) {
	return c.GenerateForColor(ctx, filePath, "", "", "")
}

// GenerateForColor produces a thumbnail JPEG for filePath, applying any
// display transform required for colorProfile (internal:color_profile) and
// hdr (ffprobe:hdr) when extracting a video poster frame. camera is the
// node's camera_model: a LUT stored for that camera wins over the profile's
// default.
func (c *Cache) GenerateForColor(ctx context.Context, filePath, colorProfile, hdr, camera string) ([]byte, error) {
	// Scale before rotating: 90-degree rotations and flips commute with
	// scaleToMaxEdge, so rotating the thumbnail-sized image avoids allocating
	// a full-resolution rotated buffer. Clamping to sqrt(MaxOrientationPixels)
	// guarantees w*h <= MaxOrientationPixels even if maxEdgePx is configured
	// higher, so ApplyOrientation never skips rotation.
	targetEdge := min(c.maxEdgePx, int(math.Sqrt(float64(probe.MaxOrientationPixels))))
	use := decodebudget.Use{MaxEdge: targetEdge}

	img, orientation, share, err := c.decodeStillRaw(ctx, filePath, use)
	// share is reassigned for a video, so release whatever it ends up as.
	defer func() { share.Release() }()
	if err != nil {
		if !errors.Is(err, ErrUnsupported) || !mediatype.IsVideo(filepath.Ext(filePath)) {
			return nil, err
		}
		vf := probe.DisplayTransform(colorProfile, hdr, c.lutPath(colorProfile, camera))
		img, share, err = c.extractVideoPoster(ctx, filePath, vf, use)
		if err != nil {
			return nil, err
		}
		orientation = 0
	}

	scaled := probe.ApplyOrientation(scaleToMaxEdge(img, targetEdge), orientation)

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, scaled, &jpeg.Options{Quality: jpegQuality}); err != nil {
		return nil, fmt.Errorf("thumbs: encode jpeg: %w", err)
	}
	return buf.Bytes(), nil
}

// Frame decodes the still image at filePath through the same paths as
// Generate (Go's decoders, then an exiftool-extracted embedded preview for
// RAW, or ffmpeg for HEIC/HEIF) without caching. The result is full size and
// unrotated, with its EXIF orientation: Still.Oriented gives the upright
// image at the size a consumer needs. Used by internal/faces,
// internal/smartsearch and internal/ocr, which need more pixels than a
// thumbnail. Returns ErrUnsupported when nothing decodes. Videos are not
// handled here.
//
// maxEdgePx is the longest edge the caller will ask Oriented for, which sizes
// the decode's budget share. The Still holds that share until Release.
func (c *Cache) Frame(ctx context.Context, filePath string, maxEdgePx int) (Still, error) {
	img, orientation, share, err := c.decodeStillRaw(ctx, filePath, decodebudget.Use{MaxEdge: maxEdgePx})
	if err != nil {
		return Still{}, err
	}
	return Still{Image: img, Orientation: orientation, share: share}, nil
}

func (c *Cache) decodeStillRaw(ctx context.Context, filePath string, use decodebudget.Use) (image.Image, int, *decodebudget.Share, error) {
	f, err := c.guard.OpenMedia(filePath)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("thumbs: open source: %w", err)
	}
	if mediatype.IsVideo(filepath.Ext(filePath)) {
		_ = f.Close()
		return nil, 0, nil, ErrUnsupported
	}
	orientation := probe.ReadExifOrientation(f)
	_, seekErr := f.Seek(0, io.SeekStart)
	var (
		img       image.Image
		share     *decodebudget.Share
		decodeErr error
	)
	if seekErr != nil {
		decodeErr = seekErr
	} else {
		img, _, share, decodeErr = probe.DecodeBoundedForPath(ctx, f, filePath, use)
	}
	_ = f.Close()
	if decodeErr == nil {
		return img, orientation, share, nil
	}
	// A cut-off wait for the budget must not turn into ErrUnsupported.
	if err := ctx.Err(); err != nil {
		return nil, 0, nil, fmt.Errorf("thumbs: decode source: %w", err)
	}

	if c.prober == nil {
		return nil, 0, nil, ErrUnsupported
	}
	// Read before the preview is decoded: a slow read must not hold a share.
	if orientation == 0 && c.prober.HasExiftool() && mediatype.IsImage(filepath.Ext(filePath)) {
		if ori, err := c.prober.ExifOrientation(ctx, filePath); err == nil && ori != 0 {
			orientation = ori
		}
	}
	preview, share, pErr := c.prober.ExtractPreviewImage(ctx, filePath, use)
	if errors.Is(pErr, probe.ErrPreviewOverLimit) {
		return nil, 0, nil, fmt.Errorf("%w: %w", ErrUnsupported, pErr)
	}
	if pErr != nil {
		return nil, 0, nil, fmt.Errorf("thumbs: extract preview: %w", pErr)
	}
	if preview != nil {
		return preview, orientation, share, nil
	}
	return nil, 0, nil, ErrUnsupported
}

// ScaleToMaxEdge is scaleToMaxEdge for other packages (internal/faces).
func ScaleToMaxEdge(img image.Image, maxEdgePx int) image.Image {
	return scaleToMaxEdge(img, maxEdgePx)
}

// extractVideoPoster extracts a representative video frame via ffmpeg.
//
// The mediatype.IsVideo gate at Generate's caller matters: thumb_state
// defaults to PENDING for every media_nodes row regardless of file type, and
// there is no upstream filter excluding sidecars, .dam.json manifests, .xmp,
// or any other non-media file from ever reaching Generate. Without that
// gate, every one of those would pay for exiftool's three preview-tag
// attempts AND ffmpeg's two seek attempts just to conclude it has no
// thumbnail -- five subprocess spawns per miss, which scales badly across a
// real DAM tree where non-media files can be a large fraction of scanned
// nodes.
func (c *Cache) extractVideoPoster(ctx context.Context, filePath string, vfPrefix []string, use decodebudget.Use) (image.Image, *decodebudget.Share, error) {
	if c.prober == nil {
		return nil, nil, ErrUnsupported
	}
	poster, share, vErr := c.prober.ExtractVideoPosterImage(ctx, filePath, vfPrefix, use)
	if errors.Is(vErr, probe.ErrPreviewOverLimit) {
		return nil, nil, fmt.Errorf("%w: %w", ErrUnsupported, vErr)
	}
	if vErr != nil {
		// Not expected to be reachable except when ctx itself was
		// cancelled/timed out mid-extraction (ExtractVideoPoster's own
		// doc comment) -- propagated as a real error, not ErrUnsupported,
		// so worker.processOne routes this to the retried FAILED path
		// rather than permanently giving up on a node that just happened
		// to be mid-flight during a shutdown or a slow-storage timeout.
		return nil, nil, fmt.Errorf("thumbs: extract video poster: %w", vErr)
	}
	if poster == nil {
		return nil, nil, ErrUnsupported
	}
	return poster, share, nil
}

// scaleToMaxEdge returns img scaled so its longest edge is maxEdgePx,
// preserving aspect ratio. Returns img unchanged (never upscales) if it is
// already at or under maxEdgePx on both axes.
func scaleToMaxEdge(img image.Image, maxEdgePx int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || (w <= maxEdgePx && h <= maxEdgePx) {
		return img
	}

	var newW, newH int
	if w >= h {
		newW = maxEdgePx
		newH = int(float64(h) * float64(maxEdgePx) / float64(w))
	} else {
		newH = maxEdgePx
		newW = int(float64(w) * float64(maxEdgePx) / float64(h))
	}
	if newW < 1 {
		newW = 1
	}
	if newH < 1 {
		newH = 1
	}

	dst := image.NewRGBA(image.Rect(0, 0, newW, newH))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, b, stddraw.Over, nil)
	return dst
}

// Write atomically stores data as the thumbnail for nodeUUID: written to a
// temp file in the destination shard directory, then renamed into place,
// so a concurrent reader (Path) never observes a partially-written file.
func (c *Cache) Write(nodeUUID string, data []byte) error {
	dir := c.shardDir(nodeUUID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("thumbs: mkdir shard dir: %w", err)
	}

	tmp, err := os.CreateTemp(dir, nodeUUID+".*.tmp")
	if err != nil {
		return fmt.Errorf("thumbs: create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("thumbs: write temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("thumbs: close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, c.Path(nodeUUID)); err != nil {
		return fmt.Errorf("thumbs: rename into place: %w", err)
	}
	renamed = true
	return nil
}

// Delete removes nodeUUID's cached thumbnail and preview clip, if any. A
// missing file is not an error: Delete's contract is "both are gone after
// this call," which already holds if they never existed.
func (c *Cache) Delete(nodeUUID string) error {
	var errs []error
	for _, p := range []string{c.Path(nodeUUID), c.ClipPath(nodeUUID)} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			errs = append(errs, fmt.Errorf("thumbs: delete: %w", err))
		}
	}
	return errors.Join(errs...)
}
