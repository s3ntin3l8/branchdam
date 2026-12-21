package httpapi

import (
	"context"
	"database/sql"
	"errors"

	"github.com/danielgtaylor/huma/v2"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/metadata"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/projectfile"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	syncpkg "github.com/s3ntin3l8/branchdam/internal/sync"
)

// --- /api/v1/assets/{id}/sync-status ---

type syncStateDTO struct {
	Remote        string  `json:"remote"`
	SyncStatus    string  `json:"syncStatus"`
	RemoteAssetID *string `json:"remoteAssetId,omitempty"`
	LastError     *string `json:"lastError,omitempty"`
	LastAttemptAt *int64  `json:"lastAttemptAt,omitempty"`
	RetryCount    int64   `json:"retryCount"`
	// Exhausted is true once a PUSH_FAILED row's retry_count has reached
	// syncpkg.DefaultMaxSyncRetries -- ResetRemoteSyncStateFailed's automatic
	// worker recovery (#182) will no longer re-claim it, so the row is
	// permanently abandoned short of an explicit operator retry via
	// POST /api/v1/assets/{id}/sync/retry.
	//
	// This is always measured against the package default, not a given
	// Worker's effective w.maxRetries -- SetMaxRetries has no production
	// caller today (no config wires a non-default bound to any Worker), so
	// the two can't currently diverge. If that ever changes, this flag needs
	// the effective per-remote bound plumbed in instead of assuming the
	// default; RetryCount is exposed raw precisely so a caller can already
	// compare it against any bound without waiting on that.
	Exhausted bool `json:"exhausted"`
}

type AssetSyncStatusInput struct {
	ID int64 `path:"id"`
}

type AssetSyncStatusOutput struct {
	Body struct {
		Sync []syncStateDTO `json:"sync"`
	}
}

func (s *Server) handleAssetSyncStatus(ctx context.Context, in *AssetSyncStatusInput) (*AssetSyncStatusOutput, error) {
	node, err := s.db.Reader.GetMediaNodeByID(ctx, in.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("asset not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get asset", err)
	}
	// Matches handleSyncRetry and handleInheritMetadata, both of which 404 an
	// ARCHIVED node -- these three handlers sit adjacent and previously
	// disagreed on this for no reason; an ARCHIVED node's sync history isn't
	// meaningful to surface as if it were live.
	if node.LifecycleState == "ARCHIVED" {
		return nil, huma.Error404NotFound("asset not found")
	}
	rows, err := s.db.Reader.ListRemoteSyncStateByNode(ctx, in.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("list sync state", err)
	}
	out := &AssetSyncStatusOutput{}
	out.Body.Sync = make([]syncStateDTO, len(rows))
	for i, r := range rows {
		dto := syncStateDTO{Remote: r.Remote, SyncStatus: r.SyncStatus, RetryCount: r.RetryCount}
		if r.RemoteAssetID.Valid {
			dto.RemoteAssetID = &r.RemoteAssetID.String
		}
		if r.LastError.Valid {
			dto.LastError = &r.LastError.String
		}
		if r.LastAttemptAt.Valid {
			dto.LastAttemptAt = &r.LastAttemptAt.Int64
		}
		dto.Exhausted = r.SyncStatus == "PUSH_FAILED" && r.RetryCount >= syncpkg.DefaultMaxSyncRetries
		out.Body.Sync[i] = dto
	}
	return out, nil
}

// --- /api/v1/assets/{id}/sync/retry ---

type SyncRetryInput struct {
	ID int64 `path:"id"`
}

type SyncRetryOutput struct {
	Body struct {
		Requeued int64 `json:"requeued"`
	}
}

func (s *Server) handleSyncRetry(ctx context.Context, in *SyncRetryInput) (*SyncRetryOutput, error) {
	node, err := s.db.Reader.GetMediaNodeByID(ctx, in.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("asset not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get asset", err)
	}
	if node.LifecycleState == "ARCHIVED" {
		return nil, huma.Error404NotFound("asset not found")
	}

	var requeued int64
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		// Read + re-claim inside ONE write transaction on the writer pool's
		// single connection. A concurrent ProcessPending that claims the same
		// row (PUSH_FAILED -> PUSHING) cannot interleave between the read and
		// the upsert and be regressed back to PENDING_CLOUD_PUSH (which would
		// duplicate the push) -- the writer connection serializes the two.
		rows, err := q.ListRemoteSyncStateByNode(ctx, in.ID)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if r.SyncStatus != "PUSH_FAILED" {
				continue
			}
			// ManualRetryRemoteSyncState, not UpsertRemoteSyncState: this also
			// resets retry_count to 0, so the operator's explicit retry restores
			// a full automatic-retry budget rather than buying exactly one more
			// attempt before immediately re-hitting ResetRemoteSyncStateFailed's
			// bound on the very next failure (#182).
			if err := q.ManualRetryRemoteSyncState(ctx, sqlcgen.ManualRetryRemoteSyncStateParams{
				NodeID: r.NodeID, Remote: r.Remote,
			}); err != nil {
				return err
			}
			requeued++
		}
		return nil
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("requeue failed sync", err)
	}
	out := &SyncRetryOutput{}
	out.Body.Requeued = requeued
	return out, nil
}

// --- /api/v1/assets/{id}/inherit-metadata ---

type InheritMetadataInput struct {
	ID     int64 `path:"id"`
	DryRun bool  `query:"dryRun" doc:"Report the tags that would be written without touching the file or the database"`
}

type InheritMetadataOutput struct {
	Body struct {
		Inherited map[string]string `json:"inherited"`
		// DryRun echoes the request flag; on a dry run Inherited is the
		// planned tag set and nothing was written.
		DryRun bool `json:"dryRun,omitempty"`
		// ParentID / ParentFileName name the winning parent the tags come
		// from. Set on dry runs only, for the confirmation preview.
		ParentID       int64  `json:"parentId,omitempty"`
		ParentFileName string `json:"parentFileName,omitempty"`
	}
}

func (s *Server) inheritDeps() pipeline.InheritDeps {
	return pipeline.InheritDeps{
		DB:     s.db,
		Guard:  s.guard,
		Prober: s.prober,
		Log:    s.log,

		CameraNames: s.cameraNames,
	}
}

func (s *Server) autoInherit(ctx context.Context, childNodeID int64) bool {
	if cfg := s.cfg(); cfg != nil && !cfg.Metadata.AutoInherit {
		return false
	}
	if s.prober == nil || !s.prober.HasExiftool() {
		return false
	}
	detachedCtx := context.WithoutCancel(ctx)
	res, err := pipeline.InheritMetadataResult(detachedCtx, s.inheritDeps(), childNodeID)
	if err != nil {
		var rErr *pipeline.ErrPostWriteRefreshFailed
		switch {
		case errors.As(err, &rErr):
			s.log.Error("auto-inherit: CRITICAL: metadata written to disk but post-write refresh failed; retrying immediate fallback refresh to prevent version collision", "targetNodeID", childNodeID, "err", err)
			node, nErr := s.db.Reader.GetMediaNodeByID(detachedCtx, childNodeID)
			if nErr == nil {
				_ = pipeline.RefreshNodeAfterInPlaceWrite(detachedCtx, s.db, s.guard, node)
			}
		case pipeline.IsExpectedInheritSkip(err):
			// Not an inheritance child, read-only tier, project file, or missing: nothing to stamp.
		default:
			s.log.Warn("auto-inherit metadata failed", "targetNodeID", childNodeID, "err", err)
		}
		return false
	}
	return res.PlaceStamped
}

// handleInheritMetadata copies identity metadata (EXIF/XMP, spec Pillar 4)
// from a node's winning parent edge into the child's file on disk, on demand.
// This is the project's first real filesystem writer: storage.Guard.CheckWrite
// is called BEFORE any exiftool subprocess, and a read-only location (Tier 3
// is writable by default; readOnly: true is opt-in for archive-only
// deployments) or a Tier-3-resolved parent edge is refused with 409.
//
// With ?dryRun=1 the same eligibility checks run (including the Guard write
// check) and the planned tags are returned, but nothing is written.
func (s *Server) handleInheritMetadata(ctx context.Context, in *InheritMetadataInput) (*InheritMetadataOutput, error) {
	out := &InheritMetadataOutput{}
	var tags map[string]string
	var err error
	if in.DryRun {
		var plan *pipeline.InheritPlan
		if plan, err = pipeline.PlanInheritMetadata(ctx, s.inheritDeps(), in.ID); err == nil {
			tags = plan.Tags
			out.Body.DryRun = true
			out.Body.ParentID = plan.Parent.ID
			out.Body.ParentFileName = plan.Parent.FileName
		}
	} else {
		tags, err = pipeline.InheritMetadata(ctx, s.inheritDeps(), in.ID)
	}
	if err != nil {
		if errors.Is(err, pipeline.ErrNodeNotFound) {
			return nil, huma.Error404NotFound("asset not found")
		}
		if errors.Is(err, pipeline.ErrIsProjectFile) {
			return nil, huma.Error409Conflict("cannot inherit metadata into a project file")
		}
		if errors.Is(err, pipeline.ErrIsCompanionFile) {
			return nil, huma.Error409Conflict("cannot inherit metadata into a camera companion file")
		}
		if errors.Is(err, pipeline.ErrChildMissing) {
			return nil, huma.Error409Conflict("asset is MISSING: its file is not on disk")
		}
		if errors.Is(err, pipeline.ErrChildTrashed) {
			return nil, huma.Error409Conflict("asset is TRASHED: restore it before inheriting metadata")
		}
		if errors.Is(err, pipeline.ErrChildFileNotFound) {
			return nil, huma.Error409Conflict("asset's file is not on disk at its recorded path")
		}
		if errors.Is(err, pipeline.ErrChildFileUnreadable) {
			return nil, huma.Error409Conflict("asset's file cannot be opened at its recorded path")
		}
		var roErr *storage.ErrReadOnlyTier
		if errors.As(err, &roErr) {
			return nil, huma.Error409Conflict("cannot inherit metadata into a read-only location (tier " + roErr.Tier + ")")
		}
		var unkErr *storage.ErrUnknownLocation
		if errors.As(err, &unkErr) {
			return nil, huma.Error422UnprocessableEntity(unkErr.Error())
		}
		if errors.Is(err, pipeline.ErrIneligibleParent) {
			return nil, huma.Error409Conflict("cannot inherit from a Tier-3-resolved or non-ancestry (duplicate/sidecar) parent edge")
		}
		if errors.Is(err, pipeline.ErrNoParent) {
			return nil, huma.Error409Conflict("asset has no resolved parent edge to inherit from")
		}
		var parentErr *pipeline.ErrParentUnavailable
		if errors.As(err, &parentErr) {
			return nil, huma.Error409Conflict("parent asset is " + parentErr.State + ", not a usable identity source")
		}
		if errors.Is(err, probe.ErrToolUnavailable) {
			return nil, huma.Error503ServiceUnavailable("exiftool not available")
		}
		return nil, huma.Error500InternalServerError("inherit metadata", err)
	}

	out.Body.Inherited = tags
	return out, nil
}

var validParentRelationships = pipeline.ValidParentRelationships

func pickWinningParent(edges []sqlcgen.MediaEdge) *sqlcgen.MediaEdge {
	return pipeline.PickWinningParent(edges)
}

func hasResolvedButIneligibleParent(edges []sqlcgen.MediaEdge) bool {
	return pipeline.HasResolvedButIneligibleParent(edges)
}

func loadTagSet(ctx context.Context, q *sqlcgen.Queries, node sqlcgen.MediaNode) (metadata.TagSet, error) {
	return pipeline.LoadTagSet(ctx, q, node)
}

// --- /api/v1/edges ---

type CreateEdgeInput struct {
	Body struct {
		SourceNodeID     int64  `json:"sourceNodeId" doc:"Source node ID (parent)"`
		TargetNodeID     int64  `json:"targetNodeId" doc:"Target node ID (child)"`
		RelationshipType string `json:"relationshipType" doc:"Relationship type"`
	}
}

type CreateEdgeOutput struct {
	Body edgeDTO
}

func (s *Server) handleCreateEdge(ctx context.Context, in *CreateEdgeInput) (*CreateEdgeOutput, error) {
	return s.createManualEdge(ctx, in.Body.SourceNodeID, in.Body.TargetNodeID, in.Body.RelationshipType, reviewSourceHuman)
}

// createManualEdge is POST /api/v1/edges and the MCP create_edge tool.
// source is reviewSourceHuman from REST and reviewSourceAssistant from MCP.
// The Body copy keeps the validation that follows identical for both callers.
func (s *Server) createManualEdge(ctx context.Context, sourceNodeID, targetNodeID int64, relationshipType, reviewSource string) (*CreateEdgeOutput, error) {
	in := &CreateEdgeInput{}
	in.Body.SourceNodeID = sourceNodeID
	in.Body.TargetNodeID = targetNodeID
	in.Body.RelationshipType = relationshipType
	if in.Body.SourceNodeID == in.Body.TargetNodeID {
		return nil, huma.Error422UnprocessableEntity("self-loop edge is forbidden")
	}

	// The full schema-legal set (media_edges.relationship_type's CHECK
	// constraint, graph.IsValidRelationshipType) -- a superset of
	// validParentRelationships below, which narrows to the subset
	// inherit-metadata may treat as identity ancestry.
	if !graph.IsValidRelationshipType(in.Body.RelationshipType) {
		return nil, huma.Error422UnprocessableEntity("invalid relationship type")
	}

	// #199: a manual edge must not use a project file as the CHILD/target of
	// an identity-ancestry relationship (.drp/.fcpxml/.edl/.dam.json/.prproj,
	// whatever internal/projectfile's registry recognizes). That specific
	// shape is the exiftool hazard: it would pass pickWinningParent's filters
	// (its validParentRelationships) and make handleInheritMetadata run
	// exiftool's write in-place against the project archive
	// (s.prober.WriteTags always targets the CHILD's file path -- see below).
	// The refusal is scoped to those identity-ancestry relationship types:
	// PROJECT_SIDECAR *legitimately* targets a project file
	// (ProjectSidecarResolver.Resolve always makes the project file the
	// edge's child, the media node its source/parent), and DUPLICATE_OF is a
	// symmetric relationship a user may reasonably want between two project
	// files. Both are excluded from validParentRelationships, so neither can
	// ever reach pickWinningParent/handleInheritMetadata regardless of which
	// endpoint is a project file.
	//
	// There is deliberately NO source-side (parent) project-file refusal.
	// loadTagSet (below) reads a node's tags entirely from the DB
	// (ListNodeMetadata + promoted columns) -- inherit-metadata never runs
	// exiftool against the PARENT's file at all, only WriteTags against the
	// child's. A DERIVED_FROM/FINAL_EXPORT/PROXY_OF edge with a project file
	// as the parent (e.g. "this export is the FINAL_EXPORT of this .drp
	// project") is therefore hazard-free and legitimate -- refusing it would
	// only block a real ManualLinkModal use case for no safety benefit. An
	// earlier version of this check refused it unconditionally; removed after
	// review traced the actual write path and found no hazard on that side.
	//
	// Also refuses an ARCHIVED endpoint on either side (#115): it passes the
	// existence/FK check but a manual edge to/from it is never traversed by
	// anything, so it's a dead write masquerading as a real link.
	target, err := s.db.Reader.GetMediaNodeByID(ctx, in.Body.TargetNodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("target asset not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get target asset", err)
	}
	if target.LifecycleState == "ARCHIVED" {
		return nil, huma.Error404NotFound("target asset not found")
	}
	if _, ok := projectfile.GetParser(target.FilePath); ok && validParentRelationships[in.Body.RelationshipType] {
		return nil, huma.Error422UnprocessableEntity("cannot create an identity-ancestry edge targeting a project file")
	}
	source, err := s.db.Reader.GetMediaNodeByID(ctx, in.Body.SourceNodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("source asset not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get source asset", err)
	}
	if source.LifecycleState == "ARCHIVED" {
		return nil, huma.Error404NotFound("source asset not found")
	}

	var createdEdge sqlcgen.MediaEdge
	// prior is the row CreateManualMediaEdge's ON CONFLICT upsert is about to
	// overwrite, if the (source, target, relationship) triple already exists
	// (e.g. a resolver's NEEDS_REVIEW guess the user is now linking by hand).
	// It feeds the audit row's previousState / previousReviewedBy /
	// previousReviewedAt; hadPrior=false means a fresh insert, and the audit
	// row then carries none of those keys.
	var prior sqlcgen.MediaEdge
	var hadPrior bool
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		wouldCycle, err := q.WouldCreateCycle(ctx, sqlcgen.WouldCreateCycleParams{
			ParentNodeID: in.Body.SourceNodeID,
			ChildNodeID:  in.Body.TargetNodeID,
		})
		if err != nil {
			return err
		}
		if wouldCycle {
			return huma.Error409Conflict("creating this edge would close a cycle")
		}

		existing, err := q.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
			SourceNodeID:     in.Body.SourceNodeID,
			TargetNodeID:     in.Body.TargetNodeID,
			RelationshipType: in.Body.RelationshipType,
		})
		switch {
		case err == nil:
			prior, hadPrior = existing, true
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		if hadPrior && reviewSource == reviewSourceAssistant && assistantBlocked(prior) {
			return huma.Error409Conflict("a human review cannot be overwritten by an assistant")
		}

		edge, err := q.CreateManualMediaEdge(ctx, sqlcgen.CreateManualMediaEdgeParams{
			SourceNodeID:     in.Body.SourceNodeID,
			TargetNodeID:     in.Body.TargetNodeID,
			RelationshipType: in.Body.RelationshipType,
			ReviewedBy:       reviewerName(ctx),
			ReviewSource:     reviewSourceValue(reviewSource),
		})
		if err != nil {
			return err
		}
		createdEdge = edge
		// A manual edge is CONFIRMED at insert time (CreateManualMediaEdge) --
		// the same review_state write confirm/reject makes, so it needs the
		// same graph_status recompute or the target node stays UNLINKED
		// despite now having a confirmed parent.
		return recomputeGraphStatus(ctx, q, in.Body.TargetNodeID)
	})
	if err != nil {
		var humaErr huma.StatusError
		if errors.As(err, &humaErr) {
			return nil, humaErr
		}
		return nil, huma.Error500InternalServerError("create manual edge", err)
	}

	// #585: a manual edge is born CONFIRMED, so it is recorded as the same
	// edge.review_confirmed decision a confirm writes, marked
	// source=manual. The common keys describe the edge as created (its
	// resolver is "manual"); reviewState comes from the RETURNING row, i.e.
	// the database. previousState, previousReviewedBy and
	// previousReviewedAt describe the row the upsert replaced when the
	// triple already existed (the reviewer keys formatted exactly as reset
	// formats them, via addPreviousReview), so overwriting a prior human
	// decision keeps who made it and when. All three are omitted for a
	// fresh insert: there was no prior row, so there is no previous state
	// to report (an empty string would read as a state).
	details := edgeAuditDetails(createdEdge)
	if hadPrior {
		details["previousState"] = prior.ReviewState
		addPreviousReview(details, prior)
		if prior.ReviewSource.Valid {
			details["previousReviewSource"] = prior.ReviewSource.String
		}
	}
	details["reviewState"] = createdEdge.ReviewState
	if createdEdge.ReviewSource.Valid {
		details["reviewSource"] = createdEdge.ReviewSource.String
	}
	details["source"] = "manual"
	s.writeEdgeAudit(ctx, auditPkg.EventEdgeReviewConfirmed, createdEdge.ID, details)
	if createdEdge.Tier != 3 && pipeline.ValidParentRelationships[createdEdge.RelationshipType] {
		s.autoInherit(ctx, in.Body.TargetNodeID)
	}
	// A manual DERIVED_FROM edge can be a panorama's anchor; see confirmEdge.
	s.resolvePanoramaAfterEdgeConfirm(ctx, createdEdge, in.Body.TargetNodeID)
	if s.hub != nil {
		s.hub.Broadcast()
	}

	out := &CreateEdgeOutput{}
	out.Body = edgeDTO{
		ID:               createdEdge.ID,
		SourceNodeID:     createdEdge.SourceNodeID,
		TargetNodeID:     createdEdge.TargetNodeID,
		RelationshipType: createdEdge.RelationshipType,
		Confidence:       createdEdge.Confidence,
		ReviewState:      createdEdge.ReviewState,
		Resolver:         createdEdge.Resolver,
		ReviewSource:     reviewSourceString(createdEdge.ReviewSource),
	}
	return out, nil
}
