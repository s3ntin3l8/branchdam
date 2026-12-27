-- Finished films and the clips they are made from (docs/curation.md 5.4).

-- name: InsertFinal :exec
INSERT INTO finals (node_id, rendered_at, manifest_node_id)
VALUES (sqlc.arg(node_id), sqlc.arg(rendered_at), sqlc.narg(manifest_node_id));

-- name: IsFinal :one
SELECT CAST(EXISTS (SELECT 1 FROM finals WHERE node_id = sqlc.arg(node_id)) AS BOOLEAN) AS final;

-- name: CopyFinal :exec
-- A new version of a film is still a film.
INSERT OR IGNORE INTO finals (node_id, rendered_at, manifest_node_id)
SELECT CAST(sqlc.arg(successor_id) AS INTEGER), old.rendered_at, old.manifest_node_id
FROM finals AS old
WHERE old.node_id = sqlc.arg(superseded_id);

-- name: CopyFinalReferences :exec
-- The clips the manifest named go with it, so the new version links them too.
INSERT OR IGNORE INTO node_references (node_id, ref_base_name, raw_reference, role)
SELECT CAST(sqlc.arg(successor_id) AS INTEGER), r.ref_base_name, r.raw_reference, r.role
FROM node_references r
JOIN finals f ON f.node_id = r.node_id
WHERE r.node_id = sqlc.arg(superseded_id);

-- name: ListFinalsByReferenceBaseName :many
-- The reverse lookup for a late clip. A film is already LINKED through its
-- other clips, so ListUnlinkedNodesByReferenceBaseName does not return it.
SELECT sqlc.embed(m)
FROM node_references r
JOIN finals f ON f.node_id = r.node_id
JOIN media_nodes m ON m.id = r.node_id
WHERE r.ref_base_name = sqlc.arg(ref_base_name)
  AND m.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND m.superseded_by IS NULL
GROUP BY m.id
ORDER BY m.id
LIMIT sqlc.arg(max_rows);

-- name: CopyReviewedUsedInEdges :exec
INSERT OR IGNORE INTO media_edges (
    source_node_id, target_node_id, relationship_type, confidence, tier, resolver,
    evidence_json, review_state, reviewed_at, reviewed_by, is_active, review_source
)
SELECT e.source_node_id, CAST(sqlc.arg(successor_id) AS INTEGER), e.relationship_type, e.confidence, e.tier,
       e.resolver, e.evidence_json, e.review_state, e.reviewed_at, e.reviewed_by, e.is_active, e.review_source
FROM media_edges e
WHERE e.target_node_id = sqlc.arg(superseded_id)
  AND e.relationship_type = 'USED_IN'
  AND (e.review_state IN ('CONFIRMED', 'REJECTED')
       -- Linked once after a confirmation, so never made again.
       OR (e.resolver = 'resolve_timeline_name' AND e.review_state = 'AUTO_ACCEPTED'));

-- name: RetireFinalVersionEdges :exec
-- Deactivates resolver-made version edges into a film.
UPDATE media_edges
SET is_active = 0, updated_at = unixepoch()
WHERE target_node_id = sqlc.arg(node_id)
  AND relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'PROXY_OF', 'DUPLICATE_OF', 'FRAME_OF', 'CAMERA_PAIR')
  AND review_state IN ('AUTO_ACCEPTED', 'NEEDS_REVIEW');
