-- name: ListSidecarOwnedFields :many
-- The values a person (or the assistant) set on a page of nodes: the asset
-- fields the sidecar write-back owns. Embedded rows are the file's own and
-- are never written back, and nor is pick yet. node_ids is a JSON array.
SELECT node_id, field, value, source FROM asset_fields
WHERE source IN ('user', 'assistant') AND field <> 'pick'
  AND node_id IN (SELECT value FROM json_each(CAST(sqlc.arg('node_ids') AS TEXT)))
ORDER BY node_id, field, source;

-- name: ListSidecarOwnedTags :many
-- The tags a person (or the assistant) put on a page of nodes. Embedded,
-- lineage and auto tags are derived from files and edges and stay out of the
-- sidecar. node_ids is a JSON array.
SELECT node_id, tag FROM asset_tags
WHERE source IN ('user', 'assistant')
  AND node_id IN (SELECT value FROM json_each(CAST(sqlc.arg('node_ids') AS TEXT)))
ORDER BY node_id, tag ASC;
