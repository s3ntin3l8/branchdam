-- name: UpsertMediaEdge :one
-- A human decision outranks any resolver, permanently: the UPDATE branch is
-- gated by a WHERE that skips rows already CONFIRMED or REJECTED entirely.
-- IMPORTANT: when that WHERE evaluates false, SQLite's RETURNING emits NO
-- ROW at all -- it does NOT return the pre-existing row unmodified (verified
-- against SQLite directly; an earlier version of this comment claimed
-- otherwise and was wrong). Because this query is :one, a human-locked edge
-- therefore surfaces to the caller as sql.ErrNoRows, which internal/graph's
-- Engine.ResolveAndCommit must treat as "edge intentionally left untouched,
-- re-fetch it and continue" -- NOT as a failure to roll the whole batch
-- back on.
--
-- confidence only ever increases (MAX), never regresses if a later resolve
-- pass finds a weaker signal for the same edge. tier/resolver/evidence_json/
-- review_state are each keyed on WHICH SIDE actually supplied that MAX'd
-- confidence (excluded, i.e. this call's candidate, vs. the row as it stood
-- before this call) rather than being taken unconditionally from excluded or
-- re-derived from a hardcoded threshold -- both of those independently let a
-- later, weaker resolver pass silently overwrite a stronger earlier one:
-- unconditional excluded.tier/resolver/evidence_json could stamp a losing
-- pass's provenance next to a winning MAX'd confidence, and a hardcoded
-- ">= 0.90" ignored internal/graph's per-tier auto-accept threshold (0.85
-- for Tier 3), downgrading a Tier-3 AUTO_ACCEPTED edge back to NEEDS_REVIEW
-- on every subsequent scan pass. review_state is never independently
-- recomputed here at all: excluded.review_state (bind ?8) already carries
-- the tier-correct value Engine computed for this candidate, so keying it
-- the same way as confidence keeps the two permanently consistent. On an
-- exact confidence tie, `>=` deliberately favors the incoming candidate
-- (excluded) -- that's what refreshes evidence_json/resolver/timestamps on
-- an identical same-resolver re-fire, the common case. Do not tighten this
-- to `>` outright (Hermes review on PR #128 suggested exactly that for
-- review_state alone; rejected below).
--
-- One exception carves into that `>=`: because the per-tier auto-accept
-- threshold differs by tier (0.85 for Tier 3, 0.90 otherwise), an exact
-- confidence tie between a HIGHER tier (already AUTO_ACCEPTED) and a LOWER
-- tier candidate at that same confidence (computed NEEDS_REVIEW, since it
-- doesn't clear ITS tier's higher threshold) would otherwise let the
-- lower-tier candidate win the tie and downgrade review_state -- confidence
-- doesn't regress, but review_state does, which is exactly the class of bug
-- this query exists to prevent. Each CASE below therefore adds one more
-- clause on top of the `>=` tie rule: excluded still wins ties EXCEPT the
-- specific one where the stored row is AUTO_ACCEPTED and the incoming
-- candidate computed NEEDS_REVIEW at that same confidence. Applying that
-- same exception to ALL FOUR fields together (not just review_state, as
-- Hermes' suggestion would have done) is deliberate: tier/resolver/
-- evidence_json/review_state must always
-- describe the SAME pass, so on a blocked tie the stored row's provenance
-- stays fully intact too, rather than adopting the incoming candidate's
-- tier/resolver while keeping the old review_state -- that combination
-- would itself be an inconsistent, self-contradicting row.
INSERT INTO media_edges (
    source_node_id, target_node_id, relationship_type, confidence, tier,
    resolver, evidence_json, review_state
) VALUES (
    ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8
)
ON CONFLICT (source_node_id, target_node_id, relationship_type) DO UPDATE SET
    confidence    = MAX(excluded.confidence, media_edges.confidence),
    tier          = CASE WHEN excluded.confidence >= media_edges.confidence
                            AND NOT (excluded.confidence = media_edges.confidence
                                     AND media_edges.review_state = 'AUTO_ACCEPTED'
                                     AND excluded.review_state = 'NEEDS_REVIEW')
                          THEN excluded.tier ELSE media_edges.tier END,
    resolver      = CASE WHEN excluded.confidence >= media_edges.confidence
                            AND NOT (excluded.confidence = media_edges.confidence
                                     AND media_edges.review_state = 'AUTO_ACCEPTED'
                                     AND excluded.review_state = 'NEEDS_REVIEW')
                          THEN excluded.resolver ELSE media_edges.resolver END,
    evidence_json = CASE WHEN excluded.confidence >= media_edges.confidence
                            AND NOT (excluded.confidence = media_edges.confidence
                                     AND media_edges.review_state = 'AUTO_ACCEPTED'
                                     AND excluded.review_state = 'NEEDS_REVIEW')
                          THEN excluded.evidence_json ELSE media_edges.evidence_json END,
    review_state  = CASE WHEN excluded.confidence >= media_edges.confidence
                            AND NOT (excluded.confidence = media_edges.confidence
                                     AND media_edges.review_state = 'AUTO_ACCEPTED'
                                     AND excluded.review_state = 'NEEDS_REVIEW')
                          THEN excluded.review_state ELSE media_edges.review_state END,
    updated_at    = unixepoch(),
    is_active     = 1
WHERE media_edges.review_state NOT IN ('CONFIRMED', 'REJECTED')
RETURNING id, source_node_id, target_node_id, relationship_type, confidence,
          tier, resolver, evidence_json, review_state, reviewed_at, reviewed_by,
          created_at, updated_at, is_active, review_source;

-- name: GetMediaEdgeBySourceTargetRel :one
-- Used by internal/graph.Engine.ResolveAndCommit when UpsertMediaEdge
-- returns sql.ErrNoRows -- the edge is CONFIRMED/REJECTED and was
-- intentionally left untouched, so the caller re-fetches its current state
-- here rather than treating the no-row RETURNING as an error.
SELECT id, source_node_id, target_node_id, relationship_type, confidence,
       tier, resolver, evidence_json, review_state, reviewed_at, reviewed_by,
       created_at, updated_at, is_active, review_source
FROM media_edges
WHERE source_node_id = ?1 AND target_node_id = ?2 AND relationship_type = ?3;

-- name: MediaEdgeExists :one
-- Checked before UpsertMediaEdge so the caller can tell a genuinely new
-- edge apart from an existing one whose confidence/evidence was merely
-- refreshed -- UpsertMediaEdge's RETURNING row looks the same either way.
-- Backs scan_jobs.edges_created (fix(pipeline): #90).
SELECT EXISTS(
    SELECT 1 FROM media_edges
    WHERE source_node_id = ?1 AND target_node_id = ?2 AND relationship_type = ?3 AND is_active = 1
) AS edge_exists;

-- name: InactivateAudioCompanionReverseEdges :execrows
-- Retire only the stale reverse edges excluded by WouldCreateCycle when
-- replacing an audio companion. Keep the old rows and all review history.
UPDATE media_edges
SET is_active = 0, updated_at = unixepoch()
WHERE source_node_id = sqlc.arg(audio_node_id)
  AND target_node_id = sqlc.arg(video_node_id)
  AND is_active = 1
  AND relationship_type IN ('DERIVED_FROM', 'PROXY_OF')
  AND resolver = 'filename_stem'
  AND review_state IN ('NEEDS_REVIEW', 'AUTO_ACCEPTED');

-- name: PairHasBlockingFinalExport :one
-- Reports whether (parent_id, child_id) is already joined in either direction
-- by an active FINAL_EXPORT edge in AUTO_ACCEPTED or CONFIRMED, excluding a
-- candidate with the exact same direction and FINAL_EXPORT type so it can
-- still refresh that edge.
SELECT EXISTS(
    SELECT 1 FROM media_edges
    WHERE is_active = 1
      AND relationship_type = 'FINAL_EXPORT'
      AND review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
      AND (
          (source_node_id = sqlc.arg(parent_id) AND target_node_id = sqlc.arg(child_id) AND CAST(sqlc.arg(relationship_type) AS TEXT) <> 'FINAL_EXPORT')
          OR
          (source_node_id = sqlc.arg(child_id) AND target_node_id = sqlc.arg(parent_id))
      )
) AS blocked;

-- name: ConfirmMediaEdge :one
-- RETURNING target_node_id (rather than plain :exec) doubles as the
-- existence check: sql.ErrNoRows means id didn't match any row, which the
-- caller (internal/httpapi) turns into a 404 instead of a silent no-op
-- 200. The returned target_node_id is what the caller re-derives
-- graph_status from -- see routes.go's recomputeGraphStatus.
UPDATE media_edges
SET review_state = 'CONFIRMED', reviewed_at = unixepoch(), reviewed_by = ?2,
    review_source = ?3, updated_at = unixepoch()
WHERE id = ?1
  -- An assistant must not overturn a human decision. That is review_source
  -- human, or a CONFIRMED/REJECTED row whose source is NULL (written before
  -- this column existed; the resolver path cannot reach those states).
  -- A NULL bind is not assistant. IS is null-safe so a resolver row still matches.
  AND NOT (
    COALESCE(?3, '') = 'assistant'
    AND (
      review_source IS 'human'
      OR (review_source IS NULL AND review_state IN ('CONFIRMED', 'REJECTED'))
    )
  )
RETURNING target_node_id;

-- name: RejectMediaEdge :one
-- See ConfirmMediaEdge's comment -- same shape, same reasoning.
UPDATE media_edges
SET review_state = 'REJECTED', reviewed_at = unixepoch(), reviewed_by = ?2,
    review_source = ?3, updated_at = unixepoch()
WHERE id = ?1
  AND NOT (
    COALESCE(?3, '') = 'assistant'
    AND (
      review_source IS 'human'
      OR (review_source IS NULL AND review_state IN ('CONFIRMED', 'REJECTED'))
    )
  )
RETURNING target_node_id;

-- name: ResetMediaEdgeReview :one
-- Backs POST /api/v1/edges/{id}/reset-review: hands a human decision
-- (CONFIRMED/REJECTED) back to the review queue as NEEDS_REVIEW. The
-- review_state guard makes this a no-op (sql.ErrNoRows) for an edge that
-- is not human-reviewed -- AUTO_ACCEPTED and NEEDS_REVIEW are resolver
-- states, and only a human decision is a human's to undo. reviewed_at /
-- reviewed_by / review_source are cleared: the schema only requires
-- reviewed_at for CONFIRMED/REJECTED, and keeping them would claim a
-- review that no longer stands (the actor_audit row written by the
-- handler keeps the history).
UPDATE media_edges
SET review_state = 'NEEDS_REVIEW', reviewed_at = NULL, reviewed_by = NULL,
    review_source = NULL, updated_at = unixepoch()
WHERE id = ?1 AND review_state IN ('CONFIRMED', 'REJECTED')
RETURNING target_node_id;

-- name: ResolvedEdgeParentMissing :one
-- Backs T7's regression guard: v_media_edges_resolved.parent_missing must
-- be true for every relationship_type, not just DERIVED_FROM -- the thing
-- the spec's deleted trigger (docs/schema.md fix #4) never did.
SELECT parent_missing FROM v_media_edges_resolved WHERE id = ?1;
