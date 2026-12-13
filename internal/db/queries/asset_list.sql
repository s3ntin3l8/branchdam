-- Batched per-page reads behind the asset list's extra columns. Each takes
-- the page's node ids as a JSON array.

-- name: ListRatingLabelFields :many
-- Every source's rating and label; the caller picks the effective one with
-- fields.Effective, as GET /api/v1/assets/{id}/fields does.
SELECT id, node_id, field, value, source, user_id, updated_at
FROM asset_fields
WHERE field IN ('rating', 'label')
  AND node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
ORDER BY node_id, field, source;

-- name: ListAssetTagNames :many
SELECT node_id, tag
FROM asset_tags
WHERE node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
ORDER BY node_id, tag;

-- name: ListAssetPlaceNames :many
SELECT node_id, city, country, country_code
FROM node_locations
WHERE node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)));

-- name: ListAssetFrameRates :many
SELECT node_id, value
FROM node_metadata
WHERE source = 'ffprobe' AND key = 'ffprobe:fps'
  AND node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)));
