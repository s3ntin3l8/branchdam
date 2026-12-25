-- name: ListLiveNodesByUUID :many
-- The live nodes (not archived, trashed or superseded) among the given UUIDs
-- (a JSON array of strings).
SELECT id, node_uuid FROM media_nodes
WHERE node_uuid IN (SELECT value FROM json_each(CAST(sqlc.arg(node_uuids) AS TEXT)))
  AND lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
  AND superseded_by IS NULL
ORDER BY id;

-- name: ListNodeIDsByUUID :many
-- Every node among the given UUIDs (a JSON array of strings), whatever its
-- lifecycle state.
SELECT id, node_uuid FROM media_nodes
WHERE node_uuid IN (SELECT value FROM json_each(CAST(sqlc.arg(node_uuids) AS TEXT)))
ORDER BY id;

-- name: UpsertCatalogAnnotation :execrows
-- updated_at and revision move only when the content changes, so re-sending
-- an unchanged snapshot does not make its catalog the most recent one.
-- revision is the next number of the whole table (one writer, so no race).
INSERT INTO catalog_annotations (app, catalog_key, node_id, rating, pick, color_label, edited_at, edit_tools_json, revision)
VALUES (sqlc.arg(app), sqlc.arg(catalog_key), sqlc.arg(node_id), sqlc.narg(rating), sqlc.narg(pick),
        sqlc.narg(color_label), sqlc.narg(edited_at), sqlc.narg(edit_tools_json),
        (SELECT COALESCE(MAX(c.revision), 0) + 1 FROM catalog_annotations c))
ON CONFLICT (app, catalog_key, node_id) DO UPDATE SET
    rating = excluded.rating, pick = excluded.pick, color_label = excluded.color_label,
    edited_at = excluded.edited_at, edit_tools_json = excluded.edit_tools_json,
    updated_at = unixepoch(),
    revision = (SELECT COALESCE(MAX(c.revision), 0) + 1 FROM catalog_annotations c)
WHERE catalog_annotations.rating IS NOT excluded.rating
   OR catalog_annotations.pick IS NOT excluded.pick
   OR catalog_annotations.color_label IS NOT excluded.color_label
   OR catalog_annotations.edited_at IS NOT excluded.edited_at
   OR catalog_annotations.edit_tools_json IS NOT excluded.edit_tools_json;

-- name: GetCatalogAnnotation :one
-- One catalog's annotation of one node, edit state included.
SELECT * FROM catalog_annotations
WHERE app = sqlc.arg(app) AND catalog_key = sqlc.arg(catalog_key) AND node_id = sqlc.arg(node_id);

-- name: ListCatalogAnnotationNodes :many
-- The nodes one catalog annotates.
SELECT node_id FROM catalog_annotations
WHERE app = sqlc.arg(app) AND catalog_key = sqlc.arg(catalog_key)
ORDER BY node_id;

-- name: DeleteCatalogAnnotationsForNodes :execrows
-- Only the one catalog's rows, never another catalog's.
DELETE FROM catalog_annotations
WHERE app = sqlc.arg(app) AND catalog_key = sqlc.arg(catalog_key)
  AND node_id IN (SELECT CAST(value AS INTEGER) FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)));

-- name: ListCatalogAnnotationsForNodes :many
-- Every catalog's annotation of the given nodes (a JSON array of ids), most
-- recently changed first (revision, not the second-granularity updated_at),
-- so the first row with a value for a field wins.
SELECT node_id, rating, pick, color_label, updated_at FROM catalog_annotations
WHERE node_id IN (SELECT CAST(value AS INTEGER) FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
ORDER BY node_id, revision DESC, id DESC;

-- name: ListCatalogPicks :many
-- The pick or reject flags of the given nodes (a JSON array of ids), most
-- recently changed first, so the first row of a node wins.
SELECT node_id, pick FROM catalog_annotations
WHERE pick IS NOT NULL
  AND node_id IN (SELECT CAST(value AS INTEGER) FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
ORDER BY node_id, revision DESC, id DESC;

-- name: ListCatalogAssetFields :many
SELECT node_id, field, value FROM asset_fields
WHERE source = 'catalog'
  AND node_id IN (SELECT CAST(value AS INTEGER) FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
ORDER BY node_id, field;

-- name: UpsertCatalogAssetField :exec
INSERT INTO asset_fields (node_id, field, value, source, user_id)
VALUES (sqlc.arg('node_id'), sqlc.arg('field'), sqlc.arg('value'), 'catalog', NULL)
ON CONFLICT (node_id, field, source) DO UPDATE
SET value = excluded.value, updated_at = unixepoch()
WHERE asset_fields.value IS NOT excluded.value;

-- name: DeleteCatalogAssetField :exec
DELETE FROM asset_fields
WHERE node_id = sqlc.arg('node_id') AND field = sqlc.arg('field') AND source = 'catalog';

-- name: ListCatalogTags :many
SELECT node_id, tag FROM asset_tags
WHERE source = 'catalog'
  AND node_id IN (SELECT CAST(value AS INTEGER) FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
ORDER BY node_id, tag;

-- name: UpsertCatalogTag :execrows
-- A catalog pick or reject. Outranks embedded, auto and lineage, never user
-- or assistant, and never re-adds a tag a person removed.
INSERT INTO asset_tags (node_id, tag, source, created_by_user_id)
SELECT sqlc.arg(node_id), sqlc.arg(tag), 'catalog', sqlc.arg(created_by_user_id)
WHERE NOT EXISTS (SELECT 1 FROM asset_tags_hidden h WHERE h.node_id = sqlc.arg(node_id) AND h.tag = sqlc.arg(tag))
ON CONFLICT (node_id, tag) DO UPDATE SET
    source = 'catalog', created_by_user_id = excluded.created_by_user_id, pat_id = NULL,
    confidence = NULL, model = NULL, source_node_id = NULL
WHERE asset_tags.source IN ('embedded', 'auto', 'lineage');

-- name: DeleteCatalogTag :exec
DELETE FROM asset_tags WHERE node_id = ?1 AND tag = ?2 AND source = 'catalog';

-- name: ListCatalogEditsForNode :many
-- Every catalog's edit state of one node (only rows with edited_at), most
-- recently changed first (revision, not the second-granularity updated_at).
SELECT app, edited_at, edit_tools_json FROM catalog_annotations
WHERE node_id = sqlc.arg(node_id) AND edited_at IS NOT NULL
ORDER BY revision DESC, id DESC;

-- name: GetEditState :one
-- One file's develop state (v_edit_state); no row means no settings.
SELECT node_id,
       CAST(COALESCE(settings_at, 0) AS INTEGER) AS settings_at,
       CAST(exported_at IS NOT NULL AS INTEGER) AS has_export,
       CAST(COALESCE(exported_at, 0) AS INTEGER) AS exported_at
FROM v_edit_state
WHERE node_id = sqlc.arg(node_id);
