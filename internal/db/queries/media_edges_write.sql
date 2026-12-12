-- name: CreateMediaEdge :one
-- Minimal edge insert, landed here because PR 6's own version-collision test
-- (T5, spec 9.5) needs to prove an existing edge survives archiving its
-- source node (docs/schema.md fix #6: RESTRICT, never CASCADE). Full edge
-- resolution -- confidence scoring, cycle detection, upsert-without-
-- downgrading-review_state -- is internal/graph's job (PR 7), built on top
-- of this.
INSERT INTO media_edges (
    source_node_id, target_node_id, relationship_type, confidence, tier,
    resolver, evidence_json, review_state
) VALUES (
    ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8
)
RETURNING id, source_node_id, target_node_id, relationship_type, confidence,
          tier, resolver, evidence_json, review_state, reviewed_at, reviewed_by,
          created_at, updated_at, is_active, review_source;

-- name: CreateManualMediaEdge :one
INSERT INTO media_edges (
    source_node_id, target_node_id, relationship_type, confidence, tier,
    resolver, evidence_json, review_state, reviewed_by, reviewed_at, review_source
) VALUES (
    ?1, ?2, ?3, 1.00, 1, 'manual', '{}', 'CONFIRMED', ?4, unixepoch(), ?5
)
ON CONFLICT (source_node_id, target_node_id, relationship_type) DO UPDATE SET
    confidence = 1.00,
    tier = 1,
    resolver = 'manual',
    review_state = 'CONFIRMED',
    reviewed_by = ?4,
    reviewed_at = unixepoch(),
    review_source = ?5,
    is_active = 1,
    updated_at = unixepoch()
WHERE NOT (
    COALESCE(?5, '') = 'assistant'
    AND (
      media_edges.review_source IS 'human'
      OR (media_edges.review_source IS NULL AND media_edges.review_state IN ('CONFIRMED', 'REJECTED'))
    )
)
RETURNING id, source_node_id, target_node_id, relationship_type, confidence,
          tier, resolver, evidence_json, review_state, reviewed_at, reviewed_by,
          created_at, updated_at, is_active, review_source;

-- name: GetMediaEdge :one
SELECT id, source_node_id, target_node_id, relationship_type, confidence,
       tier, resolver, evidence_json, review_state, reviewed_at, reviewed_by,
       created_at, updated_at, is_active, review_source
FROM media_edges
WHERE id = ?1;

-- name: ListEdgesBySource :many
SELECT id, source_node_id, target_node_id, relationship_type, confidence,
       tier, resolver, evidence_json, review_state, reviewed_at, reviewed_by,
       created_at, updated_at, is_active, review_source
FROM media_edges
WHERE source_node_id = ?1 AND is_active = 1;

-- name: ListEdgesByTarget :many
SELECT id, source_node_id, target_node_id, relationship_type, confidence,
       tier, resolver, evidence_json, review_state, reviewed_at, reviewed_by,
       created_at, updated_at, is_active, review_source
FROM media_edges
WHERE target_node_id = ?1 AND is_active = 1;

-- name: ListCompanionEdgesToCopy :many
-- Lists companion edges from source_node_id ?1 (active non-REJECTED edges to
-- companions, plus any REJECTED companion edges) so commitVersionCollision can
-- carry them over to the successor without downgrading CONFIRMED or
-- reactivating REJECTED.
SELECT e.id, e.source_node_id, e.target_node_id, e.relationship_type,
       e.confidence, e.tier, e.resolver, e.evidence_json, e.review_state,
       e.reviewed_at, e.reviewed_by, e.created_at, e.updated_at, e.is_active,
       e.review_source
FROM media_edges e
JOIN media_nodes n ON n.id = e.target_node_id
JOIN media_nodes pn ON pn.id = e.source_node_id
WHERE e.source_node_id = ?1
  AND (
    (e.is_active = 1 AND e.review_state <> 'REJECTED')
    OR e.review_state = 'REJECTED'
  )
  AND (
    (lower(ltrim(n.file_ext, '.')) IN ('srt', 'lrf') AND e.relationship_type = 'PROXY_OF')
    OR
    (lower(ltrim(n.file_ext, '.')) = 'xmp' AND e.relationship_type = 'PROJECT_SIDECAR')
    OR
    (lower(ltrim(n.file_ext, '.')) = 'aac' AND e.relationship_type = 'DERIVED_FROM'
     AND lower(ltrim(pn.file_ext, '.')) IN (
       '3gp', 'ari', 'avi', 'braw', 'crm', 'flv', 'lrf', 'm2ts', 'm4v', 'mkv',
       'mov', 'mp4', 'mpeg', 'mpg', 'mts', 'mxf', 'r3d', 'ts', 'webm', 'wmv'))
  )
ORDER BY e.id;

-- name: CopyMediaEdgeToSource :exec
-- Inserts a copied edge from source_node_id to target_node_id preserving
-- confidence, tier, resolver, evidence_json, review_state, reviewed_at,
-- reviewed_by, is_active, and review_source.
INSERT INTO media_edges (
    source_node_id, target_node_id, relationship_type, confidence, tier,
    resolver, evidence_json, review_state, reviewed_at, reviewed_by,
    is_active, review_source
) VALUES (
    ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12
)
ON CONFLICT (source_node_id, target_node_id, relationship_type) DO NOTHING;
