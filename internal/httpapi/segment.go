package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

const (
	// segmentConcurrency is how many segments are encoded at once across the
	// server, apart from the frame tools' own limit.
	segmentConcurrency = 2
	// segmentTimeout bounds waiting for a slot plus encoding.
	segmentTimeout = 5 * time.Minute
	// segmentResponseMargin leaves time to write an error after the bound.
	segmentResponseMargin = 15 * time.Second
	// maxSegmentMs is the longest range one request may ask for.
	maxSegmentMs = 120_000
	// segmentTempPattern names the temp files in thumbs.Cache.SegmentDir.
	segmentTempPattern = "segment-*.mp4"
)

// isSegmentAPI reports a read of GET /api/v1/assets/{id}/segment.
func isSegmentAPI(method, path string) bool {
	if method != http.MethodGet && method != http.MethodHead {
		return false
	}
	rest, ok := strings.CutPrefix(path, "/api/v1/assets/")
	id, tail, _ := strings.Cut(rest, "/")
	return ok && id != "" && tail == "segment"
}

type segmentRequest struct {
	fromMs, toMs int64
	quality      probe.SegmentQuality
}

func parseSegmentRequest(q url.Values) (segmentRequest, error) {
	var req segmentRequest
	for _, p := range []struct {
		name string
		dst  *int64
	}{{"fromMs", &req.fromMs}, {"toMs", &req.toMs}} {
		v, err := strconv.ParseInt(q.Get(p.name), 10, 64)
		if err != nil || v < 0 {
			return req, fmt.Errorf("%s must be a whole number of milliseconds, zero or more", p.name)
		}
		*p.dst = v
	}
	switch q.Get("quality") {
	case "", "preview":
		req.quality = probe.SegmentPreview
	case "high":
		req.quality = probe.SegmentHigh
	default:
		return req, errors.New("quality must be preview or high")
	}
	if req.toMs <= req.fromMs {
		return req, errors.New("toMs must be greater than fromMs")
	}
	if req.toMs-req.fromMs > maxSegmentMs {
		return req, fmt.Errorf("the range must not be longer than %d seconds", maxSegmentMs/1000)
	}
	return req, nil
}

// handleAssetSegment serves a range of a video as an MP4 encoded for this
// request. It resolves the asset like handleAssetStream and keeps nothing: the
// file is unlinked before its first byte is sent.
func (s *Server) handleAssetSegment(w http.ResponseWriter, r *http.Request) {
	node, ok := s.streamableNode(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !mediatype.IsVideo(node.FileExt) {
		http.Error(w, fmt.Sprintf("segment supports video assets only; asset %d is a %s", node.ID, mediatype.Kind(node.FileExt)), http.StatusUnprocessableEntity)
		return
	}
	req, err := parseSegmentRequest(r.URL.Query())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if s.prober == nil || !s.prober.HasFFmpeg() || !s.prober.HasFFProbe() {
		http.Error(w, "segment is unavailable: ffmpeg and ffprobe are not available on this server", http.StatusNotImplemented)
		return
	}
	if s.thumbs == nil {
		http.Error(w, "segment is unavailable: the cache directory cannot be written", http.StatusServiceUnavailable)
		return
	}

	// The server's own deadlines are far shorter than an encode. An expired
	// read deadline would also cancel r.Context(), as if the client had left.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(clock.Real().Add(segmentTimeout + segmentResponseMargin))

	ctx, cancel := context.WithTimeout(r.Context(), segmentTimeout)
	defer cancel()
	if s.shutdown != nil {
		go func() {
			select {
			case <-s.shutdown:
				cancel()
			case <-ctx.Done():
			}
		}()
	}

	f, err := s.encodeSegment(ctx, node, req)
	if err != nil {
		// A killed subprocess reports its signal, not why it was killed.
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		}
		s.failSegment(w, r, node, err)
		return
	}
	defer func() { _ = f.Close() }()

	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	s.serveFileBody(w, r, "", time.Time{}, f)
}

// encodeSegment waits for a slot and encodes the segment into a temp file,
// which is already unlinked when it is returned. The slot is held until ffmpeg
// has exited and never while the client downloads.
func (s *Server) encodeSegment(ctx context.Context, node sqlcgen.MediaNode, req segmentRequest) (*os.File, error) {
	// Only the node's own file is read, and only if it resolves inside a
	// configured storage location.
	src, err := s.guard.OpenMedia(node.FilePath)
	if err != nil {
		return nil, fmt.Errorf("open source: %w", err)
	}
	_ = src.Close()

	select {
	case s.segmentSlots <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("waiting for a free slot: %w", ctx.Err())
	}
	defer func() { <-s.segmentSlots }()
	// The wait can be long: the file may have moved to the trash, or been
	// replaced by a link to a reserved path, since the first check.
	if src, err = s.guard.OpenMedia(node.FilePath); err != nil {
		return nil, fmt.Errorf("open source: %w", err)
	}
	_ = src.Close()

	vf, err := mcpBackend{s}.frameTransform(ctx, node.ID, node.CameraModel.String)
	if err != nil {
		return nil, err
	}
	dir := s.thumbs.SegmentDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("segment directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, segmentTempPattern)
	if err != nil {
		return nil, fmt.Errorf("segment temp file: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("segment temp file: %w", err)
	}
	if err := s.prober.ExtractSegment(ctx, node.FilePath, tmp.Name(), req.fromMs, req.toMs, req.quality, vf); err != nil {
		return nil, err
	}
	return os.Open(tmp.Name())
}

// removeStaleSegments deletes temp files a killed process left behind. It runs
// before the server takes requests, so no file is in use.
func (s *Server) removeStaleSegments() {
	if s.thumbs == nil {
		return
	}
	entries, err := os.ReadDir(s.thumbs.SegmentDir())
	if err != nil {
		return // not created yet
	}
	for _, entry := range entries {
		if ok, _ := filepath.Match(segmentTempPattern, entry.Name()); !ok {
			continue
		}
		if err := os.Remove(filepath.Join(s.thumbs.SegmentDir(), entry.Name())); err != nil {
			s.log.Warn("segment: remove stale temp file", "err", err)
		}
	}
}

func (s *Server) failSegment(w http.ResponseWriter, r *http.Request, node sqlcgen.MediaNode, err error) {
	var reserved *storage.ErrReservedPath
	switch {
	case r.Context().Err() != nil:
		// The client has left; nobody reads an answer.
	case errors.Is(err, context.DeadlineExceeded):
		http.Error(w, "the segment took too long; ask for a shorter range or quality=preview", http.StatusGatewayTimeout)
	case errors.Is(err, context.Canceled):
		http.Error(w, "the server is shutting down", http.StatusServiceUnavailable)
	case errors.Is(err, fs.ErrNotExist), errors.As(err, &reserved):
		http.NotFound(w, r)
	case errors.Is(err, probe.ErrSegmentRange):
		http.Error(w, "the range holds no picture; request times inside the video", http.StatusBadRequest)
	case errors.Is(err, probe.ErrNoVideoStream):
		http.Error(w, "the file has no video stream", http.StatusUnprocessableEntity)
	default:
		s.log.Warn("segment failed", "nodeID", node.ID, "err", sanitizeForLog(err.Error()))
		http.Error(w, "failed to encode the segment", http.StatusInternalServerError)
	}
}
