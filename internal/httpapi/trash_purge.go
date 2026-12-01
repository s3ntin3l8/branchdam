package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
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

type PurgeTrashInput struct {
	Body struct {
		// AssetIDs lists the trashed assets to delete. Ignored when All
		// is set.
		AssetIDs []int64 `json:"assetIds,omitempty" maxItems:"1000" doc:"Trashed asset ids to delete permanently"`
		// All deletes every trashed asset the caller may delete.
		All bool `json:"all,omitempty" doc:"Delete every trashed asset the caller may delete"`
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
	}
}

func (s *Server) handlePurgeTrash(ctx context.Context, in *PurgeTrashInput) (*PurgeTrashOutput, error) {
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

	var ids []int64
	if in.Body.All {
		rows, err := s.db.Reader.ListPurgeableTrashedNodes(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError("list trashed assets", err)
		}
		for _, r := range rows {
			if mayPurge(r.UploadedByUserID) {
				ids = append(ids, r.ID)
			}
		}
	} else {
		if len(in.Body.AssetIDs) == 0 {
			return nil, huma.Error422UnprocessableEntity("assetIds or all is required")
		}
		if len(in.Body.AssetIDs) > maxPurgeIDs {
			return nil, huma.Error422UnprocessableEntity("too many assetIds")
		}
		seen := make(map[int64]bool, len(in.Body.AssetIDs))
		for _, id := range in.Body.AssetIDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			node, err := s.db.Reader.GetMediaNodeByID(ctx, id)
			if errors.Is(err, sql.ErrNoRows) {
				out.Body.Skipped = append(out.Body.Skipped, purgeSkipDTO{AssetID: id, Reason: "not found"})
				continue
			}
			if err != nil {
				return nil, huma.Error500InternalServerError("get asset", err)
			}
			if !mayPurge(node.UploadedByUserID) {
				out.Body.Skipped = append(out.Body.Skipped, purgeSkipDTO{AssetID: id, Reason: "only its uploader or an admin may delete it"})
				continue
			}
			ids = append(ids, id)
		}
	}

	purgedBy := sql.NullInt64{Int64: actor.UserID, Valid: true}
	for _, id := range ids {
		res, err := pipeline.PurgeTrashedAsset(ctx, s.db, s.guard, s.log, id, purgedBy)
		if err != nil {
			reason := purgeSkipReason(err)
			if reason == "" {
				s.log.Error("trash: permanent delete failed", "assetID", id, "err", err)
				reason = "could not be deleted"
			}
			out.Body.Skipped = append(out.Body.Skipped, purgeSkipDTO{AssetID: id, Reason: reason})
			continue
		}
		out.Body.Purged = append(out.Body.Purged, id)
		if s.thumbs != nil {
			if err := s.thumbs.Delete(res.Node.NodeUuid); err != nil {
				s.log.Warn("trash: delete thumbnail of purged asset", "assetID", id, "err", err)
			}
		}
		if s.audit != nil {
			details := map[string]any{
				"assetId":  id,
				"filePath": res.Node.FilePath,
				"fileName": res.Node.FileName,
				"removed":  res.Removed,
				"leftover": res.Leftover,
			}
			if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), auditPkg.EventAssetPurged, "asset", strconv.FormatInt(id, 10), details); err != nil {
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
	case errors.Is(err, pipeline.ErrPurgeFileChanged):
		return "the file at its path changed since it was trashed"
	default:
		return ""
	}
}
