-- name: ListExportEffectiveFields :many
-- The effective (user > catalog > assistant > embedded) value of every asset field
-- for a page of nodes, for GET /api/v1/export/metadata.*. node_ids is a JSON
-- array; the view is migration 00067's single definition of "effective".
SELECT node_id, field, value FROM v_asset_fields_effective
WHERE node_id IN (SELECT value FROM json_each(CAST(sqlc.arg('node_ids') AS TEXT)))
ORDER BY node_id, field;

-- name: ListExportTags :many
-- Every projected tag of a page of nodes; same -joined export order as the
-- asset detail page (asset_tags.tag ASC).
SELECT node_id, tag FROM asset_tags
WHERE node_id IN (SELECT value FROM json_each(CAST(sqlc.arg('node_ids') AS TEXT)))
ORDER BY node_id, tag ASC;

-- name: ListExportPeople :many
SELECT node_id, person_name FROM node_people
WHERE node_id IN (SELECT value FROM json_each(CAST(sqlc.arg('node_ids') AS TEXT)))
ORDER BY node_id, person_name ASC;

-- name: ListExportLocations :many
-- The effective resolved place and point of a page of nodes (node_locations
-- holds one row per node: own GPS, DJI telemetry, lineage or a person's
-- manual override).
SELECT node_id, lat, lon, country, admin1, city
FROM node_locations
WHERE node_id IN (SELECT value FROM json_each(CAST(sqlc.arg('node_ids') AS TEXT)))
ORDER BY node_id;

-- name: ListExportPlaces :many
-- Named places whose radius contains a page of nodes.
SELECT np.node_id, p.name
FROM node_places np JOIN places p ON p.id = np.place_id
WHERE np.node_id IN (SELECT value FROM json_each(CAST(sqlc.arg('node_ids') AS TEXT)))
ORDER BY np.node_id, p.name COLLATE NOCASE, p.id;

-- name: ListExportCaptureOffsets :many
-- The capture-time zone offset a file itself carries (EXIF:OffsetTimeOriginal,
-- e.g. "+02:00"), the only zone marker a scan persists today. A node without
-- one has no known local capture time.
SELECT node_id, value FROM node_metadata
WHERE source = 'exiftool' AND key = 'EXIF:OffsetTimeOriginal'
  AND node_id IN (SELECT value FROM json_each(CAST(sqlc.arg('node_ids') AS TEXT)))
ORDER BY node_id;

-- name: ListExportMasterPaths :many
-- The nearest TIER3_MASTER_ARCHIVE ancestor of each node in a page, walking
-- target->source over active, non-REJECTED edges through live nodes (the same
-- walk ListAncestors does). depth 0 is the node itself, so a master on the
-- archive location reports its own path. The caller takes the first row per
-- node (lowest depth, then lowest id).
-- The depth cap bounds a cyclic graph; resolution refuses to create cycles,
-- but old agent data is untrusted.
-- Anchor aliases every column for sqlc's SQLite parser.
WITH RECURSIVE roots(id) AS (
    SELECT CAST(value AS INTEGER) AS id
    FROM json_each(CAST(sqlc.arg('node_ids') AS TEXT))
),
walk(node_id, ancestor_id, depth) AS (
    SELECT r.id AS node_id, r.id AS ancestor_id, CAST(0 AS INTEGER) AS depth
    FROM roots r
    UNION
    SELECT w.node_id AS node_id, e.source_node_id AS ancestor_id,
           CAST(w.depth + 1 AS INTEGER) AS depth
    FROM walk w
    JOIN media_edges e ON e.target_node_id = w.ancestor_id
    JOIN media_nodes n ON n.id = e.source_node_id
    WHERE e.is_active = 1 AND e.review_state <> 'REJECTED'
      -- A clip is not a film's master.
      AND e.relationship_type <> 'USED_IN'
      AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
      AND w.depth < 16
)
SELECT w.node_id, m.file_path AS master_path
FROM walk w
JOIN media_nodes m ON m.id = w.ancestor_id
JOIN storage_locations s ON s.id = m.storage_location_id
WHERE s.tier = 'TIER3_MASTER_ARCHIVE'
  AND m.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
ORDER BY w.node_id, w.depth ASC, m.id ASC;
