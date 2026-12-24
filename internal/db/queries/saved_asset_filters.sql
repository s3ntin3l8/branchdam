-- saved_asset_filters: per-user saved Assets page filter query strings
-- (00116_saved_asset_filters.sql). Every read, update and delete scopes by
-- user_id so another user's id behaves as not found.

-- name: CreateSavedAssetFilter :one
INSERT INTO saved_asset_filters (user_id, name, query, created_at, updated_at)
VALUES (?1, ?2, ?3, unixepoch(), unixepoch())
RETURNING *;

-- name: ListSavedAssetFilters :many
SELECT id, user_id, name, query, created_at, updated_at
FROM saved_asset_filters
WHERE user_id = ?1
ORDER BY name COLLATE NOCASE, id;

-- name: RenameSavedAssetFilter :one
UPDATE saved_asset_filters
SET name = ?3, updated_at = unixepoch()
WHERE id = ?1 AND user_id = ?2
RETURNING *;

-- name: DeleteSavedAssetFilter :execrows
DELETE FROM saved_asset_filters
WHERE id = ?1 AND user_id = ?2;

-- name: GetSavedAssetFilterName :one
SELECT name FROM saved_asset_filters
WHERE id = ?1 AND user_id = ?2;

-- name: CountSavedAssetFilters :one
SELECT COUNT(*) FROM saved_asset_filters
WHERE user_id = ?1;

-- Names compare without ASCII case. except_id skips the row being renamed
-- (0 when creating).
-- name: CountSavedAssetFiltersNamed :one
SELECT COUNT(*) FROM saved_asset_filters
WHERE user_id = sqlc.arg(user_id)
  AND name = sqlc.arg(name) COLLATE NOCASE
  AND id != sqlc.arg(except_id);
