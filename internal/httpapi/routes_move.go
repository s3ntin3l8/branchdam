package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/inbox"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
)

// "Move to archive" (docs/curation.md 5.4), for a signed-in admin: never a
// device, never an assistant.

const (
	moveAvailable = "available"
	movePending   = "pending"
)

type MoveToArchiveInput struct {
	ID   int64 `path:"id"`
	Body struct {
		As         string `json:"as" enum:"edit,final"`
		OriginalID int64  `json:"originalId,omitempty" minimum:"1" doc:"Required with as=edit"`
	}
}

// Resolve clears the server's write deadline: copying and tagging a film takes
// longer than http.writeTimeoutSecs, and the response follows the filing.
func (*MoveToArchiveInput) Resolve(hctx huma.Context) []error {
	if rw, ok := hctx.BodyWriter().(http.ResponseWriter); ok {
		_ = http.NewResponseController(rw).SetWriteDeadline(time.Time{})
	}
	return nil
}

type MoveToArchiveOutput struct {
	Body struct {
		// NodeID is the archive copy.
		NodeID int64 `json:"nodeId"`
	}
}

func (s *Server) handleMoveToArchive(ctx context.Context, in *MoveToArchiveInput) (*MoveToArchiveOutput, error) {
	userID, err := s.requirePublishAdmin(ctx)
	if err != nil {
		return nil, err
	}
	if in.Body.As == "edit" && in.Body.OriginalID == 0 {
		return nil, huma.Error422UnprocessableEntity("originalId is required with as=edit")
	}
	if err := s.enrichmentNode(ctx, in.ID); err != nil {
		return nil, err
	}
	// Nothing would replace the exports file.
	if cfg := s.cfg(); cfg == nil || !cfg.Publish.Enabled {
		return nil, huma.Error409Conflict("publishing is off; turn it on before moving files out of exports")
	}
	if s.inbox == nil {
		return nil, huma.Error503ServiceUnavailable("filing is not running")
	}
	req := inbox.MoveRequest{NodeID: in.ID, UserID: userID, ReviewedBy: reviewerName(ctx).String}
	if in.Body.As == "edit" {
		if err := s.enrichmentNode(ctx, in.Body.OriginalID); err != nil {
			return nil, err
		}
		req.OriginalID = in.Body.OriginalID
	}
	nodeID, err := s.inbox.MoveToArchive(ctx, req)
	switch {
	case errors.Is(err, inbox.ErrNodeNotFound):
		return nil, huma.Error404NotFound(err.Error())
	case errors.Is(err, inbox.ErrNotMovable), errors.Is(err, inbox.ErrFileChanged):
		return nil, huma.Error409Conflict(err.Error())
	case errors.Is(err, inbox.ErrBadOriginal), errors.Is(err, inbox.ErrNotVideo), errors.Is(err, inbox.ErrNoArchive):
		return nil, huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, inbox.ErrUnavailable):
		return nil, huma.Error503ServiceUnavailable("moving to the archive needs exiftool")
	case err != nil:
		return nil, huma.Error500InternalServerError("move to archive", err)
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	if s.audit != nil {
		details := map[string]any{"as": in.Body.As, "archiveNodeId": nodeID}
		if in.Body.As == "edit" {
			details["originalId"] = in.Body.OriginalID
		}
		if err := s.audit.WriteActorAudit(context.WithoutCancel(ctx), principalFromCtx(ctx), auditPkg.EventMovedToArchive,
			"media_node", strconv.FormatInt(in.ID, 10), details); err != nil {
			return nil, huma.Error500InternalServerError("write audit", err)
		}
	}
	out := &MoveToArchiveOutput{}
	out.Body.NodeID = nodeID
	return out, nil
}

// moveState says whether the asset can be moved to the archive, or waits to
// leave exports, and why a move left it there. final says an available one may
// be filed as a final.
func (s *Server) moveState(ctx context.Context, id int64) (state, note string, final bool, err error) {
	if s.inbox == nil {
		return "", "", false, nil
	}
	move, err := s.db.Reader.GetLatestArchiveMove(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", false, err
	}
	if move.State == "KEPT" {
		note = move.Note
	}
	switch node, err := s.inbox.Movable(ctx, id); {
	case err == nil:
		return moveAvailable, note, mediatype.IsVideo(filepath.Ext(node.FileName)), nil
	case errors.Is(err, inbox.ErrMovePending):
		return movePending, "", false, nil
	case errors.Is(err, inbox.ErrNotMovable), errors.Is(err, inbox.ErrNodeNotFound):
		return "", "", false, nil
	default:
		return "", "", false, err
	}
}
