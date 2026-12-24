-- Facet count queries for GET /api/v1/assets/facets.
-- Each query takes a JSON array of media_nodes.id values representing the
-- current filtered set (excluding that facet's own filter) and returns only
-- values with count > 0.

-- name: CountAssetCameraMakeFacets :many
SELECT CAST(COALESCE(n.camera_make, '') AS TEXT) AS value,
       COUNT(*) AS count
FROM json_each(sqlc.arg('ids')) AS j
JOIN media_nodes n ON n.id = CAST(j.value AS INTEGER)
WHERE n.camera_make IS NOT NULL AND n.camera_make != ''
GROUP BY n.camera_make
ORDER BY count DESC, n.camera_make ASC;

-- name: CountAssetCameraModelFacets :many
SELECT CAST(COALESCE(n.camera_model, '') AS TEXT) AS value,
       COUNT(*) AS count
FROM json_each(sqlc.arg('ids')) AS j
JOIN media_nodes n ON n.id = CAST(j.value AS INTEGER)
WHERE n.camera_model IS NOT NULL AND n.camera_model != ''
GROUP BY n.camera_model
ORDER BY count DESC, n.camera_model ASC;

-- name: CountAssetPersonFacets :many
SELECT np.person_name AS value,
       COUNT(*) AS count
FROM json_each(sqlc.arg('ids')) AS j
JOIN node_people np ON np.node_id = CAST(j.value AS INTEGER)
GROUP BY np.person_name
ORDER BY count DESC, np.person_name COLLATE NOCASE ASC;

-- name: CountAssetLocationFacets :many
WITH ids AS (
    SELECT CAST(j.value AS INTEGER) AS id
    FROM json_each(sqlc.arg('ids')) AS j
    LIMIT -1
),
matches AS (
    SELECT nl.node_id, nl.city AS value
    FROM ids
    JOIN node_locations nl ON nl.node_id = ids.id
    WHERE nl.city != ''
    UNION
    SELECT nl.node_id, nl.admin1 AS value
    FROM ids
    JOIN node_locations nl ON nl.node_id = ids.id
    WHERE nl.admin1 != ''
    UNION
    SELECT nl.node_id, nl.country AS value
    FROM ids
    JOIN node_locations nl ON nl.node_id = ids.id
    WHERE nl.country != ''
    UNION
    SELECT np.node_id, pl.name AS value
    FROM ids
    JOIN node_places np ON np.node_id = ids.id
    JOIN places pl ON pl.id = np.place_id
    WHERE pl.name != ''
)
SELECT CAST(MIN(m.value) AS TEXT) AS value,
       COUNT(*) AS count
FROM matches m
GROUP BY m.value COLLATE NOCASE
ORDER BY count DESC, value COLLATE NOCASE ASC;

-- name: CountAssetLabelFacets :many
-- Queries asset_fields directly with the v_asset_fields_effective precedence
-- rule (user > catalog > assistant > embedded). CROSS JOIN forces SQLite to
-- drive from json_each(ids) and seek into UNIQUE (node_id, field, source)
-- instead of scanning idx_asset_fields_field.
SELECT CAST(MIN(f.value) AS TEXT) AS value,
       COUNT(*) AS count
FROM json_each(sqlc.arg('ids')) AS j
CROSS JOIN asset_fields f
  ON f.node_id = CAST(j.value AS INTEGER) AND f.field = 'label'
WHERE f.value != ''
  AND NOT EXISTS (
      SELECT 1 FROM asset_fields g
      WHERE g.node_id = f.node_id AND g.field = 'label'
        AND (CASE g.source WHEN 'user' THEN 0 WHEN 'catalog' THEN 1 WHEN 'assistant' THEN 2 ELSE 3 END)
          < (CASE f.source WHEN 'user' THEN 0 WHEN 'catalog' THEN 1 WHEN 'assistant' THEN 2 ELSE 3 END))
GROUP BY f.value COLLATE NOCASE
ORDER BY count DESC, value COLLATE NOCASE ASC;

-- name: CountAssetRatingFacets :many
SELECT CAST(f.value AS INTEGER) AS rating,
       COUNT(*) AS count
FROM json_each(sqlc.arg('ids')) AS j
CROSS JOIN asset_fields f
  ON f.node_id = CAST(j.value AS INTEGER) AND f.field = 'rating'
WHERE CAST(f.value AS INTEGER) >= 1
  AND NOT EXISTS (
      SELECT 1 FROM asset_fields g
      WHERE g.node_id = f.node_id AND g.field = 'rating'
        AND (CASE g.source WHEN 'user' THEN 0 WHEN 'catalog' THEN 1 WHEN 'assistant' THEN 2 ELSE 3 END)
          < (CASE f.source WHEN 'user' THEN 0 WHEN 'catalog' THEN 1 WHEN 'assistant' THEN 2 ELSE 3 END))
GROUP BY CAST(f.value AS INTEGER)
ORDER BY rating DESC;

-- name: CountAssetFlagFacets :many
-- Counts the effective pick field, matching the ?pick= filter. A stored
-- 'none' is not a facet value.
SELECT CAST(f.value AS TEXT) AS value,
       COUNT(*) AS count
FROM json_each(sqlc.arg('ids')) AS j
CROSS JOIN asset_fields f
  ON f.node_id = CAST(j.value AS INTEGER) AND f.field = 'pick'
WHERE f.value IN ('pick', 'reject')
  AND NOT EXISTS (
      SELECT 1 FROM asset_fields g
      WHERE g.node_id = f.node_id AND g.field = 'pick'
        AND (CASE g.source WHEN 'user' THEN 0 WHEN 'catalog' THEN 1 WHEN 'assistant' THEN 2 ELSE 3 END)
          < (CASE f.source WHEN 'user' THEN 0 WHEN 'catalog' THEN 1 WHEN 'assistant' THEN 2 ELSE 3 END))
GROUP BY f.value
ORDER BY f.value ASC;

-- name: CountAssetFPSFacets :many
SELECT CAST(round(CAST(nm.value AS REAL), 2) AS REAL) AS fps,
       COUNT(*) AS count
FROM json_each(sqlc.arg('ids')) AS j
JOIN node_metadata nm
  ON nm.node_id = CAST(j.value AS INTEGER)
 AND nm.source = 'ffprobe'
 AND nm.key = 'ffprobe:fps'
WHERE CAST(nm.value AS REAL) > 0
GROUP BY round(CAST(nm.value AS REAL), 2)
ORDER BY fps ASC;

-- name: CountAssetHDRFacets :many
SELECT nm.value AS value,
       COUNT(*) AS count
FROM json_each(sqlc.arg('ids')) AS j
JOIN node_metadata nm
  ON nm.node_id = CAST(j.value AS INTEGER)
 AND nm.source = 'ffprobe'
 AND nm.key = 'ffprobe:hdr'
WHERE nm.value IN ('pq', 'hlg', 'none')
GROUP BY nm.value
ORDER BY count DESC, nm.value ASC;

-- name: CountAssetColorProfileFacets :many
SELECT nm.value AS value,
       COUNT(*) AS count
FROM json_each(sqlc.arg('ids')) AS j
JOIN node_metadata nm
  ON nm.node_id = CAST(j.value AS INTEGER)
 AND nm.source = 'internal'
 AND nm.key = 'internal:color_profile'
WHERE nm.value != ''
GROUP BY nm.value
ORDER BY count DESC, nm.value ASC;

-- name: CountAssetStorageLocationFacets :many
SELECT n.storage_location_id AS id,
       sl.name AS label,
       COUNT(*) AS count
FROM json_each(sqlc.arg('ids')) AS j
JOIN media_nodes n ON n.id = CAST(j.value AS INTEGER)
JOIN storage_locations sl ON sl.id = n.storage_location_id
GROUP BY n.storage_location_id, sl.name
ORDER BY count DESC, sl.name COLLATE NOCASE ASC, n.storage_location_id ASC;

-- name: CountAssetLifecycleStateFacets :many
SELECT n.lifecycle_state AS value,
       COUNT(*) AS count
FROM json_each(sqlc.arg('ids')) AS j
JOIN media_nodes n ON n.id = CAST(j.value AS INTEGER)
GROUP BY n.lifecycle_state
ORDER BY count DESC, n.lifecycle_state ASC;

-- name: CountAssetGraphStatusFacets :many
SELECT n.graph_status AS value,
       COUNT(*) AS count
FROM json_each(sqlc.arg('ids')) AS j
JOIN media_nodes n ON n.id = CAST(j.value AS INTEGER)
GROUP BY n.graph_status
ORDER BY count DESC, n.graph_status ASC;

-- name: CountAssetMediaTypeFacets :one
WITH video_ext AS (
    SELECT CAST(j.value AS TEXT) AS ext FROM json_each(sqlc.arg('video_extensions')) AS j LIMIT -1
),
audio_ext AS (
    SELECT CAST(j.value AS TEXT) AS ext FROM json_each(sqlc.arg('audio_extensions')) AS j LIMIT -1
),
photo_ext AS (
    SELECT CAST(j.value AS TEXT) AS ext FROM json_each(sqlc.arg('photo_extensions')) AS j LIMIT -1
),
params AS (
    SELECT CAST(sqlc.arg('include_companions') AS BOOLEAN) AS include_companions
)
SELECT CAST(COALESCE(SUM(CASE
           WHEN lower(ltrim(n.file_ext, '.')) IN (SELECT ext FROM photo_ext)
                AND NOT EXISTS (
                    SELECT 1 FROM media_edges e
                    WHERE e.relationship_type = 'FRAME_OF' AND e.is_active = 1
                      AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
                      AND (e.source_node_id = n.id OR e.target_node_id = n.id))
           THEN 1 ELSE 0 END), 0) AS INTEGER) AS photo_count,
       CAST(COALESCE(SUM(CASE
           WHEN lower(ltrim(n.file_ext, '.')) IN (SELECT ext FROM video_ext)
           THEN 1 ELSE 0 END), 0) AS INTEGER) AS video_count,
       CAST(COALESCE(SUM(CASE
           WHEN lower(ltrim(n.file_ext, '.')) IN (SELECT ext FROM audio_ext)
           THEN 1 ELSE 0 END), 0) AS INTEGER) AS audio_count,
       CAST(COALESCE(SUM(CASE
           WHEN frame_file_kind(n.file_name) = 'timelapse'
                AND EXISTS (
                    SELECT 1 FROM media_edges e
                    WHERE e.relationship_type = 'FRAME_OF' AND e.is_active = 1
                      AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
                      AND (e.source_node_id = n.id
                           OR (e.target_node_id = n.id AND p.include_companions)))
           THEN 1 ELSE 0 END), 0) AS INTEGER) AS timelapse_count,
       CAST(COALESCE(SUM(CASE
           WHEN frame_file_kind(n.file_name) = 'panorama'
                AND EXISTS (
                    SELECT 1 FROM media_edges e
                    WHERE e.relationship_type = 'FRAME_OF' AND e.is_active = 1
                      AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
                      AND (e.source_node_id = n.id
                           OR (e.target_node_id = n.id AND p.include_companions)))
           THEN 1 ELSE 0 END), 0) AS INTEGER) AS panorama_count
FROM json_each(sqlc.arg('ids')) AS j
JOIN media_nodes n ON n.id = CAST(j.value AS INTEGER)
CROSS JOIN params p;

-- name: CountAssetOriginFacets :many
SELECT CAST(o.kind AS TEXT) AS value,
       COUNT(*) AS count
FROM json_each(sqlc.arg('ids')) AS j
CROSS JOIN node_origins o ON o.node_id = CAST(j.value AS INTEGER)
WHERE o.kind IS NOT NULL
GROUP BY o.kind
ORDER BY o.kind ASC;

-- name: CountAssetDeviceFacets :many
-- The label is the newest pairing's, so a revoked device keeps its name.
SELECT CAST(o.agent_id AS TEXT) AS value,
       CAST(COALESCE((SELECT p.friendly_label FROM device_pairings p
                      WHERE p.agent_id = o.agent_id
                      ORDER BY p.id DESC LIMIT 1), '') AS TEXT) AS label,
       COUNT(*) AS count
FROM json_each(sqlc.arg('ids')) AS j
CROSS JOIN node_origins o ON o.node_id = CAST(j.value AS INTEGER)
WHERE o.agent_id IS NOT NULL
GROUP BY o.agent_id
ORDER BY label ASC, value ASC;
