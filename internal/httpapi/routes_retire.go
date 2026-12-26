package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/retire"
)

// The review list routes (docs/curation.md 7.4). Actions are for a signed-in
// admin: never a device, never an assistant.

const (
	retireActionKeep      = "keep"
	retireActionUnpublish = "unpublish"
	retireActionTrash     = "trash"

	retireListLimit = 100
)

// retireRefusal is why one item's action was not run; the rest of the batch
// goes on. withdraw closes a candidate whose reason is gone.
type retireRefusal struct {
	msg      string
	withdraw bool
}

func (r retireRefusal) Error() string { return r.msg }

func (s *Server) registerRetireRoutes(api huma.API) {
	huma.Get(api, "/api/v1/retire", s.handleListRetire)
	huma.Post(api, "/api/v1/retire/actions", s.handleRetireActions)
}

type ListRetireInput struct {
	Trigger string `query:"trigger" enum:"REJECTED,USED_IN_FINAL,DEVICE_DELETE"`
	State   string `query:"state" enum:"OPEN,KEPT,UNPUBLISHED,TRASHED,WITHDRAWN" default:"OPEN"`
	AfterID int64  `query:"afterId" minimum:"0"`
	Limit   int64  `query:"limit" minimum:"1" maximum:"500"`
}

type retireFileDTO struct {
	NodeID   int64  `json:"nodeId"`
	FileName string `json:"fileName"`
}

type retireCandidateDTO struct {
	ID       int64  `json:"id"`
	NodeID   int64  `json:"nodeId"`
	FileName string `json:"fileName"`
	FilePath string `json:"filePath"`
	Trigger  string `json:"trigger" enum:"REJECTED,USED_IN_FINAL,DEVICE_DELETE"`
	State    string `json:"state" enum:"OPEN,KEPT,UNPUBLISHED,TRASHED,WITHDRAWN"`
	// FinalNodeIDs are the films a used clip was listed for.
	FinalNodeIDs []int64 `json:"finalNodeIds"`
	// AgentIDs are the devices that deleted a DEVICE_DELETE file.
	AgentIDs []string `json:"agentIds"`
	// UsedInFinal marks a file that is in a film now: it cannot be trashed
	// here, and a rejected one belongs out of a batch trash.
	UsedInFinal bool `json:"usedInFinal"`
	// PairedWith is the other half of a RAW+JPEG pair.
	PairedWith *retireFileDTO `json:"pairedWith,omitempty"`
	ResolvedBy int64          `json:"resolvedBy,omitempty"`
	ResolvedAt int64          `json:"resolvedAt,omitempty"`
	CreatedAt  int64          `json:"createdAt"`
	UpdatedAt  int64          `json:"updatedAt"`
}

type ListRetireOutput struct {
	Body struct {
		Items       []retireCandidateDTO `json:"items"`
		HasMore     bool                 `json:"hasMore"`
		NextAfterID int64                `json:"nextAfterId,omitempty"`
	}
}

// Resolve clears the server's write deadline: a batch of trashes moves files,
// which on a slow mount takes longer than http.writeTimeoutSecs, and the items
// already done would be reported to nobody.
func (*RetireActionsInput) Resolve(hctx huma.Context) []error {
	if rw, ok := hctx.BodyWriter().(http.ResponseWriter); ok {
		_ = http.NewResponseController(rw).SetWriteDeadline(time.Time{})
	}
	return nil
}

type RetireActionsInput struct {
	Body struct {
		IDs    []int64 `json:"ids" minItems:"1" maxItems:"500"`
		Action string  `json:"action" enum:"keep,unpublish,trash"`
		DryRun bool    `json:"dryRun,omitempty" doc:"Trash only: report what would happen and change nothing"`
	}
}

type retireResultDTO struct {
	ID     int64  `json:"id"`
	NodeID int64  `json:"nodeId,omitempty"`
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`
	// Note says what a successful trash leaves on disk.
	Note string `json:"note,omitempty"`
}

type RetireActionsOutput struct {
	Body struct {
		Succeeded int               `json:"succeeded"`
		Failed    int               `json:"failed"`
		Results   []retireResultDTO `json:"results"`
		// Trash totals the files a trash action moves, for the confirmation.
		Trash *retireTrashDTO `json:"trash,omitempty"`
	}
}

func (s *Server) publishingOn() bool {
	cfg := s.cfg()
	return cfg != nil && cfg.Publish.Enabled
}

func (s *Server) handleListRetire(ctx context.Context, in *ListRetireInput) (*ListRetireOutput, error) {
	out := &ListRetireOutput{}
	out.Body.Items = []retireCandidateDTO{}
	// Nothing is listed while publishing is off.
	if !s.publishingOn() {
		return out, nil
	}
	limit := in.Limit
	if limit == 0 {
		limit = retireListLimit
	}
	state := in.State
	if state == "" {
		state = retire.StateOpen
	}
	err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		rows, err := q.ListRetireCandidates(ctx, sqlcgen.ListRetireCandidatesParams{
			State:       state,
			TriggerName: sql.NullString{String: in.Trigger, Valid: in.Trigger != ""},
			AfterID:     in.AfterID,
			Limit:       limit + 1,
		})
		if err != nil {
			return err
		}
		if int64(len(rows)) > limit {
			rows = rows[:limit]
			out.Body.HasMore = true
			out.Body.NextAfterID = rows[len(rows)-1].ID
		}
		if len(rows) == 0 {
			return nil
		}
		ids := make([]int64, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.NodeID)
		}
		facts, err := retire.LoadFactsFor(ctx, q, ids)
		if err != nil {
			return err
		}
		idsJSON, err := json.Marshal(ids)
		if err != nil {
			return err
		}
		pairs, err := q.ListCameraPairPartners(ctx, string(idsJSON))
		if err != nil {
			return err
		}
		partners := map[int64]*retireFileDTO{}
		for _, p := range pairs {
			if partners[p.NodeID] == nil {
				partners[p.NodeID] = &retireFileDTO{NodeID: p.PartnerID, FileName: p.FileName}
			}
		}
		for _, r := range rows {
			out.Body.Items = append(out.Body.Items, retireCandidateDTO{
				ID: r.ID, NodeID: r.NodeID, FileName: r.FileName, FilePath: r.FilePath,
				Trigger: r.Trigger, State: r.State,
				FinalNodeIDs: append([]int64{}, retire.ParseEvidence(r.EvidenceJson).FinalNodeIDs...),
				AgentIDs:     append([]string{}, retire.ParseEvidence(r.EvidenceJson).AgentIDs...),
				UsedInFinal:  facts.UsedInFinal(r.NodeID),
				PairedWith:   partners[r.NodeID],
				ResolvedBy:   r.ResolvedBy.Int64, ResolvedAt: r.ResolvedAt.Int64,
				CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
			})
		}
		return nil
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("list review candidates", err)
	}
	return out, nil
}

func (s *Server) handleRetireActions(ctx context.Context, in *RetireActionsInput) (*RetireActionsOutput, error) {
	userID, err := s.requirePublishAdmin(ctx)
	if err != nil {
		return nil, err
	}
	removeFromDevices := false
	retentionDays := 0
	if cfg := s.cfg(); cfg != nil {
		removeFromDevices = cfg.Trash.RemoveFromDevicesDefault
		retentionDays = cfg.Trash.RetentionDays
	}

	out := &RetireActionsOutput{}
	out.Body.Results = []retireResultDTO{}
	ids := slices.Clone(in.Body.IDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if in.Body.Action == retireActionTrash {
		out.Body.Trash = newRetireTrashDTO(retentionDays)
	}
	if in.Body.DryRun {
		if in.Body.Action != retireActionTrash {
			return nil, huma.Error422UnprocessableEntity("dryRun is for the trash action only")
		}
		if err := s.previewRetireTrash(ctx, ids, userID, out); err != nil {
			return nil, huma.Error500InternalServerError("preview trash", err)
		}
		return out, nil
	}
	var done, trashed, withdrawn []int64
	var took []retireTook
	for _, id := range ids {
		result := retireResultDTO{ID: id}
		nodeID, nodeIDs, err := s.runRetireAction(ctx, id, in.Body.Action, userID, removeFromDevices)
		result.NodeID = nodeID
		var refusal retireRefusal
		switch {
		case err == nil:
			result.OK = true
			if in.Body.Action == retireActionTrash {
				took = append(took, retireTook{len(out.Body.Results), nodeIDs})
			}
			out.Body.Succeeded++
			done = append(done, nodeID)
			if in.Body.Action == retireActionTrash {
				trashed = append(trashed, nodeID)
			}
		case errors.As(err, &refusal):
			if refusal.withdraw {
				withdrawn = append(withdrawn, nodeID)
			}
			result.Error = refusal.msg
			out.Body.Failed++
		default:
			s.log.Error("retire: action failed", "candidateID", id, "action", in.Body.Action, "err", err)
			result.Error = "the action failed; see the server log"
			out.Body.Failed++
		}
		out.Body.Results = append(out.Body.Results, result)
	}

	// After the whole batch: a later item can change which file is the only
	// copy of a pruned one.
	if len(took) > 0 {
		if err := s.reportRetireFiles(context.WithoutCancel(ctx), took, out); err != nil {
			s.log.Warn("retire: count the trashed files", "err", err)
			out.Body.Trash = nil
		}
	}

	// A refusal can withdraw a candidate, so tell clients either way.
	if s.hub != nil {
		s.hub.Broadcast()
	}
	if len(done)+len(withdrawn) > 0 && s.audit != nil {
		auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bulkAuditTimeout)
		defer cancel()
		principal := principalFromCtx(ctx)
		for _, nodeID := range trashed {
			details := map[string]any{"assetId": nodeID, "removeFromDevices": removeFromDevices, "reviewList": true}
			if err := s.audit.WriteActorAudit(auditCtx, principal, auditPkg.EventAssetTrashed, "asset", strconv.FormatInt(nodeID, 10), details); err != nil {
				s.log.Warn("failed to write actor audit for asset trash", "error", err)
			}
		}
		details := map[string]any{"action": in.Body.Action, "nodeIds": done}
		if len(withdrawn) > 0 {
			details["withdrawnNodeIds"] = withdrawn
		}
		if err := s.audit.WriteActorAudit(auditCtx, principal, auditPkg.EventRetireActions, "retire_candidate", "", details); err != nil {
			return nil, huma.Error500InternalServerError("write audit", err)
		}
	}
	return out, nil
}

// runRetireAction runs one item in one writer transaction, so every guard is
// read in the transaction that acts on it.
func (s *Server) runRetireAction(ctx context.Context, id int64, action string, userID int64, removeFromDevices bool) (int64, []int64, error) {
	moveCtx, moves := pipeline.WithMoveLog(ctx)
	var nodeID int64
	var refused error
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		c, err := q.GetRetireCandidate(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return retireRefusal{msg: "candidate not found"}
		}
		if err != nil {
			return err
		}
		nodeID = c.NodeID
		err = s.applyRetireActionTx(moveCtx, q, c, action, userID, removeFromDevices, moves)
		var refusal retireRefusal
		if errors.As(err, &refusal) && refusal.withdraw {
			// Commit the withdrawal, then report the refusal.
			refused = refusal
			if _, err = q.ResolveRetireCandidate(ctx, sqlcgen.ResolveRetireCandidateParams{ID: c.ID, State: retire.StateWithdrawn}); err == nil {
				err = q.MarkPublishDirty(ctx, c.NodeID)
			}
		}
		// Closing a device delete, by action or withdrawal, stops it hiding
		// the file.
		if err == nil && c.Trigger == retire.TriggerDeviceDelete {
			return q.MarkPublishDirty(ctx, c.NodeID)
		}
		return err
	})
	if err != nil {
		moves.Undo(s.guard, s.log)
		return nodeID, nil, err
	}
	return nodeID, moves.Trashed(), refused
}

func (s *Server) applyRetireActionTx(ctx context.Context, q *sqlcgen.Queries, c sqlcgen.RetireCandidate, action string,
	userID int64, removeFromDevices bool, moves *pipeline.MoveLog,
) error {
	switch {
	case !s.publishingOn():
		return retireRefusal{msg: "publishing is off"}
	case c.State != retire.StateOpen:
		return retireRefusal{msg: "this candidate is already closed"}
	case action == retireActionTrash && c.Trigger == retire.TriggerUsedInFinal:
		return retireRefusal{msg: "a clip used in a film is never trashed here"}
	case action == retireActionUnpublish && c.Trigger == retire.TriggerRejected:
		// A rejected file is hidden already, and a manual unpublish would
		// keep it hidden after the flag is cleared (docs/curation.md 6.1).
		return retireRefusal{msg: "a rejected file is already hidden; keep it or move it to the trash"}
	}

	facts, err := retire.LoadFactsFor(ctx, q, []int64{c.NodeID})
	if err != nil {
		return err
	}
	if _, ok := facts.Reason(c.Trigger, c.NodeID, retire.ParseEvidence(c.EvidenceJson)); !ok {
		// A device delete is withdrawn only by its device: a trashed file
		// must stay hidden if it is restored.
		return retireRefusal{
			msg:      "the reason for listing this file no longer holds",
			withdraw: c.Trigger != retire.TriggerDeviceDelete,
		}
	}

	var state string
	switch action {
	case retireActionKeep:
		state = retire.StateKept
		// A clip hidden for review shows again.
		if err := q.MarkPublishDirty(ctx, c.NodeID); err != nil {
			return err
		}
	case retireActionUnpublish:
		state = retire.StateUnpublished
		if err := applyPublishActionTx(ctx, q, c.NodeID, publishActionUnpublish, userID); err != nil {
			return err
		}
		cleared, err := clearEditPublishTx(ctx, q, c.NodeID, userID)
		if err != nil {
			return err
		}
		for _, nodeID := range append(cleared, c.NodeID) {
			if err := q.MarkPublishDirty(ctx, nodeID); err != nil {
				return err
			}
		}
	case retireActionTrash:
		state = retire.StateTrashed
		if facts.UsedInFinal(c.NodeID) {
			return retireRefusal{msg: "this file is used in a film, so it is never trashed here"}
		}
		before := len(moves.Trashed())
		if _, err := pipeline.TrashAssetTx(ctx, q, s.guard, s.log, c.NodeID, false, pipeline.WithArchiveMove()); err != nil {
			return err
		}
		// The trash takes companions (a camera JPEG included) and exports
		// along. Check what it really took; refusing rolls it all back.
		now := moves.Trashed()[before:]
		took, err := retire.LoadFactsFor(ctx, q, now)
		if err != nil {
			return err
		}
		if took.AnyUsedInFinal(now) {
			return retireRefusal{msg: "a companion or export of this file is used in a film, so it is not trashed here"}
		}
		if removeFromDevices {
			if err := pipeline.QueueDeviceRemovalsTx(ctx, q, now); err != nil {
				return err
			}
		}
	default:
		return retireRefusal{msg: "unknown action"}
	}
	_, err = q.ResolveRetireCandidate(ctx, sqlcgen.ResolveRetireCandidateParams{
		ID: c.ID, State: state, ResolvedBy: sql.NullInt64{Int64: userID, Valid: userID != 0},
	})
	return err
}
