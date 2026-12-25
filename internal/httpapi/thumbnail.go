package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// thumbnailInvalidateTimeout bounds the self-heal write handleThumbnail
// issues on a read miss (see below) -- short because it's a single-row
// UPDATE on the writer's sole connection, not a batch operation.
const thumbnailInvalidateTimeout = 5 * time.Second

// thumbnailSettleSeconds is how long after a node's last write a versioned
// thumbnail URL is still revalidated: updated_at has one-second resolution, so
// a thumbnail written twice in one second keeps its version.
const thumbnailSettleSeconds = 5

// thumbnailCacheControl lets the browser keep the response only when version
// names the node's current thumbnail and can never name another image.
// fileModUnix is the mtime of the cached JPEG being served: the worker writes
// the file before it stamps the row, so a file newer than the row is an image
// the old version must not be stored under.
func thumbnailCacheControl(node sqlcgen.MediaNode, version string, fileModUnix int64) string {
	if thumbnailVersionMatches(node, version) &&
		clock.Unix()-node.UpdatedAt > thumbnailSettleSeconds &&
		fileModUnix <= node.UpdatedAt {
		return "private, max-age=31536000, immutable"
	}
	return "private, no-cache"
}

// handleThumbnail serves a node's cached JPEG thumbnail. Registered
// directly on the mux (see server.go), not through Huma, since a raw
// image/jpeg byte stream doesn't fit Huma's JSON-body response model --
// same reasoning as the SSE handler. Not gated by auth.RequireAdmin (that
// gates mutating methods only), so any authenticated browser principal can
// read it, same as every other GET under /api/v1. A ?v= naming the current
// thumbnail makes the response immutable (thumbnailCacheControl).
func (s *Server) handleThumbnail(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if s.thumbs == nil {
		http.NotFound(w, r)
		return
	}

	node, err := s.db.Reader.GetMediaNodeByID(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.serveThumbnail(w, r, node, r.URL.Query().Get("v"), func() { http.NotFound(w, r) })
}

// handleAgentThumbnail serves the same cached JPEG to a paired device, keyed
// by the node UUID the agent asset list returns. It is a separate route under
// the agent prefix (so only the agent chain authenticates it) and shares
// serveThumbnail with handleThumbnail so both keep identical READY and
// self-heal rules. Only nodes GET /api/v1/agent/assets would list are served.
func (s *Server) handleAgentThumbnail(w http.ResponseWriter, r *http.Request) {
	if p, ok := auth.From(r.Context()); !ok || p.Kind != auth.KindMachine {
		apierr.WriteBody(w, http.StatusForbidden, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required"))
		return
	}
	notFound := func() {
		apierr.WriteBody(w, http.StatusNotFound, apierr.New(http.StatusNotFound, apierr.CodeNotFound, "thumbnail not found"))
	}
	if s.thumbs == nil || s.db == nil || s.db.Reader == nil {
		notFound()
		return
	}
	node, err := s.db.Reader.GetMediaNodeByUUID(r.Context(), r.PathValue("nodeUuid"))
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			s.log.Warn("agent thumbnail: node lookup failed", "err", err)
		}
		notFound()
		return
	}
	listed, err := s.db.Reader.IsAgentListedNode(r.Context(), node.ID)
	if err != nil || listed == 0 || node.ThumbState != "READY" {
		notFound()
		return
	}
	s.serveThumbnail(w, r, node, "", notFound)
}

// serveThumbnail writes node's cached thumbnail, or a 404 when it is not
// READY, its path is reserved, or its cache file is gone (self-healing the latter). Callers have
// already decided the principal may see the node; notFound writes the
// caller's own 404 (plain for the browser route, the agent problem+json
// envelope for the device route). version is the URL's ?v=, "" for a route
// that does not take one.
func (s *Server) serveThumbnail(w http.ResponseWriter, r *http.Request, node sqlcgen.MediaNode, version string, notFound func()) {
	if node.ThumbState != "READY" || s.reservedCache(node.FilePath) {
		notFound()
		return
	}

	f, err := os.Open(s.thumbs.Path(node.NodeUuid))
	if err != nil {
		// thumb_state says READY but the cached JPEG isn't on disk. Only
		// self-heal when the file is genuinely gone (fs.ErrNotExist) --
		// e.g. branchdam.db was restored from backup without /data/thumbs
		// alongside it (docs/operations.md's backup guidance covers the
		// whole /data volume, but a partial restore is an easy mistake).
		// A transient EACCES/EMFILE/EIO is not evidence the cached file is
		// missing and must not trigger a reset -> regenerate storm across
		// the library; same "gone on its own is not an error, anything
		// else is" distinction internal/prune.Execute draws around
		// os.Lstat (see AGENTS.md).
		//
		// Also gated on lifecycle_state IN ('ACTIVE', 'HIDDEN') to match
		// ListPendingThumbnails' own claim-query filter exactly
		// (internal/db/queries/media_nodes.sql): an ARCHIVED/MISSING node
		// invalidated here would never be reclaimed by
		// internal/thumbs.Worker.ProcessPending, so it would land on
		// thumb_state='PENDING' and 404 forever instead of self-healing --
		// worse than leaving it on its stale READY. There's no live file to
		// regenerate a thumbnail from for those nodes anyway, so leaving
		// thumb_state alone is correct, not merely a smaller bug.
		if errors.Is(err, fs.ErrNotExist) && (node.LifecycleState == "ACTIVE" || node.LifecycleState == "HIDDEN") {
			// Use a detached context with its own short timeout rather than
			// r.Context(): a browser aborting an in-flight thumbnail GET
			// (routine on a scrolled/lazy-loaded asset grid) must not
			// cancel the heal along with the response -- it should still
			// land so the node reaches PENDING on this first miss rather
			// than needing a second request to retry it.
			ictx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), thumbnailInvalidateTimeout)
			defer cancel()
			// Resets thumb_state back to PENDING via the same
			// InvalidateThumbnail query refreshNodeAfterInPlaceWrite uses
			// (see routes.go), so internal/thumbs.Worker.ProcessPending
			// reclaims and regenerates it on its next pass instead of
			// leaving it stuck READY forever with no automatic recovery.
			if invalidateErr := s.db.InTx(ictx, func(q *sqlcgen.Queries) error {
				return q.InvalidateThumbnail(ictx, node.ID)
			}); invalidateErr != nil {
				s.log.Warn("thumbnail read miss: invalidate thumb_state failed", "nodeID", node.ID, "err", invalidateErr)
			}
		}
		notFound()
		return
	}
	defer func() { _ = f.Close() }()

	cacheControl := "private, no-cache"
	etag := node.NodeUuid + "-" + strconv.FormatInt(node.UpdatedAt, 10) + "-" + node.ThumbVersion
	if info, err := f.Stat(); err == nil {
		cacheControl = thumbnailCacheControl(node, version, info.ModTime().Unix())
		if version != "" {
			etag += "-" + strconv.FormatInt(info.ModTime().UnixNano(), 10)
		}
	}

	// ETag keys off node_uuid + updated_at + thumb_version rather than a file
	// hash: cheap (no re-read). Every thumb_state or thumb_version write bumps
	// updated_at, and thumb_version separates a background regeneration from
	// the original generation within the same second. A versioned URL adds the
	// file's mtime: two writes in one second would otherwise share the tag, and
	// the 304 would mark the browser's older image immutable. Under no-cache the
	// browser revalidates on each use (a 304 when unchanged), so a regenerated
	// thumbnail replaces the cached one even though the URL stays the same.
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("ETag", `"`+etag+`"`)
	w.Header().Set("Cache-Control", cacheControl)
	http.ServeContent(w, r, "", time.Unix(node.UpdatedAt, 0), f)
}

type RetryFailedThumbnailsOutput struct {
	Body struct {
		Requeued int64 `json:"requeued"`
	}
}

func (s *Server) handleRetryFailedThumbnails(ctx context.Context, _ *struct{}) (*RetryFailedThumbnailsOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	if s.audit == nil {
		return nil, huma.Error503ServiceUnavailable("thumbnail retry requires an audit service")
	}
	entry, err := s.audit.PrepareActorAudit(ctx, principalFromCtx(ctx), audit.EventThumbnailsRetried, "thumbnail", "", nil)
	if err != nil {
		return nil, huma.Error500InternalServerError("could not prepare thumbnail retry audit", err)
	}

	out := &RetryFailedThumbnailsOutput{}
	// Keep the eligibility count, reset and audit entry atomic. Dormant
	// thumbnails are reset for later but only claimable work is reported.
	if err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		requeued, err := q.CountClaimableTerminalThumbnails(ctx)
		if err != nil {
			return err
		}
		if err := q.RequeueTerminalThumbnails(ctx); err != nil {
			return err
		}
		// Failed preview clips are retried too; Requeued counts thumbnails.
		if err := q.RequeueTerminalPreviewClips(ctx); err != nil {
			return err
		}
		out.Body.Requeued = requeued
		entry.DetailsJson = `{"requeued":` + strconv.FormatInt(requeued, 10) + `}`
		return q.InsertActorAudit(ctx, entry)
	}); err != nil {
		s.log.Error("retry failed thumbnails", "err", err)
		return nil, huma.Error500InternalServerError("could not requeue failed thumbnails")
	}
	s.hub.Broadcast()
	return out, nil
}
