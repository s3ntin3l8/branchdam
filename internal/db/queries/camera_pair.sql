-- name: ListActiveCameraPairCandidateEdges :many
-- Active, machine-written edges the CAMERA_PAIR startup pass may retype,
-- keyset-batched by id: filename_stem FINAL_EXPORT or DERIVED_FROM edges (the
-- caller checks the pair rule) and android_camera_pair DERIVED_FROM edges.
-- Human CONFIRMED/REJECTED edges are excluded.
SELECT e.id, e.source_node_id, e.target_node_id, e.resolver, e.confidence, e.review_state
FROM media_edges e
WHERE e.id > sqlc.arg(after_id)
  AND e.is_active = 1
  AND e.review_state IN ('NEEDS_REVIEW', 'AUTO_ACCEPTED')
  AND ((e.resolver = 'filename_stem' AND e.relationship_type IN ('FINAL_EXPORT', 'DERIVED_FROM'))
    OR (e.resolver = 'android_camera_pair' AND e.relationship_type = 'DERIVED_FROM'))
ORDER BY e.id
LIMIT sqlc.arg(batch_size);

-- name: RetypeEdgeToCameraPair :execrows
-- Rewrites one machine-written edge in place. The review-state guard repeats
-- the list's, so a human decision made since the read is never overwritten.
UPDATE media_edges
SET relationship_type = 'CAMERA_PAIR', updated_at = unixepoch()
WHERE id = ?1
  AND is_active = 1
  AND review_state IN ('NEEDS_REVIEW', 'AUTO_ACCEPTED');

-- name: RetypeEdgeToCameraPairSwapped :execrows
-- Like RetypeEdgeToCameraPair for an edge stored still -> RAW: CAMERA_PAIR
-- runs RAW -> still, so source and target trade places.
UPDATE media_edges
SET relationship_type = 'CAMERA_PAIR',
    source_node_id = target_node_id,
    target_node_id = source_node_id,
    updated_at = unixepoch()
WHERE id = ?1
  AND is_active = 1
  AND review_state IN ('NEEDS_REVIEW', 'AUTO_ACCEPTED');

-- name: DeactivateSupersededCameraPairSource :execrows
-- Retires the old edge when a CAMERA_PAIR row for the same pair already
-- exists (UNIQUE (source, target, type) forbids rewriting in place).
UPDATE media_edges
SET is_active = 0, updated_at = unixepoch()
WHERE id = ?1
  AND is_active = 1
  AND review_state IN ('NEEDS_REVIEW', 'AUTO_ACCEPTED');

-- name: ReviveCameraPairEdge :execrows
-- Brings back an inactive machine-written CAMERA_PAIR row with the state and
-- confidence of the edge it replaces. A human-decided row is never touched.
UPDATE media_edges
SET is_active = 1,
    review_state = sqlc.arg(review_state),
    confidence = MAX(confidence, sqlc.arg(confidence)),
    updated_at = unixepoch()
WHERE id = sqlc.arg(id)
  AND is_active = 0
  AND review_state IN ('NEEDS_REVIEW', 'AUTO_ACCEPTED');

-- name: CameraPairSwapWouldCreateCycle :one
-- WouldCreateCycle for reorienting a candidate still -> RAW edge to run
-- parent (RAW) -> child (still). It ignores the active still -> RAW
-- filename_stem candidates themselves: the swapped edge has that direction,
-- and any sibling of it is retired by the same pass.
WITH RECURSIVE descendants(id) AS (
    SELECT sqlc.arg(child_node_id) AS id
    UNION
    SELECT e.target_node_id
    FROM media_edges e
    JOIN descendants d ON e.source_node_id = d.id
    WHERE e.is_active = 1
      AND NOT (
          e.source_node_id = sqlc.arg(child_node_id)
          AND e.target_node_id = sqlc.arg(parent_node_id)
          AND e.resolver = 'filename_stem'
          AND e.relationship_type IN ('FINAL_EXPORT', 'DERIVED_FROM')
          AND e.review_state IN ('NEEDS_REVIEW', 'AUTO_ACCEPTED')
      )
)
SELECT EXISTS(SELECT 1 FROM descendants WHERE id = sqlc.arg(parent_node_id)) AS would_cycle;
