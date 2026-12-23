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
	// viewFramesConcurrency is how many contact sheets are built at once
	// across the server; each one runs a single ffmpeg at a time.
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

// viewFramesSlots is the server-wide semaphore of contact sheets in flight.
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
	deadline, ok := ctx.Value(viewFramesDeadlineKey{}).(time.Time)
	if !ok {
		deadline = clock.Real().Add(viewFramesTimeout)
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	result, err := b.viewFrames(ctx, in)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return mcp.FramesResult{}, fmt.Errorf("view_frames timed out: ask for fewer frames or a shorter range: %w", ctx.Err())
	}
	return result, err
}

func (b mcpBackend) viewFrames(ctx context.Context, in mcp.ViewFramesInput) (mcp.FramesResult, error) {
	if _, err := b.s.handleGetAsset(ctx, &AssetPathInput{ID: in.ID}); err != nil {
		return mcp.FramesResult{}, err
	}
	node, err := b.s.db.Reader.GetMediaNodeByID(ctx, in.ID)
	if err != nil {
		return mcp.FramesResult{}, fmt.Errorf("get asset: %w", err)
	}
	if !mediatype.IsVideo(node.FileExt) {
		return mcp.FramesResult{}, fmt.Errorf("view_frames supports video assets only; asset %d is a %s", in.ID, mediatype.Kind(node.FileExt))
	}
	// Reject a malformed request before queueing for a slot; the range
	// defaults depend on the duration, so validate shape with a long stand-in.
	if _, err := planFrameTimes(in, viewFramesShapeDurMs); err != nil {
		return mcp.FramesResult{}, err
	}
	if b.s.guard == nil || b.s.prober == nil || !b.s.prober.HasFFmpeg() || !b.s.prober.HasFFProbe() {
		return mcp.FramesResult{}, errors.New("view_frames is unavailable: ffmpeg and ffprobe are not available on this server")
	}
	// Only the node's own file is ever read, and only if it resolves inside a
	// configured storage location.
	f, err := b.s.guard.OpenMedia(node.FilePath)
	if err != nil {
		return mcp.FramesResult{}, fmt.Errorf("the video file cannot be read: %w", err)
	}
	_ = f.Close()

	select {
	case viewFramesSlots <- struct{}{}:
		defer func() { <-viewFramesSlots }()
	case <-ctx.Done():
		return mcp.FramesResult{}, fmt.Errorf("view_frames: waiting for a free slot: %w", ctx.Err())
	}

	info, err := b.s.prober.FFProbe(ctx, node.FilePath)
	if err != nil || info == nil || info.DurationSeconds == nil || *info.DurationSeconds <= 0 {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return mcp.FramesResult{}, fmt.Errorf("view_frames: reading the duration: %w", ctxErr)
		}
		return mcp.FramesResult{}, errors.New("the clip's duration could not be read")
	}
	// The picture's own length bounds the seeks: a longer audio track or edit
	// list makes the container duration run past the last video frame.
	durSec := *info.DurationSeconds
	if info.VideoDurationSeconds != nil && *info.VideoDurationSeconds < durSec {
		durSec = *info.VideoDurationSeconds
	}
	durMs := int64(durSec * 1000)
	times, err := planFrameTimes(in, durMs)
	if err != nil {
		return mcp.FramesResult{}, err
	}

	vf, err := b.frameTransform(ctx, node.ID, node.CameraModel.String)
	if err != nil {
		return mcp.FramesResult{}, err
	}
	// Match the sheet's geometry without upscaling small inputs. Scale
	// after the display transform, before encoding the frame as JPEG.
	vf = append(vf, fmt.Sprintf("scale='max(1,min(min(iw,%[1]d),trunc(iw*%[1]d/ih)))':'max(1,min(min(ih,%[1]d),trunc(ih*%[1]d/iw)))'", thumbs.SheetCellMaxEdge))

	// One frame interval, from the stream's frame rate: a seek into the last
	// interval of a clip can land past the last decodable frame, where ffmpeg
	// writes nothing.
	intervalMs := int64(viewFramesDefaultIntervalMs)
	if info.FPS != nil && *info.FPS > 0 {
		intervalMs = min(max(int64(1000 / *info.FPS), 1), viewFramesMaxIntervalMs)
	}
	lastSeekMs := max(0, durMs-intervalMs)

	var frames []thumbs.SheetFrame
	var missed []int64
	for _, ms := range times {
		seekMs := min(ms, lastSeekMs)
		var img image.Image
		for attempt := 0; attempt <= viewFramesSeekRetries && img == nil; attempt++ {
			data, err := b.s.prober.ExtractVideoFrameWithTransform(ctx, node.FilePath, float64(seekMs)/1000, vf)
			if err != nil {
				return mcp.FramesResult{}, fmt.Errorf("view_frames: extracting frames: %w", err)
			}
			if len(data) > 0 {
				decoded, _, derr := probe.DecodeBounded(bytes.NewReader(data))
				if derr == nil {
					img = decoded
					break
				}
				if errors.Is(derr, probe.ErrImageTooLarge) {
					break // an earlier frame has the same size
				}
			}
			if seekMs == 0 {
				break
			}
			seekMs = max(0, seekMs-intervalMs)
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
