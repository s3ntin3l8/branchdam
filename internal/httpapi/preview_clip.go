package httpapi

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

// handlePreviewClip serves a node's preview clip with range support. Like
// handleThumbnail it is registered on the mux and readable by any
// authenticated browser principal. An ARCHIVED asset's clip is not served, as
// /stream does not serve its original.
func (s *Server) handlePreviewClip(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || s.thumbs == nil {
		http.NotFound(w, r)
		return
	}
	node, err := s.db.Reader.GetMediaNodeByID(r.Context(), id)
	if err != nil || !hasServablePreviewClip(node) || s.reservedCache(node.FilePath) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(s.thumbs.ClipPath(node.NodeUuid))
	if err != nil {
		// As for thumbnails: only a file that is really gone (a restore
		// without the cache directory) is generated again, and only for a
		// live node, which the worker can claim.
		if errors.Is(err, fs.ErrNotExist) && (node.LifecycleState == "ACTIVE" || node.LifecycleState == "HIDDEN") {
			ictx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), thumbnailInvalidateTimeout)
			defer cancel()
			if err := s.db.InTx(ictx, func(q *sqlcgen.Queries) error {
				return q.InvalidatePreviewClip(ictx, node.ID)
			}); err != nil {
				s.log.Warn("preview clip read miss: invalidate failed", "nodeID", node.ID, "err", err)
			}
		}
		http.NotFound(w, r)
		return
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}

	// The ETag changes with the clip version and with every rewrite of the
	// file; no-cache revalidates, so a regenerated clip replaces the old one.
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("ETag", `"`+node.NodeUuid+"-"+node.PreviewClipVersion+"-"+strconv.FormatInt(info.ModTime().UnixNano(), 10)+`"`)
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeContent(w, r, "", info.ModTime(), f)
}

// hasServablePreviewClip is the lifecycle and state rule behind both the
// endpoint and the asset DTO's previewClip field. Both also leave out reserved
// paths (reserved_cache.go).
func hasServablePreviewClip(n sqlcgen.MediaNode) bool {
	return n.PreviewClipState == thumbs.ClipReady && n.LifecycleState != "ARCHIVED"
}

type previewStateCounts struct {
	Pending     int64 `json:"pending"`
	Ready       int64 `json:"ready"`
	Unsupported int64 `json:"unsupported"`
	Failed      int64 `json:"failed"`
}

func (c *previewStateCounts) add(state string, n int64) {
	switch state {
	case thumbs.ClipPending:
		c.Pending = n
	case thumbs.ClipReady:
		c.Ready = n
	case thumbs.ClipUnsupported:
		c.Unsupported = n
	case thumbs.ClipFailed:
		c.Failed = n
	}
}

type ThumbnailStatusOutput struct {
	Body struct {
		Thumbnails   previewStateCounts `json:"thumbnails"`
		PreviewClips previewStateCounts `json:"previewClips"`
		// PreviewClipsEnabled reports whether the preview clip worker runs.
		PreviewClipsEnabled bool `json:"previewClipsEnabled"`
	}
}

// handleThumbnailStatus counts live assets by thumbnail and preview clip
// state. thumb_state and preview_clip_state share their value names.
func (s *Server) handleThumbnailStatus(ctx context.Context, _ *struct{}) (*ThumbnailStatusOutput, error) {
	out := &ThumbnailStatusOutput{}
	if c := s.cfg(); c != nil {
		out.Body.PreviewClipsEnabled = c.Thumbnails.Enabled && c.Thumbnails.PreviewClips
	}
	thumbRows, err := s.db.Reader.CountThumbStates(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("thumbnail status", err)
	}
	for _, r := range thumbRows {
		out.Body.Thumbnails.add(r.State, r.Total)
	}
	clipRows, err := s.db.Reader.CountPreviewClipStates(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("preview clip status", err)
	}
	for _, r := range clipRows {
		out.Body.PreviewClips.add(r.State, r.Total)
	}
	return out, nil
}
