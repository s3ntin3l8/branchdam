package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
)

// --- POST /api/v1/trash/purge ---
//
// Permanently deletes trashed assets: their bytes are unlinked (through
// storage.Guard) and the nodes are recorded in node_purges, which hides
// them from every asset list. Rows are never deleted (invariant 1).
//
// Who may purge a node: the user who uploaded it, or an admin (scanned
// assets have no uploader, so only an admin can purge those). Assistants
// (OAuth MCP sessions, mcp:* tokens) never can (docs/mcp.md: no hard
// delete); the route is not on the MCP backend.

// trashPurgePath is exempt from RequireAdmin (isUserEnrichment): the
// handler does its own authz.
const trashPurgePath = "/api/v1/trash/purge"

// maxPurgeIDs bounds one request's explicit id list.
const maxPurgeIDs = 1000

// A purge request runs in bounded batches so it always answers inside the
// server's WriteTimeout (15s by default): "all" takes at most
// purgeBatchSize candidates per request, and either mode stops starting
// new deletions after purgeBudget. The response's hasMore/nextAfterId tell
// the client to send the next request (the SPA loops).
const (
	purgeBatchSize = 100
	purgeBudget    = 8 * time.Second
)

type PurgeTrashInput struct {
	Body struct {
		// AssetIDs lists the trashed assets to delete. Ignored when All
		// is set.
		AssetIDs []int64 `json:"assetIds,omitempty" maxItems:"1000" doc:"Trashed asset ids to delete permanently"`
		// All deletes every trashed asset the caller may delete.
		All bool `json:"all,omitempty" doc:"Delete every trashed asset the caller may delete"`
		// AfterID resumes a batched purge: only ids above it are taken.
		AfterID int64 `json:"afterId,omitempty" minimum:"0" doc:"Resume after this asset id (the previous response's nextAfterId)"`
	}
}

type purgeSkipDTO struct {
	AssetID int64  `json:"assetId"`
	Reason  string `json:"reason"`
}

type PurgeTrashOutput struct {
	Body struct {
		Purged  []int64        `json:"purged"`
		Skipped []purgeSkipDTO `json:"skipped"`
		// HasMore: this request stopped early (batch size or time
		// budget); send it again with afterId = NextAfterID.
		HasMore     bool  `json:"hasMore"`
		NextAfterID int64 `json:"nextAfterId"`
	}
}

// purgeCandidate is one asset a purge request considers. skip, when set,
// is why it is not purged; quiet skips (another user's asset under "all")
// are not reported.
type purgeCandidate struct {
	id    int64
	skip  string
	quiet bool
}

func (s *Server) handlePurgeTrash(ctx context.Context, in *PurgeTrashInput) (*PurgeTrashOutput, error) {
	started := clock.Real()
	actor, err := s.enrichmentActor(ctx)
	if err != nil {
		return nil, err
	}
	if actor.Source != "user" {
		return nil, huma.Error403Forbidden("trashed assets are deleted permanently by a person")
	}
	isAdmin := s.callerIsAdmin(ctx)
	mayPurge := func(uploader sql.NullInt64) bool {
		return isAdmin || (uploader.Valid && uploader.Int64 == actor.UserID)
	}

	out := &PurgeTrashOutput{}
	out.Body.Purged = []int64{}
	out.Body.Skipped = []purgeSkipDTO{}
	out.Body.NextAfterID = in.Body.AfterID

	var candidates []purgeCandidate
	if in.Body.All {
		rows, err := s.db.Reader.ListPurgeableTrashedNodes(ctx, sqlcgen.ListPurgeableTrashedNodesParams{
			AfterID: in.Body.AfterID, PageSize: purgeBatchSize,
		})
		if err != nil {
			return nil, huma.Error500InternalServerError("list trashed assets", err)
		}
		for _, r := range rows {
			c := purgeCandidate{id: r.ID}
			if !mayPurge(r.UploadedByUserID) {
				c.skip, c.quiet = "not yours", true
			}
			candidates = append(candidates, c)
		}
		out.Body.HasMore = len(rows) == purgeBatchSize
	} else {
		if len(in.Body.AssetIDs) == 0 {
			return nil, huma.Error422UnprocessableEntity("assetIds or all is required")
		}
		if len(in.Body.AssetIDs) > maxPurgeIDs {
			return nil, huma.Error422UnprocessableEntity("too many assetIds")
		}
		ids := slices.Clone(in.Body.AssetIDs)
		slices.Sort(ids)
		ids = slices.Compact(ids)
		for _, id := range ids {
			if id <= in.Body.AfterID {
				continue
			}
			c := purgeCandidate{id: id}
			node, err := s.db.Reader.GetMediaNodeByID(ctx, id)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				c.skip = "not found"
			case err != nil:
				return nil, huma.Error500InternalServerError("get asset", err)
			case !mayPurge(node.UploadedByUserID):
				c.skip = "only its uploader or an admin may delete it"
			}
			candidates = append(candidates, c)
		}
	}

	purgedBy := sql.NullInt64{Int64: actor.UserID, Valid: true}
	purgedSet := make(map[int64]bool)
	for _, c := range candidates {
		if clock.Real().Sub(started) > purgeBudget {
			out.Body.HasMore = true
			break
		}
		out.Body.NextAfterID = c.id
		if purgedSet[c.id] {
			continue
		}
		if c.skip != "" {
			if !c.quiet {
				out.Body.Skipped = append(out.Body.Skipped, purgeSkipDTO{AssetID: c.id, Reason: c.skip})
			}
			continue
		}
		res, err := pipeline.PurgeTrashedAsset(ctx, s.db, s.guard, s.log, c.id, purgedBy)
		if err != nil {
			reason := purgeSkipReason(err)
			if reason == "" {
				s.log.Error("trash: permanent delete failed", "assetID", c.id, "err", err)
				reason = "could not be deleted"
			}
			out.Body.Skipped = append(out.Body.Skipped, purgeSkipDTO{AssetID: c.id, Reason: reason})
			continue
		}
		purgedSet[c.id] = true
		out.Body.Purged = append(out.Body.Purged, c.id)
		if s.thumbs != nil {
			if err := s.thumbs.Delete(res.Node.NodeUuid); err != nil {
				s.log.Warn("trash: delete thumbnail of purged asset", "assetID", c.id, "err", err)
			}
		}
		for _, comp := range res.PurgedCompanions {
			if !purgedSet[comp.ID] {
				purgedSet[comp.ID] = true
				out.Body.Purged = append(out.Body.Purged, comp.ID)
			}
			if s.thumbs != nil {
				if err := s.thumbs.Delete(comp.NodeUuid); err != nil {
					s.log.Warn("trash: delete thumbnail of purged companion", "assetID", comp.ID, "err", err)
				}
			}
		}
		if s.audit != nil {
			details := map[string]any{
				"assetId":  c.id,
				"filePath": res.Node.FilePath,
				"fileName": res.Node.FileName,
				"removed":  res.Removed,
				"leftover": res.Leftover,
			}
			if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), auditPkg.EventAssetPurged, "asset", strconv.FormatInt(c.id, 10), details); err != nil {
				s.log.Warn("failed to write actor audit for asset purge", "error", err)
			}
		}
	}
	if len(out.Body.Purged) > 0 && s.hub != nil {
		s.hub.Broadcast()
	}
	return out, nil
}

// purgeSkipReason maps PurgeTrashedAsset's expected refusals to a short
// reason for the caller; "" means an unexpected error.
func purgeSkipReason(err error) string {
	switch {
	case errors.Is(err, pipeline.ErrAssetNotTrashed):
		return "not in the trash"
	case errors.Is(err, pipeline.ErrAssetPurged):
		return "already deleted"
	case errors.Is(err, pipeline.ErrPurgeReadOnly):
		return "on a read-only storage location"
	case errors.Is(err, pipeline.ErrPurgeOnlyVerifiedCopy):
		return "the only verified copy of a file pruned from local scratch"
	case errors.Is(err, pipeline.ErrPurgeFileChanged):
		return "the file at its path changed since it was trashed"
	default:
		return ""
	}
}
