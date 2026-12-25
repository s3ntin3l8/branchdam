package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/danielgtaylor/huma/v2"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	attributionusers "github.com/s3ntin3l8/branchdam/internal/users"
)

// --- /api/v1/edges/{id}/confirm and /reject ---

type EdgeReviewInput struct {
	ID int64 `path:"id"`
}

type EdgeReviewOutput struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

const (
	reviewSourceHuman     = "human"
	reviewSourceAssistant = "assistant"
)

func reviewSourceValue(source string) sql.NullString {
	if source == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: source, Valid: true}
}

// assistantBlocked reports a decision an assistant must not undo: an
// explicit human review_source, or a CONFIRMED/REJECTED row with no
// source. The latter is a review written before review_source existed.
// Resolver states (NEEDS_REVIEW, AUTO_ACCEPTED) and assistant decisions
// are not blocked.
func assistantBlocked(edge sqlcgen.MediaEdge) bool {
	if edge.ReviewSource.Valid && edge.ReviewSource.String == reviewSourceHuman {
		return true
	}
	if !edge.ReviewSource.Valid && (edge.ReviewState == "CONFIRMED" || edge.ReviewState == "REJECTED") {
		return true
	}
	return false
}

func reviewSourceString(v sql.NullString) string {
	if !v.Valid {
		return ""
	}
	return v.String
}

func reviewerName(ctx context.Context) sql.NullString {
	p, ok := auth.From(ctx)
	if !ok || p.Name == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: p.Name, Valid: true}
}

// resolveActorUserID resolves the request Principal to a stable
// users.id for attribution (scan_jobs.started_by_user_id,
// media_nodes.uploaded_by_user_id, device_pairings.user_id). Returns 0
// when the request has no usable Principal (an anonymous or unauth'd
// call) -- the caller is expected to leave the column NULL in that case.
// Returns the system user id when attribution is wired but the request
// is a KindMachine / background-attribution edge case the auth layer
// doesn't otherwise expose.
//
// attribution may be nil in tests; the result is 0 in that case (the
// routes that depend on attribution 503 before reaching this helper).
func resolveActorUserID(ctx context.Context, attribution *attributionusers.Service, log *slog.Logger) int64 {
	if attribution == nil {
		return 0
	}
	p, ok := auth.From(ctx)
	if !ok {
		return 0
	}
	if p.Kind != auth.KindUser || !p.Authenticated || p.ExternalUID == "" {
		return 0
	}
	a, err := attribution.ResolveOrCreate(ctx, p)
	if err != nil {
		if log != nil {
			log.Warn("attribution: ResolveOrCreate failed, leaving started_by_user_id NULL", "err", err)
		}
		return 0
	}
	return a.ID
}

// recomputeGraphStatus delegates to graph.RecomputeStatusFromPersistedEdges,
// which now also backs internal/agent's applyEdgeAttached -- see that
// function's doc comment for why this is a distinct computation from
// Engine.ResolveAndCommit's inline status update, and not something to
// "unify" with it.
func recomputeGraphStatus(ctx context.Context, q *sqlcgen.Queries, nodeID int64) error {
	return graph.RecomputeStatusFromPersistedEdges(ctx, q, nodeID)
}

// edgeAuditDetails is the details payload every edge review audit row
// shares (edge.review_confirmed, edge.review_rejected, edge.review_reset,
// and manual creation's edge.review_confirmed): the edge's identity, read
// from edge. It carries no previousState: that is the state a write
// replaced, so each caller adds it from the row as it was before its
// write -- confirm, reject and reset from the pre-write row they read,
// manual creation only when its upsert replaced an existing row (a fresh
// insert has no previous state). Callers add their event-specific keys on
// top.
func edgeAuditDetails(edge sqlcgen.MediaEdge) map[string]any {
	return map[string]any{
		"edgeId":           edge.ID,
		"sourceNodeId":     edge.SourceNodeID,
		"targetNodeId":     edge.TargetNodeID,
		"relationshipType": edge.RelationshipType,
		"resolver":         edge.Resolver,
	}
}

// addPreviousReview adds who last reviewed before (previousReviewedBy) and
// when (previousReviewedAt, unix seconds as stored) to an edge audit
// details payload, each only when the row has it. before is the row as it
// was before the caller's write.
func addPreviousReview(details map[string]any, before sqlcgen.MediaEdge) {
	if before.ReviewedBy.Valid {
		details["previousReviewedBy"] = before.ReviewedBy.String
	}
	if before.ReviewedAt.Valid {
		details["previousReviewedAt"] = before.ReviewedAt.Int64
	}
}

// writeEdgeAudit records a human edge review decision (confirm, reject,
// reset, manual create) in actor_audit against resource ("edge", id) and
// the request's principal. It runs after the decision's transaction has
// committed and is best-effort: a failed audit write is logged, never
// surfaced, so the decision itself is not undone by it.
func (s *Server) writeEdgeAudit(ctx context.Context, event string, edgeID int64, details map[string]any) {
	if s.audit == nil {
		return
	}
	if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), event, "edge", strconv.FormatInt(edgeID, 10), details); err != nil {
		s.log.Warn("failed to write actor audit for edge review", "event", event, "error", err)
	}
}

func (s *Server) handleConfirmEdge(ctx context.Context, in *EdgeReviewInput) (*EdgeReviewOutput, error) {
	if err := s.confirmEdge(ctx, in.ID, reviewSourceHuman); err != nil {
		return nil, err
	}
	out := &EdgeReviewOutput{}
	out.Body.OK = true
	return out, nil
}

// confirmEdge is POST /api/v1/edges/{id}/confirm and the MCP confirm_edge
// tool. source is reviewSourceHuman from REST and reviewSourceAssistant
// from MCP. The audit row uses the request principal, so an MCP confirm
// records the PAT.
func (s *Server) confirmEdge(ctx context.Context, id int64, source string) error {
	var targetNodeID int64
	var confirmedEdge, afterEdge sqlcgen.MediaEdge
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		edge, err := q.GetMediaEdge(ctx, id)
		if err != nil {
			return err
		}
		if source == reviewSourceAssistant && assistantBlocked(edge) {
			return huma.Error409Conflict("a human review cannot be overwritten by an assistant")
		}
		if edge.ReviewState == "NEEDS_REVIEW" && edge.Tier == 3 && edge.Resolver == (graph.HeuristicSpatialTemporalResolver{}).Name() {
			aligned, err := q.CaptureTimesStillAligned(ctx, sqlcgen.CaptureTimesStillAlignedParams{
				ParentID: edge.SourceNodeID, ChildID: edge.TargetNodeID,
			})
			if err != nil {
				return err
			}
			if edge.IsActive == 0 || !aligned {
				return huma.Error409Conflict("capture times changed since this edge was proposed")
			}
		}
		targetNodeID, err = q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{
			ID: id, ReviewedBy: reviewerName(ctx), ReviewSource: reviewSourceValue(source),
		})
		if err != nil {
			return err
		}
		confirmedEdge = edge
		// Read back so the audit row's reviewState is what the database
		// now holds, not a literal this handler assumes it wrote.
		if afterEdge, err = q.GetMediaEdge(ctx, id); err != nil {
			return err
		}
		if afterEdge.ReviewState != edge.ReviewState || afterEdge.IsActive != edge.IsActive {
			if err := dirty.MarkTx(ctx, q, edge.SourceNodeID, edge.TargetNodeID); err != nil {
				return err
			}
		}
		return recomputeGraphStatus(ctx, q, targetNodeID)
	})
	if err != nil {
		var humaErr huma.StatusError
		if errors.As(err, &humaErr) {
			return humaErr
		}
		if errors.Is(err, sql.ErrNoRows) {
			return huma.Error404NotFound("edge not found")
		}
		return huma.Error500InternalServerError("confirm edge", err)
	}
	details := edgeAuditDetails(confirmedEdge)
	details["previousState"] = confirmedEdge.ReviewState
	addPreviousReview(details, confirmedEdge)
	if confirmedEdge.ReviewSource.Valid {
		details["previousReviewSource"] = confirmedEdge.ReviewSource.String
	}
	details["reviewState"] = afterEdge.ReviewState
	if afterEdge.ReviewSource.Valid {
		details["reviewSource"] = afterEdge.ReviewSource.String
	}
	s.writeEdgeAudit(ctx, auditPkg.EventEdgeReviewConfirmed, confirmedEdge.ID, details)
	if confirmedEdge.Tier != 3 && pipeline.ValidParentRelationships[confirmedEdge.RelationshipType] {
		s.autoInherit(ctx, targetNodeID)
	}
	// A confirmed DERIVED_FROM edge can be the anchor graph.PanoramaFramesResolver
	// walks from, so a stitched panorama is resolved again here (after the
	// commit, on the request path, never inside the writer transaction) to
	// propose its other source frames without waiting for a rescan.
	s.resolvePanoramaAfterEdgeConfirm(ctx, afterEdge, targetNodeID)
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return nil
}

// resolvePanoramaAfterEdgeConfirm re-runs lineage resolution for the child of
// a just-confirmed DERIVED_FROM edge when that child is a stitched panorama.
// Failures are logged, not returned: the confirmation itself has committed.
func (s *Server) resolvePanoramaAfterEdgeConfirm(ctx context.Context, edge sqlcgen.MediaEdge, childID int64) {
	if s.engine == nil || edge.RelationshipType != "DERIVED_FROM" || edge.ReviewState != "CONFIRMED" {
		return
	}
	row, err := s.db.Reader.GetMediaNodeByID(ctx, childID)
	if err != nil || !graph.IsPanoramaName(row.FileName, row.FileExt) {
		return
	}
	if row.LifecycleState == "ARCHIVED" || row.LifecycleState == "TRASHED" {
		return
	}
	if _, _, err := s.engine.ResolveAndCommit(ctx, graph.ToNode(row)); err != nil {
		s.log.Warn("resolve panorama frames after edge confirm", "nodeID", childID, "err", err)
	}
}

func (s *Server) handleRejectEdge(ctx context.Context, in *EdgeReviewInput) (*EdgeReviewOutput, error) {
	if err := s.rejectEdge(ctx, in.ID, reviewSourceHuman); err != nil {
		return nil, err
	}
	out := &EdgeReviewOutput{}
	out.Body.OK = true
	return out, nil
}

// rejectEdge is POST /api/v1/edges/{id}/reject and the MCP reject_edge tool.
func (s *Server) rejectEdge(ctx context.Context, id int64, source string) error {
	var rejectedEdge, afterEdge sqlcgen.MediaEdge
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		edge, err := q.GetMediaEdge(ctx, id)
		if err != nil {
			return err
		}
		if source == reviewSourceAssistant && assistantBlocked(edge) {
			return huma.Error409Conflict("a human review cannot be overwritten by an assistant")
		}
		targetNodeID, err := q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{
			ID: id, ReviewedBy: reviewerName(ctx), ReviewSource: reviewSourceValue(source),
		})
		if err != nil {
			return err
		}
		rejectedEdge = edge
		// See confirmEdge: reviewState is read back, not assumed.
		if afterEdge, err = q.GetMediaEdge(ctx, id); err != nil {
			return err
		}
		if afterEdge.ReviewState != edge.ReviewState || afterEdge.IsActive != edge.IsActive {
			if err := dirty.MarkTx(ctx, q, edge.SourceNodeID, edge.TargetNodeID); err != nil {
				return err
			}
		}
		return recomputeGraphStatus(ctx, q, targetNodeID)
	})
	if err != nil {
		var humaErr huma.StatusError
		if errors.As(err, &humaErr) {
			return humaErr
		}
		if errors.Is(err, sql.ErrNoRows) {
			return huma.Error404NotFound("edge not found")
		}
		return huma.Error500InternalServerError("reject edge", err)
	}
	details := edgeAuditDetails(rejectedEdge)
	details["previousState"] = rejectedEdge.ReviewState
	addPreviousReview(details, rejectedEdge)
	if rejectedEdge.ReviewSource.Valid {
		details["previousReviewSource"] = rejectedEdge.ReviewSource.String
	}
	details["reviewState"] = afterEdge.ReviewState
	if afterEdge.ReviewSource.Valid {
		details["reviewSource"] = afterEdge.ReviewSource.String
	}
	s.writeEdgeAudit(ctx, auditPkg.EventEdgeReviewRejected, rejectedEdge.ID, details)
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return nil
}

// --- /api/v1/edges/{id}/reset-review ---

type EdgeResetReviewOutput struct {
	Body struct {
		OK bool `json:"ok"`
		// PreviousState is the human decision that was undone
		// (CONFIRMED or REJECTED); the edge is NEEDS_REVIEW again.
		PreviousState string `json:"previousState"`
	}
}

// handleResetEdgeReview undoes a review decision: a CONFIRMED or REJECTED
// edge goes back to NEEDS_REVIEW (and so back into the audit queue) and
// review_source is cleared with reviewed_at and reviewed_by. The REST
// route is human-only (invariant 6): an admin signed in through the
// web UI. That is a local session or a forward-auth identity (empty
// auth provider). A personal access token and an OAuth access token
// are not that person, even if the principal is an admin. The MCP
// reset_edge_review tool calls resetEdgeReview directly and
// is gated by mcp:review plus an admin user instead of this REST check. It still cannot reset
// a human decision: review_source human, or a CONFIRMED/REJECTED row with
// no source (written before the column existed). Resetting an assistant
// decision is allowed. An assistant reset-then-confirm is not a way around
// the overwrite guard.
// AUTO_ACCEPTED and NEEDS_REVIEW are resolver states, not a decision to
// undo, and that is a 409. The reset is written to actor_audit with the
// decision it undid.
//
// Metadata a confirm already wrote into the child's file (autoInherit)
// stays there; the reset does not rewrite files.
func (s *Server) handleResetEdgeReview(ctx context.Context, in *EdgeReviewInput) (*EdgeResetReviewOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	if p, ok := auth.From(ctx); !ok || !humanWebSession(p) {
		return nil, huma.Error403Forbidden("only a person signed in to the web UI can reset a review decision")
	}
	return s.resetEdgeReview(ctx, in.ID, reviewSourceHuman)
}

// humanWebSession is the REST reset allowlist: a local session, or a
// forward-auth user whose auth provider was left empty. PAT and OAuth
// are machine credentials even when they belong to an admin.
func humanWebSession(p auth.Principal) bool {
	if p.Kind != auth.KindUser || !p.Authenticated {
		return false
	}
	return p.AuthProvider == "" || p.AuthProvider == auth.AuthProviderLocal
}

func (s *Server) resetEdgeReview(ctx context.Context, id int64, source string) (*EdgeResetReviewOutput, error) {
	errNotHumanReviewed := errors.New("edge is not human-reviewed")
	var before sqlcgen.MediaEdge
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		edge, err := q.GetMediaEdge(ctx, id)
		if err != nil {
			return err
		}
		before = edge
		if source == reviewSourceAssistant && assistantBlocked(edge) {
			return huma.Error409Conflict("a human review cannot be reset by an assistant")
		}
		targetNodeID, err := q.ResetMediaEdgeReview(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			// The edge exists (GetMediaEdge found it), so the state
			// guard is what matched nothing.
			return errNotHumanReviewed
		}
		if err != nil {
			return err
		}
		// The guard above matched a human decision, so the state changed.
		if err := dirty.MarkTx(ctx, q, edge.SourceNodeID, edge.TargetNodeID); err != nil {
			return err
		}
		return recomputeGraphStatus(ctx, q, targetNodeID)
	})
	if err != nil {
		var humaErr huma.StatusError
		if errors.As(err, &humaErr) {
			return nil, humaErr
		}
		switch {
		case errors.Is(err, errNotHumanReviewed):
			return nil, huma.Error409Conflict(fmt.Sprintf("edge %d is %s; only a CONFIRMED or REJECTED review can be reset", id, before.ReviewState))
		case errors.Is(err, sql.ErrNoRows):
			return nil, huma.Error404NotFound("edge not found")
		default:
			return nil, huma.Error500InternalServerError("reset edge review", err)
		}
	}

	details := edgeAuditDetails(before)
	details["previousState"] = before.ReviewState
	addPreviousReview(details, before)
	if before.ReviewSource.Valid {
		details["previousReviewSource"] = before.ReviewSource.String
	}
	s.writeEdgeAudit(ctx, auditPkg.EventEdgeReviewReset, before.ID, details)
	if s.hub != nil {
		s.hub.Broadcast()
	}

	out := &EdgeResetReviewOutput{}
	out.Body.OK = true
	out.Body.PreviousState = before.ReviewState
	return out, nil
}
