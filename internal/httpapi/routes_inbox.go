package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/inbox"
)

// The inbox routes (docs/curation.md 5.1). All three /api/v1/inbox routes, the
// list included, are for a signed-in admin: never a device, never an
// assistant. A device has its own two under /api/v1/agent/inbox.

// maxInboxItems bounds one list response. Open items sort first.
const maxInboxItems = 500

func (s *Server) registerInboxRoutes(api huma.API) {
	huma.Get(api, "/api/v1/agent/inbox", s.handleAgentListInbox)
	huma.Get(api, "/api/v1/inbox", s.handleListInbox)
	huma.Post(api, "/api/v1/inbox/{id}/dismiss", s.handleDismissInboxItem)
	huma.Post(api, "/api/v1/inbox/{id}/retry", s.handleRetryInboxItem)
}

type inboxItemDTO struct {
	ID          int64  `json:"id"`
	FileName    string `json:"fileName"`
	Path        string `json:"path"`
	OriginKind  string `json:"originKind"`
	AgentID     string `json:"agentId,omitempty"`
	SizeBytes   int64  `json:"sizeBytes"`
	FullHash    string `json:"fullHash,omitempty"`
	State       string `json:"state" enum:"WAITING,HELD,FILED,DISMISSED,FAILED"`
	Reason      string `json:"reason,omitempty"`
	FiledNodeID int64  `json:"filedNodeId,omitempty"`
	CreatedAt   int64  `json:"createdAt"`
	UpdatedAt   int64  `json:"updatedAt"`
}

func toInboxItemDTO(r sqlcgen.InboxItem) inboxItemDTO {
	return inboxItemDTO{
		ID: r.ID, FileName: r.FileName, Path: r.Path, OriginKind: r.OriginKind, AgentID: r.AgentID.String,
		SizeBytes: r.SizeBytes, FullHash: r.FullHash.String, State: r.State, Reason: r.Reason.String,
		FiledNodeID: r.FiledNodeID.Int64, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

type ListInboxOutput struct {
	Body struct {
		Items []inboxItemDTO `json:"items"`
	}
}

type InboxItemInput struct {
	ID int64 `path:"id"`
}

type InboxItemOutput struct {
	Body inboxItemDTO
}

func (s *Server) requireInboxAdmin(ctx context.Context) error {
	actor, err := s.enrichmentActor(ctx)
	if err != nil {
		return err
	}
	if actor.Source != "user" || !s.callerIsAdmin(ctx) {
		return huma.Error403Forbidden("the inbox is managed by an admin")
	}
	return nil
}

func (s *Server) handleListInbox(ctx context.Context, _ *struct{}) (*ListInboxOutput, error) {
	if err := s.requireInboxAdmin(ctx); err != nil {
		return nil, err
	}
	rows, err := s.db.Reader.ListInboxItems(ctx, maxInboxItems)
	if err != nil {
		return nil, huma.Error500InternalServerError("list inbox", err)
	}
	out := &ListInboxOutput{}
	out.Body.Items = make([]inboxItemDTO, 0, len(rows))
	for _, r := range rows {
		out.Body.Items = append(out.Body.Items, toInboxItemDTO(r))
	}
	return out, nil
}

func (s *Server) handleDismissInboxItem(ctx context.Context, in *InboxItemInput) (*InboxItemOutput, error) {
	return s.changeInboxItem(ctx, in.ID, auditPkg.EventInboxDismissed, (*sqlcgen.Queries).DismissInboxItem)
}

func (s *Server) handleRetryInboxItem(ctx context.Context, in *InboxItemInput) (*InboxItemOutput, error) {
	return s.changeInboxItem(ctx, in.ID, auditPkg.EventInboxRetried, (*sqlcgen.Queries).RetryInboxItem)
}

// changeInboxItem applies one of the admin's state changes. A FILED item is
// history and takes neither.
func (s *Server) changeInboxItem(ctx context.Context, id int64, event string,
	apply func(*sqlcgen.Queries, context.Context, int64) (int64, error),
) (*InboxItemOutput, error) {
	if err := s.requireInboxAdmin(ctx); err != nil {
		return nil, err
	}
	var item sqlcgen.InboxItem
	var changed bool
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := apply(q, ctx, id)
		if err != nil {
			return err
		}
		changed = n > 0
		item, err = q.GetInboxItem(ctx, id)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("inbox item not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("update inbox item", err)
	}
	if !changed {
		return nil, huma.Error409Conflict("item is already " + inbox.StateFiled)
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	if s.audit != nil {
		details := map[string]any{"fileName": item.FileName}
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), event, "inbox_item", strconv.FormatInt(id, 10), details); err != nil {
			return nil, huma.Error500InternalServerError("write audit", err)
		}
	}
	return &InboxItemOutput{Body: toInboxItemDTO(item)}, nil
}
