-- The review list (docs/curation.md 6). Id lists are JSON arrays.

-- name: ListRejectedNodeIDs :many
SELECT node_id FROM v_asset_fields_effective
WHERE field = 'pick' AND value = 'reject'
ORDER BY node_id;

-- name: ListRetireNodes :many
-- Each node with the signals the review list and its guards look at.
SELECT n.id, n.file_name, n.file_ext,
       CAST(n.lifecycle_state IN ('ACTIVE', 'HIDDEN') AS INTEGER) AS is_live,
       CAST(COALESCE(n.superseded_by, 0) AS INTEGER) AS successor_id,
       CAST(EXISTS (SELECT 1 FROM v_asset_fields_effective f
                    WHERE f.node_id = n.id AND f.field = 'pick' AND f.value = 'reject') AS INTEGER) AS rejected,
       CAST(EXISTS (SELECT 1 FROM v_asset_fields_effective f
                    WHERE f.node_id = n.id AND f.field = 'pick' AND f.value = 'pick') AS INTEGER) AS picked,
       CAST(EXISTS (SELECT 1 FROM v_asset_fields_effective f
                    WHERE f.node_id = n.id AND f.field = 'rating'
                      AND CAST(f.value AS INTEGER) > 0) AS INTEGER) AS rated,
       CAST(COALESCE(o.pinned, 0) AS INTEGER) AS pinned,
       CAST(COALESCE(o.action, '') AS TEXT) AS choice,
       CAST(EXISTS (SELECT 1 FROM published_copies p
                    WHERE p.source_node_id = n.id AND p.state = 'PUBLISHED') AS INTEGER) AS published,
       CAST(EXISTS (SELECT 1 FROM media_edges c
                    WHERE c.target_node_id = n.id AND c.resolver = 'immich_export'
                      AND c.is_active = 1 AND c.review_state <> 'REJECTED')
            OR EXISTS (SELECT 1 FROM published_copies p WHERE p.copy_node_id = n.id) AS INTEGER) AS is_copy,
       CAST(EXISTS (SELECT 1 FROM media_edges fr
                    WHERE fr.target_node_id = n.id AND fr.relationship_type = 'FRAME_OF'
                      AND fr.is_active = 1
                      AND fr.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')) AS INTEGER) AS is_frame,
       CAST(n.lifecycle_state = 'TRASHED' AS INTEGER) AS is_trashed,
       CAST(n.lifecycle_state = 'ARCHIVED' AS INTEGER) AS is_archived
FROM media_nodes n
LEFT JOIN publish_overrides o ON o.node_id = n.id
WHERE n.id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
ORDER BY n.id;

-- name: ListUsedInPairs :many
-- Every film each clip is used in. An edge of a superseded clip counts for
-- its latest version. A rejection of the same pair drops a resolver's link,
-- not a person's. qualifies marks a film that is ACTIVE in the archive with a
-- server-verified hash; trashed one that is gone.
WITH RECURSIVE used(clip_id, final_id, review_state) AS (
    SELECT e.source_node_id AS clip_id, e.target_node_id AS final_id, e.review_state
    FROM media_edges e
    WHERE e.relationship_type = 'USED_IN'
      -- A timeline linked to its film is not a clip.
      AND NOT EXISTS (SELECT 1 FROM resolve_timeline_scopes s WHERE s.timeline_node_id = e.source_node_id)
      AND ((e.is_active = 1 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED'))
           OR e.review_state = 'REJECTED')
    UNION
    SELECT n.superseded_by, u.final_id, u.review_state
    FROM used u
    JOIN media_nodes n ON n.id = u.clip_id
    WHERE n.superseded_by IS NOT NULL
)
SELECT u.clip_id, u.final_id,
       CAST(t.lifecycle_state = 'TRASHED' AS INTEGER) AS trashed,
       CAST(t.lifecycle_state = 'ACTIVE' AND t.superseded_by IS NULL
            AND s.tier = 'TIER3_MASTER_ARCHIVE'
            AND EXISTS (SELECT 1 FROM full_hash_provenance h
                        WHERE h.node_id = t.id AND h.source = 'SERVER'
                          AND h.full_hash = t.full_hash) AS INTEGER) AS qualifies
FROM used u
JOIN media_nodes c ON c.id = u.clip_id AND c.superseded_by IS NULL
JOIN media_nodes t ON t.id = u.final_id
JOIN storage_locations s ON s.id = t.storage_location_id
WHERE u.review_state = 'CONFIRMED'
   OR (u.review_state = 'AUTO_ACCEPTED'
       AND NOT EXISTS (SELECT 1 FROM used r
                       WHERE r.clip_id = u.clip_id AND r.final_id = u.final_id
                         AND r.review_state = 'REJECTED'))
GROUP BY u.clip_id, u.final_id
ORDER BY u.clip_id, u.final_id;

-- name: ListUsedInPairsOf :many
-- ListUsedInPairs for the given files only, reading just the edges of their
-- own version chains. Keep the two in step.
-- Every film each clip is used in. An edge of a superseded clip counts for
-- its latest version. A rejection of the same pair drops a resolver's link,
-- not a person's. qualifies marks a film that is ACTIVE in the archive with a
-- server-verified hash; trashed one that is gone.
WITH RECURSIVE ancestors(node_id) AS (
    SELECT CAST(value AS INTEGER) AS node_id
    FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT))
    UNION
    SELECT n.id
    FROM ancestors a
    JOIN media_nodes n ON n.superseded_by = a.node_id
),
used(clip_id, final_id, review_state) AS (
    SELECT e.source_node_id AS clip_id, e.target_node_id AS final_id, e.review_state
    FROM media_edges e
    WHERE e.source_node_id IN (SELECT node_id FROM ancestors)
      AND e.relationship_type = 'USED_IN'
      AND NOT EXISTS (SELECT 1 FROM resolve_timeline_scopes s WHERE s.timeline_node_id = e.source_node_id)
      AND ((e.is_active = 1 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED'))
           OR e.review_state = 'REJECTED')
    UNION
    SELECT n.superseded_by, u.final_id, u.review_state
    FROM used u
    JOIN media_nodes n ON n.id = u.clip_id
    WHERE n.superseded_by IS NOT NULL
)
SELECT u.clip_id, u.final_id,
       CAST(t.lifecycle_state = 'TRASHED' AS INTEGER) AS trashed,
       CAST(t.lifecycle_state = 'ACTIVE' AND t.superseded_by IS NULL
            AND s.tier = 'TIER3_MASTER_ARCHIVE'
            AND EXISTS (SELECT 1 FROM full_hash_provenance h
                        WHERE h.node_id = t.id AND h.source = 'SERVER'
                          AND h.full_hash = t.full_hash) AS INTEGER) AS qualifies
FROM used u
JOIN media_nodes c ON c.id = u.clip_id AND c.superseded_by IS NULL
JOIN media_nodes t ON t.id = u.final_id
JOIN storage_locations s ON s.id = t.storage_location_id
WHERE u.review_state = 'CONFIRMED'
   OR (u.review_state = 'AUTO_ACCEPTED'
       AND NOT EXISTS (SELECT 1 FROM used r
                       WHERE r.clip_id = u.clip_id AND r.final_id = u.final_id
                         AND r.review_state = 'REJECTED'))
GROUP BY u.clip_id, u.final_id
ORDER BY u.clip_id, u.final_id;

-- name: ListNodeSuccessors :many
-- The given nodes and every version that replaced one of them.
WITH RECURSIVE chain(origin_id, node_id) AS (
    SELECT CAST(value AS INTEGER) AS origin_id, CAST(value AS INTEGER) AS node_id
    FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT))
    UNION
    SELECT c.origin_id, n.superseded_by
    FROM chain c
    JOIN media_nodes n ON n.id = c.node_id
    WHERE n.superseded_by IS NOT NULL
)
SELECT origin_id, CAST(node_id AS INTEGER) AS node_id FROM chain ORDER BY origin_id, node_id;

-- name: ListCameraPairPartners :many
-- The other half of each RAW+JPEG pair among the given nodes. The extensions
-- match ListCameraPairSourceIDs: a manual CAMERA_PAIR edge between other
-- files is not a pair.
SELECT CAST(e.source_node_id AS INTEGER) AS node_id, p.id AS partner_id, p.file_name
FROM media_edges e
JOIN media_nodes p ON p.id = e.target_node_id
JOIN media_nodes n ON n.id = e.source_node_id
WHERE e.relationship_type = 'CAMERA_PAIR' AND e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
  AND p.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND lower(ltrim(n.file_ext, '.')) IN ('arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw')
  AND lower(ltrim(p.file_ext, '.')) IN ('jpg', 'jpeg', 'heic', 'heif')
  AND e.source_node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
UNION
SELECT CAST(e.target_node_id AS INTEGER) AS node_id, p.id AS partner_id, p.file_name
FROM media_edges e
JOIN media_nodes p ON p.id = e.source_node_id
JOIN media_nodes n ON n.id = e.target_node_id
WHERE e.relationship_type = 'CAMERA_PAIR' AND e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
  AND p.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND lower(ltrim(p.file_ext, '.')) IN ('arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw')
  AND lower(ltrim(n.file_ext, '.')) IN ('jpg', 'jpeg', 'heic', 'heif')
  AND e.target_node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
ORDER BY 1, 2;

-- name: ListOpenRetireCandidates :many
SELECT * FROM retire_candidates WHERE state = 'OPEN' ORDER BY id;

-- name: ListDecidedRetireCandidates :many
-- What a person kept or unpublished, which the pass must not list again, and
-- every withdrawn or trashed row: a file listed before is not trashed by itself.
SELECT * FROM retire_candidates
WHERE state IN ('KEPT', 'UNPUBLISHED', 'WITHDRAWN')
   OR ("trigger" IN ('REJECTED', 'DEVICE_DELETE') AND state = 'TRASHED')
ORDER BY id;

-- name: GetOpenRetireCandidate :one
SELECT * FROM retire_candidates
WHERE node_id = sqlc.arg(node_id) AND "trigger" = sqlc.arg(trigger_name) AND state = 'OPEN';

-- name: MoveOpenDeviceDelete :exec
-- Carries a superseded node's open device delete to its successor, so the new
-- version stays hidden. One the successor already has is kept.
UPDATE retire_candidates
SET node_id = sqlc.arg(successor_id), updated_at = unixepoch()
WHERE retire_candidates.node_id = sqlc.arg(superseded_id)
  AND retire_candidates."trigger" = 'DEVICE_DELETE' AND retire_candidates.state = 'OPEN'
  AND NOT EXISTS (SELECT 1 FROM retire_candidates o
                  WHERE o.node_id = sqlc.arg(successor_id)
                    AND o."trigger" = 'DEVICE_DELETE' AND o.state = 'OPEN');

-- name: GetRetireCandidate :one
SELECT * FROM retire_candidates WHERE id = sqlc.arg(id);

-- name: InsertRetireCandidate :exec
INSERT INTO retire_candidates (node_id, "trigger", evidence_json)
VALUES (sqlc.arg(node_id), sqlc.arg(trigger_name), sqlc.arg(evidence_json))
ON CONFLICT (node_id, "trigger") WHERE state = 'OPEN' DO NOTHING;

-- name: SetRetireEvidence :exec
UPDATE retire_candidates
SET evidence_json = sqlc.arg(evidence_json), updated_at = unixepoch()
WHERE id = sqlc.arg(id);

-- name: ResolveRetireCandidate :execrows
UPDATE retire_candidates
SET state = sqlc.arg(state), resolved_by = sqlc.narg(resolved_by),
    resolved_at = unixepoch(), updated_at = unixepoch()
WHERE id = sqlc.arg(id) AND state = 'OPEN';

-- name: ListRetireCandidates :many
SELECT c.id, c.node_id, c."trigger", c.evidence_json, c.state, c.resolved_by,
       c.resolved_at, c.created_at, c.updated_at, n.file_name, n.file_path
FROM retire_candidates c
JOIN media_nodes n ON n.id = c.node_id
WHERE c.state = sqlc.arg(state)
  AND (c."trigger" = sqlc.narg(trigger_name) OR sqlc.narg(trigger_name) IS NULL)
  AND c.id > sqlc.arg(after_id)
  -- A trashed or archived file's device delete waits, unlisted, until the
  -- file is back.
  AND (c.state <> 'OPEN' OR c."trigger" <> 'DEVICE_DELETE'
       OR n.lifecycle_state NOT IN ('TRASHED', 'ARCHIVED'))
ORDER BY c.id
LIMIT sqlc.arg('limit');
