package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/inbox"
)

// The inbox routes (docs/curation.md 5.1). All of them under /api/v1/inbox, the
// list included, are for a signed-in admin: never a device, never an
// assistant. A device has its own two under /api/v1/agent/inbox.

// maxInboxItems bounds one list response. Open items sort first.
const maxInboxItems = 500

func (s *Server) registerInboxRoutes(api huma.API) {
	huma.Get(api, "/api/v1/agent/inbox", s.handleAgentListInbox)
	huma.Get(api, "/api/v1/inbox", s.handleListInbox)
	huma.Post(api, "/api/v1/inbox/{id}/dismiss", s.handleDismissInboxItem)
	huma.Post(api, "/api/v1/inbox/{id}/retry", s.handleRetryInboxItem)
	huma.Post(api, "/api/v1/inbox/{id}/file", s.handleFileInboxItem)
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
	// Candidates are the possible originals of an item held for several.
	Candidates []inbox.Candidate `json:"candidates,omitempty"`
	CreatedAt  int64             `json:"createdAt"`
	UpdatedAt  int64             `json:"updatedAt"`
}

func toInboxItemDTO(r sqlcgen.InboxItem) inboxItemDTO {
	var candidates []inbox.Candidate
	if r.CandidatesJson.Valid {
		// Written by internal/inbox; an unreadable value just lists nothing.
		_ = json.Unmarshal([]byte(r.CandidatesJson.String), &candidates)
	}
	return inboxItemDTO{
		Candidates: candidates,
		ID:         r.ID, FileName: r.FileName, Path: r.Path, OriginKind: r.OriginKind, AgentID: r.AgentID.String,
		SizeBytes: r.SizeBytes, FullHash: r.FullHash.String, State: r.State, Reason: r.Reason.String,
		FiledNodeID: r.FiledNodeID.Int64, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

type ListInboxOutput struct {
	Body struct {
		Items []inboxItemDTO `json:"items"`
		// Configured says whether a storage location is marked inbox: true.
		Configured bool `json:"configured"`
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
	_, out.Body.Configured = inbox.Location(s.guard)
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

type FileInboxItemInput struct {
	ID   int64 `path:"id"`
	Body struct {
		As         string `json:"as" enum:"edit,final"`
		OriginalID int64  `json:"originalId,omitempty" minimum:"1" doc:"Required with as=edit"`
	}
}

// handleFileInboxItem files a held item as an edit of the original an admin
// picked, whose lineage edge is then CONFIRMED, or a video as a final.
func (s *Server) handleFileInboxItem(ctx context.Context, in *FileInboxItemInput) (*InboxItemOutput, error) {
	if err := s.requireInboxAdmin(ctx); err != nil {
		return nil, err
	}
	if s.inbox == nil {
		return nil, huma.Error503ServiceUnavailable("the inbox is not running")
	}
	var err error
	if in.Body.As == "final" {
		err = s.inbox.FileFinalByHand(ctx, in.ID)
	} else {
		if in.Body.OriginalID == 0 {
			return nil, huma.Error422UnprocessableEntity("originalId is required with as=edit")
		}
		if err := s.enrichmentNode(ctx, in.Body.OriginalID); err != nil {
			return nil, err
		}
		err = s.inbox.FileByHand(ctx, in.ID, in.Body.OriginalID, reviewerName(ctx).String, "human")
	}
	switch {
	case errors.Is(err, inbox.ErrItemNotFound):
		return nil, huma.Error404NotFound(err.Error())
	case errors.Is(err, inbox.ErrNotHeld), errors.Is(err, inbox.ErrFileChanged), errors.Is(err, inbox.ErrDuplicate),
		errors.Is(err, inbox.ErrItemChanged):
		return nil, huma.Error409Conflict(err.Error())
	case errors.Is(err, inbox.ErrBadOriginal), errors.Is(err, inbox.ErrNotMedia),
		errors.Is(err, inbox.ErrNotVideo), errors.Is(err, inbox.ErrNoArchive):
		return nil, huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, inbox.ErrUnavailable):
		return nil, huma.Error503ServiceUnavailable(err.Error())
	case err != nil:
		return nil, huma.Error500InternalServerError("file inbox item", err)
	}
	item, err := s.db.Reader.GetInboxItem(context.WithoutCancel(ctx), in.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("read inbox item", err)
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	if s.audit != nil {
		details := map[string]any{"fileName": item.FileName, "as": in.Body.As, "nodeId": item.FiledNodeID.Int64}
		if in.Body.As == "edit" {
			details["originalId"] = in.Body.OriginalID
		}
		if err := s.audit.WriteActorAudit(context.WithoutCancel(ctx), principalFromCtx(ctx), auditPkg.EventInboxFiled,
			"inbox_item", strconv.FormatInt(in.ID, 10), details); err != nil {
			return nil, huma.Error500InternalServerError("write audit", err)
		}
	}
	return &InboxItemOutput{Body: toInboxItemDTO(item)}, nil
}
