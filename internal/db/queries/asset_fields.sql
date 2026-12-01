-- name: ListAssetFields :many
-- Every source's value for one node; the caller picks the effective one
-- with the same precedence as v_asset_fields_effective.
SELECT id, node_id, field, value, source, user_id, updated_at
FROM asset_fields
WHERE node_id = ?1
ORDER BY field, source;

-- name: UpsertUserAssetField :one
INSERT INTO asset_fields (node_id, field, value, source, user_id)
VALUES (sqlc.arg('node_id'), sqlc.arg('field'), sqlc.arg('value'), 'user', sqlc.arg('user_id'))
ON CONFLICT (node_id, field, source) DO UPDATE
SET value = excluded.value, user_id = excluded.user_id, updated_at = unixepoch()
RETURNING id, node_id, field, value, source, user_id, updated_at;

-- name: DeleteUserAssetField :execrows
-- Clears the user override; a lower source becomes effective again.
DELETE FROM asset_fields
WHERE node_id = sqlc.arg('node_id') AND field = sqlc.arg('field') AND source = 'user';

-- name: ListFieldMetadata :many
-- The embedded field keys (internal/fields) of the given nodes; both
-- arguments are JSON arrays.
SELECT node_id, key, value FROM node_metadata
WHERE source = 'exiftool'
  AND key IN (SELECT value FROM json_each(CAST(sqlc.arg(keys) AS TEXT)))
  AND node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
ORDER BY node_id, key;

-- name: ListEmbeddedAssetFields :many
SELECT node_id, field, value FROM asset_fields
WHERE source = 'embedded'
  AND node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
ORDER BY node_id, field;

-- name: UpsertEmbeddedAssetField :exec
INSERT INTO asset_fields (node_id, field, value, source, user_id)
VALUES (sqlc.arg('node_id'), sqlc.arg('field'), sqlc.arg('value'), 'embedded', NULL)
ON CONFLICT (node_id, field, source) DO UPDATE
SET value = excluded.value, updated_at = unixepoch()
WHERE asset_fields.value IS NOT excluded.value;

-- name: DeleteEmbeddedAssetField :exec
DELETE FROM asset_fields
WHERE node_id = sqlc.arg('node_id') AND field = sqlc.arg('field') AND source = 'embedded';
