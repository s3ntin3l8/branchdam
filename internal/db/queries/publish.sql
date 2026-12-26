-- publish_overrides and the reads that load a publish group
-- (docs/curation.md 3). Id lists are JSON arrays.

-- name: ListPublishNodes :many
-- Each node with its signals. is_copy marks an Immich copy (target of an
-- immich_export edge, or a reconciler copy), is_frame a frame-set frame.
-- in_review also counts a candidate on any version the node superseded.
WITH RECURSIVE versions(node_id, version_id) AS (
    SELECT CAST(value AS INTEGER) AS node_id, CAST(value AS INTEGER) AS version_id
    FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT))
    UNION
    SELECT v.node_id, p.id
    FROM versions v
    JOIN media_nodes p ON p.superseded_by = v.version_id
)
SELECT n.id, n.file_ext,
       CAST(n.lifecycle_state IN ('ACTIVE', 'HIDDEN') AS INTEGER) AS is_live,
       CAST(n.lifecycle_state = 'ACTIVE' AS INTEGER) AS is_active,
       CAST(COALESCE(n.superseded_by, 0) AS INTEGER) AS successor_id,
       CAST(COALESCE(v.original_node_id, 0) AS INTEGER) AS edit_of,
       CAST(COALESCE(v.export_name, '') AS TEXT) AS edit_name,
       CAST(COALESCE(v.sequence, 0) AS INTEGER) AS edit_sequence,
       CAST(COALESCE(o.action, '') AS TEXT) AS choice,
       CAST(COALESCE(o.pinned, 0) AS INTEGER) AS pinned,
       CAST(EXISTS (SELECT 1 FROM v_asset_fields_effective f
                    WHERE f.node_id = n.id AND f.field = 'pick' AND f.value = 'reject') AS INTEGER) AS rejected,
       CAST(EXISTS (SELECT 1 FROM media_edges c
                    WHERE c.target_node_id = n.id AND c.resolver = 'immich_export'
                      AND c.is_active = 1 AND c.review_state <> 'REJECTED')
            OR EXISTS (SELECT 1 FROM published_copies p WHERE p.copy_node_id = n.id) AS INTEGER) AS is_copy,
       CAST(EXISTS (SELECT 1 FROM media_edges fr
                    WHERE fr.target_node_id = n.id AND fr.relationship_type = 'FRAME_OF'
                      AND fr.is_active = 1
                      AND fr.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')) AS INTEGER) AS is_frame,
       CAST(n.lifecycle_state = 'TRASHED' AS INTEGER) AS is_trashed,
       CAST(EXISTS (SELECT 1 FROM published_copies a
                    WHERE a.source_node_id = n.id AND a.adopted = 1) AS INTEGER) AS adopted,
       CAST(EXISTS (SELECT 1 FROM retire_candidates r
                    WHERE r.node_id IN (SELECT v.version_id FROM versions v WHERE v.node_id = n.id)
                      AND r.state = 'OPEN' AND r."trigger" = 'USED_IN_FINAL'
                      AND json_extract(r.evidence_json, '$.hide') = 1) AS INTEGER) AS in_review,
       CAST(EXISTS (SELECT 1 FROM retire_candidates r
                    WHERE r.node_id = n.id AND r."trigger" = 'DEVICE_DELETE'
                      AND r.state = 'OPEN') AS INTEGER) AS device_deleted
FROM media_nodes n
LEFT JOIN publish_overrides o ON o.node_id = n.id
LEFT JOIN edit_versions v ON v.node_id = n.id
WHERE n.id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
ORDER BY n.id;

-- name: ListPublishParentEdges :many
-- The group-forming edges into the given nodes or into a version one of them
-- superseded, so a re-saved file stays in its group. target_node_id is the
-- given node, edge_target_id the version the edge is on. source_node_id may
-- itself be superseded. REJECTED edges are returned too: a rejection on one
-- version holds against a link on another. A published copy's edge is not
-- inherited.
WITH RECURSIVE versions(node_id, version_id) AS (
    SELECT CAST(value AS INTEGER) AS node_id, CAST(value AS INTEGER) AS version_id
    FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT))
    UNION
    SELECT v.node_id, n.id
    FROM versions v
    JOIN media_nodes n ON n.superseded_by = v.version_id
)
SELECT e.source_node_id, v.node_id AS target_node_id, e.target_node_id AS edge_target_id,
       e.relationship_type, e.resolver, e.review_state,
       CAST(COALESCE(e.reviewed_at, 0) AS INTEGER) AS reviewed
FROM versions v
JOIN media_edges e ON e.target_node_id = v.version_id
WHERE e.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'CAMERA_PAIR')
  AND ((e.is_active = 1 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED'))
       OR e.review_state = 'REJECTED')
  AND (v.version_id = v.node_id OR e.resolver <> 'immich_export')
ORDER BY v.node_id, e.source_node_id, e.id;

-- name: ListPublishChildIDs :many
-- The nodes one group-forming edge below the given ones or below a version one
-- of them superseded, each as its latest version.
WITH RECURSIVE versions(node_id, version_id) AS (
    SELECT CAST(value AS INTEGER) AS node_id, CAST(value AS INTEGER) AS version_id
    FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT))
    UNION
    SELECT v.node_id, n.id
    FROM versions v
    JOIN media_nodes n ON n.superseded_by = v.version_id
),
targets(id) AS (
    SELECT e.target_node_id AS id
    FROM versions v
    JOIN media_edges e ON e.source_node_id = v.version_id
    WHERE e.is_active = 1
      AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
      AND e.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'CAMERA_PAIR')
      AND (v.version_id = v.node_id OR e.resolver <> 'immich_export')
    UNION
    SELECT n.superseded_by
    FROM targets t
    JOIN media_nodes n ON n.id = t.id
    WHERE n.superseded_by IS NOT NULL
)
SELECT m.id
FROM targets t
JOIN media_nodes m ON m.id = t.id
WHERE m.superseded_by IS NULL
ORDER BY m.id
LIMIT sqlc.arg('limit');

-- name: SetPublishAction :exec
INSERT INTO publish_overrides (node_id, action, user_id)
VALUES (sqlc.arg(node_id), sqlc.arg(choice), sqlc.arg(user_id))
ON CONFLICT (node_id) DO UPDATE
SET action = excluded.action, user_id = excluded.user_id, updated_at = unixepoch();

-- name: SetPublishPinned :exec
INSERT INTO publish_overrides (node_id, pinned, user_id)
VALUES (sqlc.arg(node_id), 1, sqlc.arg(user_id))
ON CONFLICT (node_id) DO UPDATE
SET pinned = 1, user_id = excluded.user_id, updated_at = unixepoch();

-- name: UnpinPublishOverride :execrows
UPDATE publish_overrides
SET pinned = 0, user_id = sqlc.arg(user_id), updated_at = unixepoch()
WHERE node_id = sqlc.arg(node_id) AND pinned = 1;

-- name: ClearPublishAction :execrows
UPDATE publish_overrides
SET action = NULL, user_id = sqlc.arg(user_id), updated_at = unixepoch()
WHERE node_id = sqlc.arg(node_id) AND action IS NOT NULL;

-- name: ClearManualPublish :execrows
-- Drops a manual publish only; an unpublish stays.
UPDATE publish_overrides
SET action = NULL, user_id = sqlc.arg(user_id), updated_at = unixepoch()
WHERE node_id = sqlc.arg(node_id) AND action = 'PUBLISH';

-- name: CopyPublishOverride :exec
-- Carries a superseded node's override to its successor. One the successor
-- already has is kept.
INSERT INTO publish_overrides (node_id, action, pinned, user_id, updated_at)
SELECT sqlc.arg(successor_id), o.action, o.pinned, o.user_id, o.updated_at
FROM publish_overrides o
WHERE o.node_id = sqlc.arg(superseded_id)
ON CONFLICT (node_id) DO NOTHING;

-- name: GetPublishOverride :one
SELECT node_id, action, pinned, user_id, updated_at
FROM publish_overrides
WHERE node_id = sqlc.arg(node_id);

-- name: ListPublishStates :many
-- The publish state of each file among node_ids that is not "no".
SELECT node_id, state FROM v_publish_state
WHERE node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
  AND state <> 'no';

-- name: IsImmichCopy :one
-- The is_copy rule of ListPublishNodes for one node.
SELECT CAST(EXISTS (SELECT 1 FROM media_edges c
                    WHERE c.target_node_id = sqlc.arg(node_id) AND c.resolver = 'immich_export'
                      AND c.is_active = 1 AND c.review_state <> 'REJECTED')
            OR EXISTS (SELECT 1 FROM published_copies p
                       WHERE p.copy_node_id = sqlc.arg(node_id)) AS INTEGER) AS is_copy;
