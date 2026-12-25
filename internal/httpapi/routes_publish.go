package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/publish"
)

// The publish routes (docs/curation.md 7.1). All are for a signed-in admin:
// never a device, never an assistant.

const (
	publishActionPublish   = "publish"
	publishActionUnpublish = "unpublish"
	publishActionPin       = "pin"
	publishActionUnpin     = "unpin"
	publishActionClear     = "clear"

	publishStatePublished    = "published"
	publishStateNotPublished = "not_published"

	// publishReasonRuleError is the reason of a held file: a rule that could
	// change its decision cannot run.
	publishReasonRuleError = "rule_error"
)

func (s *Server) registerPublishRoutes(api huma.API) {
	huma.Post(api, "/api/v1/publish/overrides", s.handlePublishOverrides)
	huma.Get(api, "/api/v1/assets/{id}/publish", s.handleGetAssetPublish)
	huma.Post(api, "/api/v1/assets/{id}/move-to-archive", s.handleMoveToArchive)
}

type PublishOverridesInput struct {
	Body struct {
		IDs     []int64          `json:"ids,omitempty"`
		Filter  *BulkAssetFilter `json:"filter,omitempty"`
		AfterID int64            `json:"afterId,omitempty" minimum:"0"`
		Action  string           `json:"action" enum:"publish,unpublish,pin,unpin,clear"`
	}
}

type PublishOverridesOutput struct {
	Body struct {
		Total     int              `json:"total"`
		Succeeded int              `json:"succeeded"`
		Failed    int              `json:"failed"`
		Errors    []BulkAssetError `json:"errors"`
		// Cleared lists the edits whose manual publish an unpublish of their
		// original removed.
		Cleared     []int64 `json:"cleared"`
		HasMore     bool    `json:"hasMore"`
		NextAfterID int64   `json:"nextAfterId,omitempty"`
	}
}

type publishRuleDTO struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type publishStateDTO struct {
	NodeID int64            `json:"nodeId"`
	State  string           `json:"state" enum:"published,not_published"`
	Reason string           `json:"reason" enum:"manual_publish,manual_unpublish,original_unpublished,rejected,device_deleted,original_published,rule,adopted,not_selected,replaced_by_edit,raw,older_edit_version,not_active,companion,published_copy,rule_error,awaiting_export,in_review"`
	Rules  []publishRuleDTO `json:"rules"`
	// Choice is this file's own manual choice, "" when it has none; Pinned
	// keeps the original published beside its edits.
	Choice string `json:"choice" enum:",publish,unpublish"`
	Pinned bool   `json:"pinned"`
	// Detail says why a RAW's preview is not published, or was not updated.
	Detail string `json:"detail,omitempty"`
	// AwaitingExport: the file has develop settings or catalog edits and no
	// export. Outdated: they changed after its newest export.
	AwaitingExport bool `json:"awaitingExport"`
	Outdated       bool `json:"outdated"`
	// Move is "available" for a file in exports that publishing does not
	// manage, and "pending" while one moved to the archive waits to be
	// removed. MoveNote says why an earlier move left the file there.
	Move     string `json:"move,omitempty" enum:"available,pending"`
	MoveNote string `json:"moveNote,omitempty"`
	// MoveFinal says an available move may file it as a final: only a video
	// can be one.
	MoveFinal bool `json:"moveFinal,omitempty"`
}

type AssetPublishInput struct {
	ID int64 `path:"id"`
}

type AssetPublishOutput struct {
	Body publishStateDTO
}

func (s *Server) requirePublishAdmin(ctx context.Context) (int64, error) {
	actor, err := s.enrichmentActor(ctx)
	if err != nil {
		return 0, err
	}
	if actor.Source != "user" || !s.callerIsAdmin(ctx) {
		return 0, huma.Error403Forbidden("publishing is managed by an admin")
	}
	return actor.UserID, nil
}

func (s *Server) handleGetAssetPublish(ctx context.Context, in *AssetPublishInput) (*AssetPublishOutput, error) {
	if _, err := s.requirePublishAdmin(ctx); err != nil {
		return nil, err
	}
	if err := s.enrichmentNode(ctx, in.ID); err != nil {
		return nil, err
	}
	var group publish.Group
	var rules []publish.RuleDef
	var row sqlcgen.PublishedCopy
	// One snapshot: the group is read in several queries.
	err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		group, err = publish.LoadGroup(ctx, q, in.ID, false)
		if err != nil {
			return err
		}
		rules, err = publish.LoadRules(ctx, q)
		if err != nil {
			return err
		}
		row, err = q.GetPublishedCopyBySource(ctx, in.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
	if errors.Is(err, publish.ErrGroupTooLarge) {
		return nil, huma.Error422UnprocessableEntity("this asset's group is too large to evaluate")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("load publish group", err)
	}
	outcome := publish.SetOf(group).Decide(ctx, s.publishRuleNodeIDs, rules)
	for id, err := range outcome.Errors {
		s.log.Warn("publish: rule query failed", "collectionID", id, "err", err)
	}
	decision, ok := outcome.Decisions[in.ID]
	if !ok {
		return nil, huma.Error500InternalServerError("asset is missing from its publish group", nil)
	}
	dto := publishStateDTO{
		NodeID: in.ID, State: publishStateNotPublished, Reason: string(decision.Reason),
		Rules: make([]publishRuleDTO, 0, len(outcome.Rules[in.ID])),
	}
	published := decision.Published
	if outcome.Held[in.ID] {
		// The reconciler leaves the file as it is, so report what is there.
		published = row.State == publish.StatePublished
		dto.Reason = publishReasonRuleError
	}
	if published {
		dto.State = publishStatePublished
	}
	override, err := s.db.Reader.GetPublishOverride(ctx, in.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error500InternalServerError("load publish override", err)
	}
	dto.Choice = strings.ToLower(override.Action.String)
	dto.Pinned = override.Pinned == 1
	if decision.Published && !outcome.Held[in.ID] && row.Method == publish.MethodPreview && row.Error != "" {
		dto.Detail = row.Error
		if row.State == publish.StateRemoved && publish.IsAwaitingExport(row.Error) {
			dto.State, dto.Reason = publishStateNotPublished, string(publish.ReasonAwaitingExport)
		}
	}
	edit, err := s.db.Reader.GetEditState(ctx, in.ID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return nil, huma.Error500InternalServerError("load edit state", err)
	default:
		dto.AwaitingExport = edit.HasExport == 0
		dto.Outdated = edit.HasExport != 0 && edit.SettingsAt > edit.ExportedAt
	}
	if dto.Move, dto.MoveNote, dto.MoveFinal, err = s.moveState(ctx, in.ID); err != nil {
		return nil, huma.Error500InternalServerError("check move to archive", err)
	}
	for _, r := range outcome.Rules[in.ID] {
		dto.Rules = append(dto.Rules, publishRuleDTO{ID: r.ID, Name: r.Name})
	}
	return &AssetPublishOutput{Body: dto}, nil
}

func (s *Server) handlePublishOverrides(ctx context.Context, in *PublishOverridesInput) (*PublishOverridesOutput, error) {
	userID, err := s.requirePublishAdmin(ctx)
	if err != nil {
		return nil, err
	}
	targets, mode, hasMore, nextAfterID, err := s.resolveBulkTargets(ctx, in.Body.IDs, in.Body.Filter, in.Body.AfterID, maxBulkFilterBatch)
	if err != nil {
		return nil, err
	}

	// One transaction, so an unpublish and the publish choices it clears
	// commit together.
	var applied, cleared []int64
	errs := []BulkAssetError{}
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, id := range targets {
			node, err := q.GetMediaNodeByID(ctx, id)
			if errors.Is(err, sql.ErrNoRows) || (err == nil && node.LifecycleState == "ARCHIVED") {
				errs = append(errs, BulkAssetError{NodeID: id, Error: "asset not found"})
				continue
			}
			if err != nil {
				return err
			}
			if err := applyPublishActionTx(ctx, q, id, in.Body.Action, userID); err != nil {
				return err
			}
			if err := q.MarkPublishDirty(ctx, id); err != nil {
				return err
			}
			applied = append(applied, id)
		}
		if in.Body.Action != publishActionUnpublish {
			return nil
		}
		// After every target, so the order of a batch does not matter.
		for _, id := range applied {
			ids, err := clearEditPublishTx(ctx, q, id, userID)
			if errors.Is(err, publish.ErrGroupTooLarge) {
				return huma.Error422UnprocessableEntity("an asset's group is too large to unpublish")
			}
			if err != nil {
				return err
			}
			for _, clearedID := range ids {
				if err := q.MarkPublishDirty(ctx, clearedID); err != nil {
					return err
				}
			}
			cleared = append(cleared, ids...)
		}
		return nil
	})
	if err != nil {
		var status huma.StatusError
		if errors.As(err, &status) {
			return nil, status
		}
		return nil, huma.Error500InternalServerError("set publish overrides", err)
	}
	slices.Sort(cleared)
	cleared = slices.Compact(cleared)

	if len(applied) > 0 {
		if s.hub != nil {
			s.hub.Broadcast()
		}
		if s.audit != nil {
			details := map[string]any{"action": in.Body.Action, "mode": mode, "nodeIds": applied}
			if len(cleared) > 0 {
				details["clearedPublish"] = cleared
			}
			auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bulkAuditTimeout)
			defer cancel()
			if err := s.audit.WriteActorAudit(auditCtx, principalFromCtx(ctx), auditPkg.EventPublishOverridesChanged, "media_node", "", details); err != nil {
				return nil, huma.Error500InternalServerError("write audit", err)
			}
		}
	}

	out := &PublishOverridesOutput{}
	out.Body.Total = len(targets)
	out.Body.Succeeded = len(applied)
	out.Body.Failed = len(errs)
	out.Body.Errors = errs
	out.Body.Cleared = append([]int64{}, cleared...)
	out.Body.HasMore = hasMore
	out.Body.NextAfterID = nextAfterID
	return out, nil
}

func applyPublishActionTx(ctx context.Context, q *sqlcgen.Queries, id int64, action string, userID int64) error {
	switch action {
	case publishActionPublish, publishActionUnpublish:
		choice := publish.ActionPublish
		if action == publishActionUnpublish {
			choice = publish.ActionUnpublish
		}
		return q.SetPublishAction(ctx, sqlcgen.SetPublishActionParams{
			NodeID: id, Choice: sql.NullString{String: string(choice), Valid: true}, UserID: userID,
		})
	case publishActionPin:
		return q.SetPublishPinned(ctx, sqlcgen.SetPublishPinnedParams{NodeID: id, UserID: userID})
	case publishActionUnpin:
		_, err := q.UnpinPublishOverride(ctx, sqlcgen.UnpinPublishOverrideParams{NodeID: id, UserID: userID})
		return err
	case publishActionClear:
		_, err := q.ClearPublishAction(ctx, sqlcgen.ClearPublishActionParams{NodeID: id, UserID: userID})
		return err
	}
	return huma.Error422UnprocessableEntity("unknown action")
}

// clearEditPublishTx drops the manual publish choices of the other files of
// id's group when id is its original, so none of them stays visible after the
// original is unpublished. It reads the group twice: the live one, and the one
// with trashed and missing files, which keep their choice until they return.
func clearEditPublishTx(ctx context.Context, q *sqlcgen.Queries, id, userID int64) ([]int64, error) {
	var cleared []int64
	for _, allStates := range []bool{false, true} {
		group, err := publish.LoadGroup(ctx, q, id, allStates)
		if err != nil {
			return nil, err
		}
		isOriginal := slices.ContainsFunc(group.Members, func(m publish.Member) bool {
			return m.ID == id && m.Original
		})
		if !isOriginal {
			continue
		}
		for _, m := range group.Members {
			if m.ID == id || m.Action != publish.ActionPublish {
				continue
			}
			n, err := q.ClearManualPublish(ctx, sqlcgen.ClearManualPublishParams{NodeID: m.ID, UserID: userID})
			if err != nil {
				return nil, err
			}
			if n > 0 {
				cleared = append(cleared, m.ID)
			}
		}
	}
	return cleared, nil
}
