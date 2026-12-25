-- publish_overrides and the reads that load a publish group
-- (docs/curation.md 3). Id lists are JSON arrays.

-- name: ListPublishNodes :many
-- Each node with its signals. is_copy marks an Immich copy (target of an
-- immich_export edge, or a reconciler copy), is_frame a frame-set frame.
SELECT n.id, n.file_ext,
       CAST(n.lifecycle_state IN ('ACTIVE', 'HIDDEN') AS INTEGER) AS is_live,
       CAST(n.lifecycle_state = 'ACTIVE' AS INTEGER) AS is_active,
       CAST(n.superseded_by IS NOT NULL AS INTEGER) AS is_superseded,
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
                      AND fr.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')) AS INTEGER) AS is_frame
FROM media_nodes n
LEFT JOIN publish_overrides o ON o.node_id = n.id
WHERE n.id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
ORDER BY n.id;

-- name: ListPublishParentEdges :many
-- The group-forming edges into the given nodes.
SELECT e.source_node_id, e.target_node_id, e.relationship_type, e.resolver
FROM media_edges e
WHERE e.target_node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
  AND e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
  AND e.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'CAMERA_PAIR')
ORDER BY e.target_node_id, e.source_node_id, e.id;

-- name: ListPublishChildIDs :many
-- The nodes one group-forming edge below the given ones.
SELECT DISTINCT e.target_node_id
FROM media_edges e
WHERE e.source_node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
  AND e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
  AND e.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'CAMERA_PAIR')
ORDER BY e.target_node_id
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
