package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"slices"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/decodebudget"
	"github.com/s3ntin3l8/branchdam/internal/mcp"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

const (
	// viewFramesTimeout bounds one view_frames call, queueing for a slot
	// included.
	viewFramesTimeout = 60 * time.Second
	// mcpResponseMargin reserves time to encode and write a result after
	// the tool budget ends.
	mcpResponseMargin = 15 * time.Second
	// viewFramesConcurrency is how many view_frames and get_frame calls
	// read video at once across the server; each one runs a single ffmpeg
	// at a time.
	viewFramesConcurrency = 2
	// viewFramesDefaultIntervalMs is the frame interval assumed when ffprobe
	// reports no frame rate; viewFramesMaxIntervalMs caps a very slow one.
	viewFramesDefaultIntervalMs = 100
	viewFramesMaxIntervalMs     = 1000
	// viewFramesSeekRetries is how many times a seek that yields no frame is
	// retried one frame interval earlier.
	viewFramesSeekRetries = 3
)

// viewFramesShapeDurMs is the stand-in clip length for shape-only validation.
const viewFramesShapeDurMs = int64(1) << 40

// viewFramesSlots is the server-wide semaphore of frame calls in flight,
// shared by view_frames and get_frame.
var viewFramesSlots = make(chan struct{}, viewFramesConcurrency)

// viewFramesDeadlineKey carries the tool cutoff from the /mcp route. Only
// the tool context expires at that cutoff so the transport can send its error.
type viewFramesDeadlineKey struct{}

// planFrameTimes turns a view_frames request into the sorted, de-duplicated
// list of millisecond offsets to extract, clamped to [0, durMs].
func planFrameTimes(in mcp.ViewFramesInput, durMs int64) ([]int64, error) {
	rangeForm := in.FromMs != nil || in.ToMs != nil || in.Count != 0
	var times []int64
	switch {
	case len(in.TimesMs) > 0 && rangeForm:
		return nil, errors.New("give timesMs or fromMs, toMs and count, not both")
	case len(in.TimesMs) > 0:
		if len(in.TimesMs) > mcp.MaxFrames {
			return nil, fmt.Errorf("timesMs has %d entries; at most %d frames per call", len(in.TimesMs), mcp.MaxFrames)
		}
		for _, t := range in.TimesMs {
			if t < 0 {
				return nil, errors.New("timesMs must not be negative")
			}
			times = append(times, t)
		}
	default:
		count := in.Count
		if count == 0 {
			count = mcp.DefaultFrames
		}
		if count < 1 || count > mcp.MaxFrames {
			return nil, fmt.Errorf("count must be between 1 and %d; at most %d frames per call", mcp.MaxFrames, mcp.MaxFrames)
		}
		from, to := int64(0), durMs
		if in.FromMs != nil {
			from = *in.FromMs
		}
		if in.ToMs != nil {
			to = *in.ToMs
		}
		if from < 0 || to < 0 {
			return nil, errors.New("fromMs and toMs must not be negative")
		}
		// An omitted toMs means the end of the clip, so only an explicit one
		// can be out of order; a fromMs past the end clamps below.
		if in.ToMs != nil && from > to {
			return nil, errors.New("fromMs must not be greater than toMs")
		}
		from, to = min(from, durMs), min(to, durMs)
		for i := range count {
			if count == 1 {
				times = append(times, from)
				break
			}
			times = append(times, from+(to-from)*int64(i)/int64(count-1))
		}
	}
	for i, t := range times {
		times[i] = min(t, durMs)
	}
	slices.Sort(times)
	return slices.Compact(times), nil
}

// ViewFrames renders a contact sheet of one video's frames at chosen times.
// The asset resolves through handleGetAsset like view_asset, the path comes
// from the node row alone and is opened through storage.Guard before ffmpeg
// reads it, the same access the face worker uses. At most
// viewFramesConcurrency sheets are built at once; ffmpeg dies with ctx.
func (b mcpBackend) ViewFrames(ctx context.Context, in mcp.ViewFramesInput) (mcp.FramesResult, error) {
	ctx, cancel := frameCallContext(ctx)
	defer cancel()

	result, err := b.viewFrames(ctx, in)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return mcp.FramesResult{}, fmt.Errorf("view_frames timed out: ask for fewer frames or a shorter range: %w", ctx.Err())
	}
	return result, err
}

// frameCallContext bounds one view_frames or get_frame call by the cutoff
// the /mcp route set, queueing for a slot included.
func frameCallContext(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline, ok := ctx.Value(viewFramesDeadlineKey{}).(time.Time)
	if !ok {
		deadline = clock.Real().Add(viewFramesTimeout)
	}
	return context.WithDeadline(ctx, deadline)
}

func (b mcpBackend) viewFrames(ctx context.Context, in mcp.ViewFramesInput) (mcp.FramesResult, error) {
	node, err := b.videoNode(ctx, "view_frames", in.ID)
	if err != nil {
		return mcp.FramesResult{}, err
	}
	// Reject a malformed request before queueing for a slot; the range
	// defaults depend on the duration, so validate shape with a long stand-in.
	if _, err := planFrameTimes(in, viewFramesShapeDurMs); err != nil {
		return mcp.FramesResult{}, err
	}
	clip, release, err := b.openClip(ctx, "view_frames", node)
	if err != nil {
		return mcp.FramesResult{}, err
	}
	defer release()
	times, err := planFrameTimes(in, clip.durMs)
	if err != nil {
		return mcp.FramesResult{}, err
	}
	vf, err := b.clipFilters(ctx, node, thumbs.SheetCellMaxEdge)
	if err != nil {
		return mcp.FramesResult{}, err
	}

	var frames []thumbs.SheetFrame
	var missed []int64
	for _, ms := range times {
		img, _, err := clip.frameAt(ctx, ms, vf)
		if err != nil {
			return mcp.FramesResult{}, fmt.Errorf("view_frames: extracting frames: %w", err)
		}
		if img == nil {
			missed = append(missed, ms)
			continue
		}
		frames = append(frames, thumbs.SheetFrame{Image: img, Ms: ms})
	}
	if len(missed) > 0 {
		// Never shrink the sheet silently: the caller asked for these times.
		return mcp.FramesResult{}, fmt.Errorf("no frame could be decoded at %v ms; request times inside the clip's picture", missed)
	}
	jpegData, err := thumbs.ComposeSheet(frames)
	if err != nil {
		return mcp.FramesResult{}, err
	}
	res := mcp.FramesResult{
		JPEG:    jpegData,
		Columns: min(len(frames), thumbs.SheetMaxColumns),
		Frames:  make([]mcp.FrameCell, len(frames)),
	}
	for i, f := range frames {
		res.Frames[i] = mcp.FrameCell{Index: i, Ms: f.Ms}
	}
	return res, nil
}

// videoNode resolves a frame tool's asset through handleGetAsset like
// view_asset and refuses anything but a video.
func (b mcpBackend) videoNode(ctx context.Context, tool string, id int64) (sqlcgen.MediaNode, error) {
	if _, err := b.s.handleGetAsset(ctx, &AssetPathInput{ID: id}); err != nil {
		return sqlcgen.MediaNode{}, err
	}
	node, err := b.s.db.Reader.GetMediaNodeByID(ctx, id)
	if err != nil {
		return sqlcgen.MediaNode{}, fmt.Errorf("get asset: %w", err)
	}
	if !mediatype.IsVideo(node.FileExt) {
		return sqlcgen.MediaNode{}, fmt.Errorf("%s supports video assets only; asset %d is a %s", tool, id, mediatype.Kind(node.FileExt))
	}
	return node, nil
}

// videoClip is a video opened for frame extraction.
type videoClip struct {
	prober *probe.Prober
	path   string
	// durMs is the picture's duration.
	durMs int64
	// intervalMs is one frame interval.
	intervalMs int64
}

// openClip checks the node's file through storage.Guard, takes one of the
// viewFramesSlots and reads the duration. The path comes from the node row
// alone. The caller must call release once its frames are extracted.
func (b mcpBackend) openClip(ctx context.Context, tool string, node sqlcgen.MediaNode) (clip videoClip, release func(), err error) {
	if b.s.guard == nil || b.s.prober == nil || !b.s.prober.HasFFmpeg() || !b.s.prober.HasFFProbe() {
		return videoClip{}, nil, fmt.Errorf("%s is unavailable: ffmpeg and ffprobe are not available on this server", tool)
	}
	// Only the node's own file is ever read, and only if it resolves inside a
	// configured storage location.
	f, err := b.s.guard.OpenMedia(node.FilePath)
	if err != nil {
		return videoClip{}, nil, fmt.Errorf("the video file cannot be read: %w", err)
	}
	_ = f.Close()

	select {
	case viewFramesSlots <- struct{}{}:
	case <-ctx.Done():
		return videoClip{}, nil, fmt.Errorf("%s: waiting for a free slot: %w", tool, ctx.Err())
	}
	release = func() { <-viewFramesSlots }
	defer func() {
		if err != nil {
			release()
		}
	}()

	info, err := b.s.prober.FFProbe(ctx, node.FilePath)
	if err != nil || info == nil || info.DurationSeconds == nil || *info.DurationSeconds <= 0 {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return videoClip{}, nil, fmt.Errorf("%s: reading the duration: %w", tool, ctxErr)
		}
		return videoClip{}, nil, errors.New("the clip's duration could not be read")
	}
	// The picture's own length bounds the seeks: a longer audio track or edit
	// list makes the container duration run past the last video frame.
	durSec := *info.DurationSeconds
	if info.VideoDurationSeconds != nil && *info.VideoDurationSeconds < durSec {
		durSec = *info.VideoDurationSeconds
	}
	// One frame interval, from the stream's frame rate: a seek into the last
	// interval of a clip can land past the last decodable frame, where ffmpeg
	// writes nothing.
	intervalMs := int64(viewFramesDefaultIntervalMs)
	if info.FPS != nil && *info.FPS > 0 {
		intervalMs = min(max(int64(1000 / *info.FPS), 1), viewFramesMaxIntervalMs)
	}
	return videoClip{prober: b.s.prober, path: node.FilePath, durMs: int64(durSec * 1000), intervalMs: intervalMs}, release, nil
}

// clipFilters is the ffmpeg filter chain for one of the node's frames: the
// display transform, then a downscale to maxEdge on the long edge.
func (b mcpBackend) clipFilters(ctx context.Context, node sqlcgen.MediaNode, maxEdge int) ([]string, error) {
	vf, err := b.frameTransform(ctx, node.ID, node.CameraModel.String)
	if err != nil {
		return nil, err
	}
	// Never upscale small inputs. Scale after the display transform, before
	// encoding the frame as JPEG.
	return append(vf, fmt.Sprintf("scale='max(1,min(min(iw,%[1]d),trunc(iw*%[1]d/ih)))':'max(1,min(min(ih,%[1]d),trunc(ih*%[1]d/iw)))'", maxEdge)), nil
}

// frameAt extracts the frame at ms, stepping back a frame interval at a time
// from the end of the clip until one decodes. It returns the frame and the
// time it was read at, or a nil image when none decodes.
func (c videoClip) frameAt(ctx context.Context, ms int64, vf []string) (image.Image, int64, error) {
	seekMs := min(ms, max(0, c.durMs-c.intervalMs))
	for attempt := 0; attempt <= viewFramesSeekRetries; attempt++ {
		data, err := c.prober.ExtractVideoFrameWithTransform(ctx, c.path, float64(seekMs)/1000, vf)
		if err != nil {
			return nil, 0, err
		}
		if len(data) > 0 {
			decoded, _, share, derr := probe.DecodeBounded(ctx, bytes.NewReader(data), decodebudget.Use{})
			if derr == nil {
				// ffmpeg scaled the frame to the sheet's cell size, and a
				// sheet keeps several: none may hold a share.
				share.Release()
				return decoded, seekMs, nil
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, 0, ctxErr
			}
			if errors.Is(derr, probe.ErrImageTooLarge) {
				break // an earlier frame has the same size
			}
		}
		if seekMs == 0 {
			break
		}
		seekMs = max(0, seekMs-c.intervalMs)
	}
	return nil, 0, nil
}

// frameTransform is the display transform the poster path applies to this
// node's footage (log profile LUT, HDR tone mapping), nil when none applies.
func (b mcpBackend) frameTransform(ctx context.Context, nodeID int64, camera string) ([]string, error) {
	if b.s.thumbs == nil {
		return nil, nil
	}
	value := func(source, key string) (string, error) {
		v, err := b.s.db.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{NodeID: nodeID, Source: source, Key: key})
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return v, err
	}
	profile, err := value("internal", probe.ColorProfileMetadataKey)
	if err != nil {
		return nil, fmt.Errorf("get color profile: %w", err)
	}
	hdr, err := value("ffprobe", "ffprobe:hdr")
	if err != nil {
		return nil, fmt.Errorf("get hdr: %w", err)
	}
	return b.s.thumbs.DisplayTransformFor(profile, hdr, camera), nil
}
