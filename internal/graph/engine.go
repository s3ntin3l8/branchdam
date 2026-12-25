package graph

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/projectfile"
)

// AutoAcceptThresholdForTier returns the confidence threshold for auto-accepting
// a candidate edge based on its tier: >=0.85 for Tier 3, >=0.90 for Tier 1 and 2.
// Exported so internal/agent can derive an agent-attached edge's review_state the
// same way every other resolver does, rather than accepting one from the payload.
func AutoAcceptThresholdForTier(tier int) float64 {
	if tier == 3 {
		return 0.85
	}
	return 0.90
}

// relationshipTypes is the schema-legal set of media_edges.relationship_type
// values (the column's CHECK constraint). Keep in sync with the schema if it
// ever gains a type.
var relationshipTypes = map[string]bool{
	"DERIVED_FROM":    true,
	"FINAL_EXPORT":    true,
	"PROXY_OF":        true,
	"PROJECT_SIDECAR": true,
	"DUPLICATE_OF":    true,
	"FRAME_OF":        true,
	"CAMERA_PAIR":     true,
	"USED_IN":         true,
}

// AndroidCameraPairResolver is the resolver name branchdam-mobile gives the
// in-camera RAW+JPEG pair it sends as DERIVED_FROM.
const AndroidCameraPairResolver = "android_camera_pair"

// IsValidRelationshipType reports whether rel is a schema-legal
// media_edges.relationship_type.
func IsValidRelationshipType(rel string) bool { return relationshipTypes[rel] }

const (
	// NeedsReviewFloor is the confidence below which a candidate edge is
	// discarded outright rather than queued for review. Exported for the
	// same reason as AutoAcceptThresholdForTier.
	NeedsReviewFloor = 0.50
)

// Engine runs every registered Resolver against a child node, merges their
// candidates, and commits survivors -- the only thing in this package that
// touches the database.
type Engine struct {
	resolvers []Resolver
	db        *db.DB
	lookup    Lookup
	log       *slog.Logger
	// clip, when set (SetClipResolver), proposes CLIP-assisted lineage for
	// a node still UNLINKED after every other resolver (clip.go).
	clip *ClipSimilarityResolver
}

// NewEngine builds an Engine. resolvers are tried in the order given;
// increment 1 registers XMPOriginalDocumentIDResolver and
// FilenameStemResolver (both Tier 2) -- Tier 1/3 resolvers are a Register
// call away later, not a schema change.
func NewEngine(database *db.DB, log *slog.Logger, resolvers ...Resolver) *Engine {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Engine{
		resolvers: resolvers,
		db:        database,
		lookup:    NewLookup(database.Reader),
		log:       log,
	}
}

func (e *Engine) pathRewrites() []config.PathRewrite {
	for _, r := range e.resolvers {
		if ps, ok := r.(*ProjectSidecarResolver); ok {
			return ps.Rewrites()
		}
	}
	return nil
}

// ResolveAndCommit resolves child's lineage edges, then its frame set when a
// FrameSetResolver is registered, then that set's rendered result when a
// FrameSetResultResolver is, then CLIP proposals for what is still unlinked. Returns the edges committed and how many of those are new.
func (e *Engine) ResolveAndCommit(ctx context.Context, child Node) ([]sqlcgen.MediaEdge, int, error) {
	committed, created, err := e.resolveCandidates(ctx, child)
	if err != nil {
		return nil, 0, err
	}
	// resolveCandidates runs every resolver before it writes any edge, so a
	// DERIVED_FROM anchor committed in this pass (an XMP match, say) is
	// invisible to panorama_frames, which reads committed rows. Resolve a
	// panorama once more so its frames are proposed in the same pass.
	if IsPanoramaName(child.FileName, child.FileExt) && slices.ContainsFunc(committed, func(c sqlcgen.MediaEdge) bool {
		return c.RelationshipType == "DERIVED_FROM" && c.TargetNodeID == child.ID && c.Resolver != panoramaFramesResolver
	}) {
		again, n, err := e.resolveCandidates(ctx, child)
		if err != nil {
			return nil, 0, err
		}
		committed = append(committed, again...)
		created += n
	}
	if slices.ContainsFunc(e.resolvers, func(r Resolver) bool { return r.Name() == frameSetResolver }) {
		frames, n, err := e.reconcileFrameSets(ctx, child.ID)
		if err != nil {
			return nil, 0, fmt.Errorf("resolver %s: %w", frameSetResolver, err)
		}
		committed = append(committed, frames...)
		created += n
	}
	if slices.ContainsFunc(e.resolvers, func(r Resolver) bool { return r.Name() == frameSetResultResolver }) {
		results, n, err := e.reconcileFrameSetResults(ctx, child.ID, committed)
		if err != nil {
			return nil, 0, fmt.Errorf("resolver %s: %w", frameSetResultResolver, err)
		}
		committed = append(committed, results...)
		created += n
	}
	return e.withClipProposals(ctx, child, committed, created)
}

// resolveCandidates runs every resolver against child, merges their
// candidates (max confidence per (parent, child, rel), evidence unioned),
// and commits survivors inside one write transaction. Each candidate is
// cycle-checked against the writer's single connection before insert --
// see docs/schema.md fix #7 -- and the upsert itself never downgrades a
// human CONFIRMED/REJECTED decision (media_edges_resolve.sql). A candidate
// matching an already CONFIRMED/REJECTED edge makes UpsertMediaEdge return
// sql.ErrNoRows (its WHERE-gated DO UPDATE emitted no row); that is not an
// error here -- the edge is re-fetched as-is and included in committed, so
// graph_status recomputation below still accounts for it and one
// human-locked edge can never abort resolution for the rest of the node's
// candidates. Returns the edges actually committed (empty if every
// candidate was below needsReviewFloor or would have closed a cycle) and
// how many of those were genuinely new rows, as opposed to an existing edge
// whose confidence/evidence was merely refreshed -- UpsertMediaEdge's
// RETURNING row looks the same either way, so the caller can't tell the two
// apart without this. Backs scan_jobs.edges_created.
func (e *Engine) resolveCandidates(ctx context.Context, child Node) ([]sqlcgen.MediaEdge, int, error) {
	if child.PHash != nil && child.PHashSource == "" && e.db != nil && mediatype.IsVideo(child.FileExt) {
		if src, err := e.db.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{
			NodeID: child.ID,
			Source: "internal",
			Key:    "internal:phash_source",
		}); err == nil {
			child.PHashSource = src
		}
	}
	if e.db != nil && mediatype.IsImage(child.FileExt) {
		loadEditorTags(ctx, e.db.Reader, &child)
	}
	var all []Candidate
	var extractedRefs []projectfile.Reference
	var refsParsed bool
	for _, r := range e.resolvers {
		var (
			candidates []Candidate
			err        error
		)
		if rar, ok := r.(ReferenceAwareResolver); ok {
			var rRefs []projectfile.Reference
			candidates, rRefs, err = rar.ResolveWithReferences(ctx, child, e.lookup)
			if rRefs != nil {
				refsParsed = true
				extractedRefs = append(extractedRefs, rRefs...)
			}
		} else {
			candidates, err = r.Resolve(ctx, child, e.lookup)
		}
		if err != nil {
			return nil, 0, fmt.Errorf("resolver %s: %w", r.Name(), err)
		}
		all = append(all, candidates...)
	}

	clips, err := e.finalClipCandidates(ctx, child)
	if err != nil {
		return nil, 0, err
	}
	all = append(all, clips...)

	var existingRefs []sqlcgen.NodeReference
	var refsErr error
	if e.db != nil && (refsParsed || child.FileExt == "") {
		existingRefs, refsErr = e.db.Reader.ListNodeReferences(ctx, child.ID)
		if refsErr == nil && len(existingRefs) > 0 && child.FileExt == "" {
			all = append(all, resolveEvidenceReferences(ctx, child, existingRefs, e.pathRewrites(), e.lookup)...)
		}
	}

	merged := mergeCandidates(all)

	// Candidates below the floor are skipped inside the transaction; if none
	// reach it there is nothing to write, so don't take the single writer
	// connection at all (every full scan re-resolves every node, and most
	// resolve to nothing).
	eligible := false
	for _, c := range merged {
		if c.Confidence >= NeedsReviewFloor {
			eligible = true
			break
		}
	}

	var desiredRefs []sqlcgen.InsertNodeReferenceParams
	var refsChanged bool
	if refsParsed && e.db != nil {
		desiredRefs = normalizeNodeReferences(child.ID, extractedRefs)
		if refsErr != nil {
			refsChanged = len(desiredRefs) > 0
		} else {
			refsChanged = !equalNodeReferences(existingRefs, desiredRefs)
		}
	}

	if !eligible && !refsChanged {
		return nil, 0, nil
	}

	var committed []sqlcgen.MediaEdge
	var created int
	err = e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if refsChanged {
			if err := q.DeleteNodeReferencesByNode(ctx, child.ID); err != nil {
				return fmt.Errorf("clear node references: %w", err)
			}
			for _, ref := range desiredRefs {
				if err := q.InsertNodeReference(ctx, ref); err != nil {
					return fmt.Errorf("insert node reference: %w", err)
				}
			}
		}
		var err error
		committed, created, err = e.upsertCandidates(ctx, q, merged)
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	return committed, created, nil
}

// upsertCandidates writes merged's survivors inside the caller's writer
// transaction -- the capture-time recheck, cycle check, human-lock-aware
// upsert and graph_status recompute ResolveAndCommit's doc comment
// describes -- and returns the edges committed and how many were new.
func (e *Engine) upsertCandidates(ctx context.Context, q *sqlcgen.Queries, merged []Candidate) ([]sqlcgen.MediaEdge, int, error) {
	var committed []sqlcgen.MediaEdge
	var created int
	touched := make(map[int64]struct{})
	for _, c := range merged {
		if c.Confidence < NeedsReviewFloor {
			continue
		}

		if c.checkCaptureTimes {
			aligned, err := q.CaptureTimesStillAligned(ctx, sqlcgen.CaptureTimesStillAlignedParams{
				ChildID: c.ChildID, ParentID: c.ParentID,
			})
			if err != nil {
				return nil, 0, fmt.Errorf("recheck corrected capture times: %w", err)
			}
			if !aligned {
				continue
			}
		}

		if versionRelationships[c.Rel] {
			final, err := q.IsFinal(ctx, c.ChildID)
			if err != nil {
				return nil, 0, fmt.Errorf("check final %d: %w", c.ChildID, err)
			}
			if final {
				continue
			}
		}

		blocked, err := q.PairHasBlockingFinalExport(ctx, sqlcgen.PairHasBlockingFinalExportParams{
			ParentID:         c.ParentID,
			ChildID:          c.ChildID,
			RelationshipType: c.Rel,
		})
		if err != nil {
			return nil, 0, fmt.Errorf("check blocking final export %d->%d: %w", c.ParentID, c.ChildID, err)
		}
		if blocked {
			continue
		}

		key := sqlcgen.GetMediaEdgeBySourceTargetRelParams{
			SourceNodeID: c.ParentID, TargetNodeID: c.ChildID, RelationshipType: c.Rel,
		}
		if c.audioCompanion {
			// A rejected or inactive human-locked forward edge cannot
			// replace a stale reverse edge.
			forward, err := q.GetMediaEdgeBySourceTargetRel(ctx, key)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, 0, fmt.Errorf("check existing audio companion edge: %w", err)
			}
			if forward.ReviewState == "REJECTED" || (forward.ReviewState == "CONFIRMED" && forward.IsActive == 0) {
				continue
			}
		}

		wouldCycle, err := q.WouldCreateCycle(ctx, sqlcgen.WouldCreateCycleParams{
			ChildNodeID:                  c.ChildID,
			ParentNodeID:                 c.ParentID,
			ReplaceAudioCompanionReverse: c.audioCompanion,
		})
		if err != nil {
			return nil, 0, fmt.Errorf("cycle check %d->%d: %w", c.ParentID, c.ChildID, err)
		}
		if wouldCycle {
			e.log.Warn("graph: candidate edge would close a cycle, skipping",
				"parent", c.ParentID, "child", c.ChildID, "rel", c.Rel, "resolver", c.Resolver)
			continue
		}
		// Evidence references are a fallback for virtual/agent nodes when no
		// authoritative edge exists yet. Never overwrite or resurrect an
		// existing edge (e.g. an active or inactivated resolve_project_db
		// membership edge) on the same (parent, child, rel) key.
		if c.Resolver == "evidence_reference" {
			if _, getErr := q.GetMediaEdgeBySourceTargetRel(ctx, key); getErr == nil {
				continue
			} else if !errors.Is(getErr, sql.ErrNoRows) {
				return nil, 0, fmt.Errorf("check existing evidence edge %d->%d: %w", c.ParentID, c.ChildID, getErr)
			}
		}

		// Exact, not approximate: media_edges' UNIQUE (source_node_id,
		// target_node_id, relationship_type) constraint -- the same one
		// UpsertMediaEdge's ON CONFLICT target relies on -- guarantees at
		// most one row per key, so this check and the upsert can never
		// disagree about whether the row already existed. A future
		// schema change dropping that constraint would silently bias
		// this count without breaking either query.
		existed, err := q.MediaEdgeExists(ctx, sqlcgen.MediaEdgeExistsParams{
			SourceNodeID:     c.ParentID,
			TargetNodeID:     c.ChildID,
			RelationshipType: c.Rel,
		})
		if err != nil {
			return nil, 0, fmt.Errorf("check edge exists %d->%d: %w", c.ParentID, c.ChildID, err)
		}

		evidenceJSON, err := json.Marshal(c.Evidence)
		if err != nil {
			return nil, 0, fmt.Errorf("marshal evidence: %w", err)
		}

		reviewState := "NEEDS_REVIEW"
		if c.Confidence >= AutoAcceptThresholdForTier(c.Tier) {
			reviewState = "AUTO_ACCEPTED"
		}

		if c.audioCompanion {
			// Retire the reverse edges excluded from the cycle check in the
			// same transaction as the forward upsert.
			retired, err := q.InactivateAudioCompanionReverseEdges(ctx, sqlcgen.InactivateAudioCompanionReverseEdgesParams{
				AudioNodeID: c.ChildID, VideoNodeID: c.ParentID,
			})
			if err != nil {
				return nil, 0, fmt.Errorf("inactivate reverse audio companion edges: %w", err)
			}
			if retired > 0 {
				touched[c.ParentID] = struct{}{} // the old target
				if err := dirty.MarkTx(ctx, q, c.ParentID, c.ChildID); err != nil {
					return nil, 0, err
				}
			}
		}

		var prior sqlcgen.MediaEdge
		if existed {
			if prior, err = q.GetMediaEdgeBySourceTargetRel(ctx, key); err != nil {
				return nil, 0, fmt.Errorf("get edge %d->%d: %w", c.ParentID, c.ChildID, err)
			}
		}

		edge, err := q.UpsertMediaEdge(ctx, sqlcgen.UpsertMediaEdgeParams{
			SourceNodeID:     c.ParentID,
			TargetNodeID:     c.ChildID,
			RelationshipType: c.Rel,
			Confidence:       c.Confidence,
			Tier:             int64(c.Tier),
			Resolver:         c.Resolver,
			EvidenceJson:     string(evidenceJSON),
			ReviewState:      reviewState,
		})
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				return nil, 0, fmt.Errorf("upsert edge %d->%d: %w", c.ParentID, c.ChildID, err)
			}
			// Human-locked (CONFIRMED/REJECTED): the WHERE-gated DO
			// UPDATE emitted no row. Re-fetch the edge as it stands so
			// it's still counted toward graph_status below, and move on
			// to the next candidate instead of aborting the batch --
			// see ResolveAndCommit's doc comment and
			// media_edges_resolve.sql.
			locked, getErr := q.GetMediaEdgeBySourceTargetRel(ctx, key)
			if getErr != nil {
				return nil, 0, fmt.Errorf("get human-locked edge %d->%d: %w", c.ParentID, c.ChildID, getErr)
			}
			committed = append(committed, locked)
			continue
		}
		committed = append(committed, edge)
		// A repeat that leaves the edge as it was changes no decision.
		if !existed || edge.ReviewState != prior.ReviewState || edge.IsActive != prior.IsActive {
			if err := dirty.MarkTx(ctx, q, c.ParentID, c.ChildID); err != nil {
				return nil, 0, err
			}
		}
		if !existed {
			created++
		}
	}

	if len(committed) > 0 {
		// Update graph_status on each edge's actual target (child) node.
		// Swapped candidate pairs (proxy extensions, still RAW, SuffixRole) can emit
		// edges where TargetNodeID != child.ID, so keying on TargetNodeID
		// ensures the true child gets updated and a parent node with only
		// outbound edges isn't incorrectly marked NEEDS_REVIEW.
		//
		// The status is derived from ALL of the target's persisted edges
		// (the upserts above are already visible in this tx), not from the
		// subset this pass emitted: a node already LINKED through a strong
		// or human-confirmed edge must not be knocked back to
		// NEEDS_REVIEW by an additional weak candidate -- and every full
		// scan re-resolves every node. A REJECTED-only pass leaves
		// graph_status alone. Audio companion corrections also include
		// the former target above.
		for _, edge := range committed {
			if edge.ReviewState != "REJECTED" {
				touched[edge.TargetNodeID] = struct{}{}
			}
		}
	}
	for targetID := range touched {
		if err := RecomputeStatusFromPersistedEdges(ctx, q, targetID); err != nil {
			return nil, 0, fmt.Errorf("update graph_status: %w", err)
		}
	}
	return committed, created, nil
}

// mergeCandidates groups candidates by (parent, child, rel), keeping the
// max confidence and unioning evidence under each contributing resolver's
// name -- so the audit UI can show every signal that fired, not just the
// winner.
func mergeCandidates(candidates []Candidate) []Candidate {
	type key struct {
		parent, child int64
		rel           string
	}
	merged := make(map[key]*Candidate)
	order := make([]key, 0, len(candidates))

	for _, c := range candidates {
		k := key{c.ParentID, c.ChildID, c.Rel}
		existing, ok := merged[k]
		if !ok {
			cp := c
			cp.Evidence = map[string]any{c.Resolver: c.Evidence}
			merged[k] = &cp
			order = append(order, k)
			continue
		}
		existing.Evidence[c.Resolver] = c.Evidence
		existing.audioCompanion = existing.audioCompanion || c.audioCompanion
		if c.Confidence > existing.Confidence {
			existing.Confidence = c.Confidence
			existing.Resolver = c.Resolver // the winning resolver's name is what's stored in the resolver column
			existing.Tier = c.Tier
			existing.checkCaptureTimes = c.checkCaptureTimes
		}
	}

	out := make([]Candidate, 0, len(order))
	for _, k := range order {
		out = append(out, *merged[k])
	}
	return out
}
