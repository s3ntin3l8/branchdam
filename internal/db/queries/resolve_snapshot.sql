-- name: RegisterResolveTimelineScope :exec
INSERT OR IGNORE INTO resolve_timeline_scopes (agent_id, scope_id, timeline_node_id)
VALUES (?1, ?2, ?3);

-- name: ListResolveTimelineScopes :many
SELECT timeline_node_id FROM resolve_timeline_scopes
WHERE agent_id = ?1 AND scope_id = ?2;

-- name: ListResolveEdgesForTimeline :many
SELECT id, source_node_id, target_node_id, resolver, evidence_json,
       review_state, is_active, confidence
FROM media_edges
WHERE target_node_id = ?1 AND relationship_type = 'PROJECT_SIDECAR';

-- name: RefreshResolveEdge :exec
-- confidence only goes up and AUTO_ACCEPTED is never taken back: a weaker
-- match never lowers a stronger edge. Only a confidence raise accepts an edge,
-- so one a person reset to NEEDS_REVIEW is not re-accepted by the same match.
UPDATE media_edges
SET evidence_json = sqlc.arg(evidence_json),
    confidence = MAX(confidence, CAST(sqlc.arg(confidence) AS REAL)),
    review_state = CASE WHEN CAST(sqlc.arg(review_state) AS TEXT) = 'AUTO_ACCEPTED'
                             AND CAST(sqlc.arg(confidence) AS REAL) > confidence
                        THEN 'AUTO_ACCEPTED' ELSE review_state END,
    is_active = 1, updated_at = unixepoch()
WHERE id = sqlc.arg(id) AND resolver = 'resolve_project_db'
  AND review_state NOT IN ('CONFIRMED', 'REJECTED');

-- name: AdoptResolveEdge :exec
UPDATE media_edges
SET resolver = 'resolve_project_db', evidence_json = sqlc.arg(evidence_json),
    confidence = MAX(confidence, CAST(sqlc.arg(confidence) AS REAL)),
    review_state = CASE WHEN CAST(sqlc.arg(review_state) AS TEXT) = 'AUTO_ACCEPTED'
                             AND CAST(sqlc.arg(confidence) AS REAL) > confidence
                        THEN 'AUTO_ACCEPTED' ELSE review_state END,
    is_active = 1, updated_at = unixepoch()
WHERE id = sqlc.arg(id) AND resolver = 'evidence_reference'
  AND review_state NOT IN ('CONFIRMED', 'REJECTED');

-- name: ReproposeResolveEdge :exec
-- A removed edge that only a file name finds again is a new proposal, not the
-- accepted edge it was: the one place a Resolve edge loses confidence.
UPDATE media_edges
SET resolver = 'resolve_project_db', evidence_json = sqlc.arg(evidence_json),
    confidence = sqlc.arg(confidence), review_state = 'NEEDS_REVIEW',
    is_active = 1, updated_at = unixepoch()
WHERE id = sqlc.arg(id) AND is_active = 0
  AND resolver IN ('resolve_project_db', 'evidence_reference')
  AND review_state NOT IN ('CONFIRMED', 'REJECTED');

-- name: InactivateResolveEdge :exec
UPDATE media_edges
SET is_active = 0, updated_at = unixepoch()
WHERE id = ?1 AND resolver = 'resolve_project_db'
  AND review_state NOT IN ('CONFIRMED', 'REJECTED');

-- name: UpdateResolveTimelineDisplayName :exec
UPDATE media_nodes SET file_name = ?2, updated_at = unixepoch()
WHERE id = ?1;

-- name: GetMediaNodesByUUIDs :many
-- Batches the per-membership source-node lookup that reconcileResolveTimeline
-- previously issued one row at a time (issue #448). node_uuid is still the
-- only key -- the client's sourceNodeUuid is never trusted as an internal id,
-- it is just the IN-list value looked up here in one round trip instead of
-- many. See docs/schema.md's sqlc risk note for the json_each(CAST(...))
-- spelling this needs to stay within SQLite's bound-parameter limit.
SELECT id, node_uuid, lifecycle_state
FROM media_nodes
WHERE node_uuid IN (SELECT value FROM json_each(CAST(sqlc.arg(node_uuids) AS TEXT)));

-- name: AgentCreatedVirtualNode :one
SELECT EXISTS(
    SELECT 1 FROM event_queue
    WHERE agent_id = ?1 AND event_type = 'EVENT_VIRTUAL_NODE_CREATED'
      AND status = 'PROCESSED'
      AND json_extract(payload_json, '$.nodeUuid') = sqlc.arg(node_uuid)
) AS created_by_agent;

-- name: ResolveTimelineScopeOwner :one
SELECT EXISTS(
    SELECT 1 FROM resolve_timeline_scopes
    WHERE timeline_node_id = ?1 AND agent_id = ?2 AND scope_id = ?3
) AS scope_owner;

-- name: ListResolveClipCandidates :many
-- Live nodes with a clip's fast hash and exact size, current or from before an
-- in-place rewrite. size_bytes must be positive: an unknown stored size (0 or
-- NULL) then never equals it. The node's identity stays on the server: a
-- 64-bit fast hash is not proof of content.
SELECT m.node_uuid,
       CAST(EXISTS (SELECT 1 FROM published_copies c WHERE c.copy_node_id = m.id) AS INTEGER) AS is_copy
FROM media_nodes m
WHERE m.id IN (
    SELECT m1.id FROM media_nodes m1
    WHERE m1.fast_hash = CAST(sqlc.arg(fast_hash) AS TEXT)
      AND m1.size_bytes = CAST(sqlc.arg(size_bytes) AS INTEGER)
    UNION
    SELECT m2.id FROM media_nodes m2
    WHERE m2.ingest_fast_hash = CAST(sqlc.arg(fast_hash) AS TEXT)
      AND m2.ingest_size_bytes = CAST(sqlc.arg(size_bytes) AS INTEGER)
)
  AND m.lifecycle_state IN ('ACTIVE', 'HIDDEN');
