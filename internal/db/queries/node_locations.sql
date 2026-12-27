-- name: ListGeotagCandidates :many
-- Live nodes whose stored location differs from the one their evidence
-- calls for, in node-id order after after_id (keyset). Precedence:
--   1. own GPS (exiftool rows, written by scans and the agent drainer)
--   2. DJI flight telemetry (source 'dji_srt'): the first fix of a paired
--      DJI .srt telemetry proxy (source_node_id = .srt node; node_metadata
--      source 'internal', DJISRT:* keys), or when no paired .srt supplies a
--      fix, the first valid fix from the video's embedded djmd stream
--      (source_node_id = video node; DJI:GPS* keys). The worker reads both
--      sources outside any transaction, never trusting edge evidence, which a
--      paired device can write. The .srt edge must be an active PROXY_OF from
--      an mp4/mov to an .srt in the same directory with the same stem (the
--      resolver's own rule), any review state but REJECTED: a location
--      authorises nothing.
--   3. lineage: the winning parent's location. Parents rank as in
--      pipeline.PickWinningParent: AUTO_ACCEPTED/CONFIRMED, tier 1-2,
--      DERIVED_FROM/FINAL_EXPORT/CAMERA_PAIR/PROXY_OF/FRAME_OF (a frame takes its set's
--      first frame's location), confidence, then manual
--      newest-first, then automatic oldest-first. Unlike there, a parent
--      that cannot pass a location on is skipped before ranking: one with
--      no location row that is trashed, archived, superseded or not a photo
--      or video (extension set from mediatype.LocatableExtensions as a JSON
--      array).
-- Inactive edges (is_active = 0, kept for audit by Resolve snapshots) count
-- for neither branch, as in ListEdgesByTarget.
-- A 'user' row is only returned when its geocoder_version is stale.
-- NULLs come back as sentinels (empty source, 0) so sqlc types stay plain;
-- want_source '' means "no location".
WITH base AS (
    SELECT n.id AS node_id,
           (SELECT CAST(m.value AS REAL) FROM node_metadata m
            WHERE m.node_id = n.id AND m.source = 'exiftool' AND m.key = 'Composite:GPSLatitude') AS own_lat,
           (SELECT CAST(m.value AS REAL) FROM node_metadata m
            WHERE m.node_id = n.id AND m.source = 'exiftool' AND m.key = 'Composite:GPSLongitude') AS own_lon,
           (SELECT e.target_node_id FROM media_edges e
            JOIN media_nodes srt ON srt.id = e.target_node_id
            WHERE e.source_node_id = n.id AND e.relationship_type = 'PROXY_OF'
              AND e.review_state <> 'REJECTED' AND e.is_active = 1
              AND lower(ltrim(n.file_ext, '.')) IN ('mp4', 'mov')
              AND lower(ltrim(srt.file_ext, '.')) = 'srt'
              AND srt.filename_stem = n.filename_stem
              AND substr(srt.file_path, 1, length(srt.file_path) - length(srt.file_name))
                  = substr(n.file_path, 1, length(n.file_path) - length(n.file_name))
              AND EXISTS (SELECT 1 FROM node_metadata st
                          WHERE st.node_id = srt.id AND st.source = 'internal'
                            AND st.key = 'DJISRT:Status' AND st.value = 'ok')
            ORDER BY e.id LIMIT 1) AS dji_node_id,
           (SELECT e.source_node_id FROM media_edges e
            WHERE e.target_node_id = n.id
              AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
              AND e.is_active = 1
              AND e.tier IN (1, 2)
              AND e.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'CAMERA_PAIR', 'PROXY_OF', 'FRAME_OF')
              AND (EXISTS (SELECT 1 FROM node_locations sl WHERE sl.node_id = e.source_node_id)
                   OR EXISTS (SELECT 1 FROM media_nodes src
                              WHERE src.id = e.source_node_id
                                AND src.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
                                AND src.superseded_by IS NULL
                                AND lower(ltrim(src.file_ext, '.')) IN (
                                    SELECT value FROM json_each(CAST(sqlc.arg('exts') AS TEXT)))))
            ORDER BY e.confidence DESC,
                     (e.resolver = 'manual') DESC,
                     CASE WHEN e.resolver = 'manual' THEN -e.id ELSE e.id END ASC
            LIMIT 1) AS parent_id
    FROM media_nodes n
    WHERE n.id > sqlc.arg('after_id')
      AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
      AND n.superseded_by IS NULL
),
src AS (
    SELECT b.node_id,
           (b.own_lat BETWEEN -90 AND 90 AND b.own_lon BETWEEN -180 AND 180
            AND NOT (b.own_lat = 0 AND b.own_lon = 0)) AS own_ok,
           b.own_lat, b.own_lon,
           b.dji_node_id,
           (SELECT CAST(m.value AS REAL) FROM node_metadata m
            WHERE m.node_id = b.dji_node_id AND m.source = 'internal' AND m.key = 'DJISRT:GPSLatitude') AS dji_lat,
           (SELECT CAST(m.value AS REAL) FROM node_metadata m
            WHERE m.node_id = b.dji_node_id AND m.source = 'internal' AND m.key = 'DJISRT:GPSLongitude') AS dji_lon,
           (SELECT CAST(m.value AS REAL) FROM node_metadata m
            WHERE m.node_id = b.node_id AND m.source = 'internal' AND m.key = 'DJI:GPSLatitude') AS emb_lat,
           (SELECT CAST(m.value AS REAL) FROM node_metadata m
            WHERE m.node_id = b.node_id AND m.source = 'internal' AND m.key = 'DJI:GPSLongitude') AS emb_lon,
           b.parent_id, pl.lat AS parent_lat, pl.lon AS parent_lon
    FROM base b
    LEFT JOIN node_locations pl ON pl.node_id = b.parent_id
),
want AS (
    SELECT s.node_id,
           CASE WHEN s.own_ok THEN 'exif'
                WHEN s.dji_lat BETWEEN -90 AND 90 AND s.dji_lon BETWEEN -180 AND 180
                     AND NOT (s.dji_lat = 0 AND s.dji_lon = 0) THEN 'dji_srt'
                WHEN s.emb_lat BETWEEN -90 AND 90 AND s.emb_lon BETWEEN -180 AND 180
                     AND NOT (s.emb_lat = 0 AND s.emb_lon = 0) THEN 'dji_srt'
                WHEN s.parent_lat IS NOT NULL THEN 'lineage'
                ELSE '' END AS source
    , s.own_lat, s.own_lon, s.dji_lat, s.dji_lon, s.dji_node_id,
      (s.dji_lat BETWEEN -90 AND 90 AND s.dji_lon BETWEEN -180 AND 180
       AND NOT (s.dji_lat = 0 AND s.dji_lon = 0)) AS dji_ok,
      s.emb_lat, s.emb_lon, s.parent_id, s.parent_lat, s.parent_lon
    FROM src s
),
resolved AS (
    SELECT w.node_id, w.source,
           CASE w.source
               WHEN 'exif' THEN w.own_lat
               WHEN 'dji_srt' THEN CASE WHEN w.dji_ok THEN w.dji_lat ELSE w.emb_lat END
               WHEN 'lineage' THEN w.parent_lat
           END AS lat,
           CASE w.source
               WHEN 'exif' THEN w.own_lon
               WHEN 'dji_srt' THEN CASE WHEN w.dji_ok THEN w.dji_lon ELSE w.emb_lon END
               WHEN 'lineage' THEN w.parent_lon
           END AS lon,
           CASE w.source
               WHEN 'dji_srt' THEN CASE WHEN w.dji_ok THEN w.dji_node_id ELSE w.node_id END
               WHEN 'lineage' THEN w.parent_id
           END AS source_node_id
    FROM want w
)
SELECT r.node_id,
       CAST(r.source AS TEXT) AS want_source,
       CAST(coalesce(r.lat, 0) AS REAL) AS want_lat,
       CAST(coalesce(r.lon, 0) AS REAL) AS want_lon,
       CAST(coalesce(r.source_node_id, 0) AS INTEGER) AS want_source_node_id,
       CAST(coalesce(c.source, '') AS TEXT) AS cur_source,
       CAST(coalesce(c.lat, 0) AS REAL) AS cur_lat,
       CAST(coalesce(c.lon, 0) AS REAL) AS cur_lon
FROM resolved r
LEFT JOIN node_locations c ON c.node_id = r.node_id
WHERE (c.source = 'user' AND c.geocoder_version <> sqlc.arg('version'))
   OR (c.node_id IS NULL AND r.source <> '')
   OR (c.node_id IS NOT NULL AND c.source <> 'user' AND (
          r.source <> c.source
          OR r.lat IS NOT c.lat
          OR r.lon IS NOT c.lon
          OR coalesce(r.source_node_id, 0) <> coalesce(c.source_node_id, 0)
          OR (r.source <> '' AND c.geocoder_version <> sqlc.arg('version'))))
ORDER BY r.node_id
LIMIT sqlc.arg('lim');

-- name: GetNodeLocation :one
SELECT node_id, lat, lon, source, source_node_id, country_code, country, admin1, city,
       geocoder_version, set_by_user_id, updated_at, suggestion_id
FROM node_locations
WHERE node_id = ?1;

-- name: UpsertDerivedNodeLocation :execrows
-- Worker write. Never replaces a person's location: the conflict update is
-- skipped (0 rows) when the existing row is 'user'.
INSERT INTO node_locations (node_id, lat, lon, source, source_node_id, country_code, country, admin1, city,
                            geocoder_version, set_by_user_id, updated_at)
VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, NULL, unixepoch())
ON CONFLICT (node_id) DO UPDATE SET
    lat = excluded.lat,
    lon = excluded.lon,
    source = excluded.source,
    source_node_id = excluded.source_node_id,
    country_code = excluded.country_code,
    country = excluded.country,
    admin1 = excluded.admin1,
    city = excluded.city,
    geocoder_version = excluded.geocoder_version,
    set_by_user_id = NULL,
    updated_at = unixepoch()
WHERE node_locations.source <> 'user';

-- name: SetUserNodeLocation :exec
-- suggestion_id is set only when the point is a confirmed suggestion's, unmoved.
INSERT INTO node_locations (node_id, lat, lon, source, source_node_id, country_code, country, admin1, city,
                            geocoder_version, set_by_user_id, suggestion_id, updated_at)
VALUES (?1, ?2, ?3, 'user', NULL, ?4, ?5, ?6, ?7, ?8, ?9, ?10, unixepoch())
ON CONFLICT (node_id) DO UPDATE SET
    lat = excluded.lat,
    lon = excluded.lon,
    source = 'user',
    source_node_id = NULL,
    country_code = excluded.country_code,
    country = excluded.country,
    admin1 = excluded.admin1,
    city = excluded.city,
    geocoder_version = excluded.geocoder_version,
    set_by_user_id = excluded.set_by_user_id,
    suggestion_id = excluded.suggestion_id,
    updated_at = unixepoch();

-- name: GetLocationEstimate :one
-- The clips a node's location was estimated from, when it is a confirmed
-- suggestion's point: its own, the one it copied down the lineage, or, for a
-- published copy, the one written into its GPS tags. No row when the location
-- is a real position.
WITH RECURSIVE chain(node_id, depth) AS (
    SELECT CAST(sqlc.arg('node_id') AS INTEGER) AS node_id, 0 AS depth
    UNION ALL
    SELECT coalesce(l.source_node_id, p.source_node_id) AS node_id, c.depth + 1 AS depth
    FROM chain c
    JOIN node_locations l ON l.node_id = c.node_id
    LEFT JOIN published_copies p ON p.copy_node_id = c.node_id
    WHERE (l.source = 'lineage' OR (l.source = 'exif' AND p.id IS NOT NULL)) AND c.depth < 32
)
SELECT s.basis_node_id, s.basis_after_node_id
FROM chain c
JOIN node_locations l ON l.node_id = c.node_id
JOIN node_location_suggestions s ON s.id = l.suggestion_id
ORDER BY c.depth
LIMIT 1;

-- name: RegeocodeUserNodeLocation :execrows
-- Refreshes the names of a person's location after a geocoder data bump,
-- keeping their coordinates and attribution.
UPDATE node_locations
SET country_code = ?2, country = ?3, admin1 = ?4, city = ?5, geocoder_version = ?6, updated_at = unixepoch()
WHERE node_id = ?1 AND source = 'user';

-- name: DeleteDerivedNodeLocation :execrows
DELETE FROM node_locations WHERE node_id = ?1 AND source <> 'user';

-- name: DeleteUserNodeLocation :execrows
DELETE FROM node_locations WHERE node_id = ?1 AND source = 'user';

-- name: ListLocatedNodesInBox :many
-- Paged by node_id (keyset) so RefreshPlace writes a large place in
-- bounded chunks, each its own short writer transaction.
SELECT node_id, lat, lon
FROM node_locations
-- Plain comparisons: sqlc drops the parameters of a second BETWEEN.
WHERE lat >= sqlc.arg('min_lat') AND lat <= sqlc.arg('max_lat')
  AND lon >= sqlc.arg('min_lon') AND lon <= sqlc.arg('max_lon')
  AND node_id > sqlc.arg('after_id')
ORDER BY node_id
LIMIT sqlc.arg('lim');

-- name: DeleteNodePlacesForNode :exec
DELETE FROM node_places WHERE node_id = ?1;

-- name: DeleteNodePlacesForPlace :exec
DELETE FROM node_places WHERE place_id = ?1;

-- name: InsertNodePlace :exec
INSERT INTO node_places (node_id, place_id) VALUES (?1, ?2)
ON CONFLICT (node_id, place_id) DO NOTHING;

-- name: ListNodePlaces :many
SELECT p.id, p.name
FROM node_places np
JOIN places p ON p.id = np.place_id
WHERE np.node_id = ?1
ORDER BY p.name COLLATE NOCASE, p.id;

-- name: ListPlaces :many
SELECT id, name, lat, lon, radius_m, created_by_user_id, created_at, updated_at
FROM places
ORDER BY name COLLATE NOCASE, id;

-- name: GetPlace :one
SELECT id, name, lat, lon, radius_m, created_by_user_id, created_at, updated_at
FROM places
WHERE id = ?1;

-- name: InsertPlace :one
INSERT INTO places (name, lat, lon, radius_m, created_by_user_id)
VALUES (?1, ?2, ?3, ?4, ?5)
RETURNING id, name, lat, lon, radius_m, created_by_user_id, created_at, updated_at;

-- name: UpdatePlace :one
UPDATE places
SET name = ?2, lat = ?3, lon = ?4, radius_m = ?5, updated_at = unixepoch()
WHERE id = ?1
RETURNING id, name, lat, lon, radius_m, created_by_user_id, created_at, updated_at;

-- name: DeletePlace :execrows
DELETE FROM places WHERE id = ?1;

-- name: ListCountryFacets :many
-- Same live-node predicate as ListTagCounts.
SELECT l.country_code, l.country, COUNT(*) AS count
FROM node_locations l
JOIN media_nodes n ON n.id = l.node_id
WHERE n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
  AND n.superseded_by IS NULL
  -- Companions stay off the map even when orphaned, so unlike the asset
  -- list there is no parent liveness join on companion_nodes.
  AND NOT (n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
           AND EXISTS (SELECT 1 FROM companion_nodes AS comp WHERE comp.node_id = n.id))
  AND l.country_code <> ''
GROUP BY l.country_code, l.country
ORDER BY count DESC, l.country;

-- name: ListCityFacets :many
SELECT l.city, l.admin1, l.country_code, l.country, COUNT(*) AS count
FROM node_locations l
JOIN media_nodes n ON n.id = l.node_id
WHERE n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
  AND n.superseded_by IS NULL
  -- Companions stay off the map even when orphaned, so unlike the asset
  -- list there is no parent liveness join on companion_nodes.
  AND NOT (n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
           AND EXISTS (SELECT 1 FROM companion_nodes AS comp WHERE comp.node_id = n.id))
  AND l.city <> ''
GROUP BY l.city, l.admin1, l.country_code, l.country
ORDER BY count DESC, l.city, l.country_code
LIMIT sqlc.arg('lim');

-- name: ListPlaceFacets :many
SELECT p.id, p.name, COUNT(n.id) AS count
FROM places p
LEFT JOIN node_places np ON np.place_id = p.id
LEFT JOIN media_nodes n ON n.id = np.node_id
     AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
     AND n.superseded_by IS NULL
     -- Companions stay off the map even when orphaned, so unlike the asset
     -- list there is no parent liveness join on companion_nodes.
     AND NOT (n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
              AND EXISTS (SELECT 1 FROM companion_nodes AS comp WHERE comp.node_id = n.id))
GROUP BY p.id, p.name
ORDER BY p.name COLLATE NOCASE, p.id;

-- name: ListLocationsInBBox :many
-- Same live-node predicate as ListCountryFacets. Handles normal bboxes
-- (min_lon <= max_lon) and antimeridian-crossing bboxes (min_lon > max_lon).
-- Bounded by lim so large libraries do not pull the full table per pan.
SELECT l.node_id, l.lat, l.lon,
       EXISTS (SELECT 1 FROM node_tracks t WHERE t.node_id = l.node_id) AS has_track
FROM node_locations l
JOIN media_nodes n ON n.id = l.node_id
WHERE n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
  AND n.superseded_by IS NULL
  -- Companions stay off the map even when orphaned, so unlike the asset
  -- list there is no parent liveness join on companion_nodes.
  AND NOT (n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
           AND EXISTS (SELECT 1 FROM companion_nodes AS comp WHERE comp.node_id = n.id))
  AND l.lat >= sqlc.arg('min_lat') AND l.lat <= sqlc.arg('max_lat')
  AND (
    (sqlc.arg('min_lon') <= sqlc.arg('max_lon') AND l.lon >= sqlc.arg('min_lon') AND l.lon <= sqlc.arg('max_lon'))
    OR
    (sqlc.arg('min_lon') > sqlc.arg('max_lon') AND (l.lon >= sqlc.arg('min_lon') OR l.lon <= sqlc.arg('max_lon')))
  )
ORDER BY l.node_id
LIMIT sqlc.arg('lim');

-- name: ListFilteredLocationsInBBox :many
-- Same bbox, companion exclusion and ordering as ListLocationsInBBox,
-- restricted to the asset list's filtered node ids (JSON array).
-- Lifecycle filtering is already applied when computing the ids set, so
-- explicitly requested ARCHIVED/TRASHED nodes are preserved.
SELECT l.node_id, l.lat, l.lon,
       EXISTS (SELECT 1 FROM node_tracks t WHERE t.node_id = l.node_id) AS has_track
FROM json_each(sqlc.arg('ids')) AS j
JOIN node_locations l ON l.node_id = j.value
JOIN media_nodes n ON n.id = l.node_id
WHERE n.superseded_by IS NULL
  -- Companions stay off the map even when orphaned, so unlike the asset
  -- list there is no parent liveness join on companion_nodes.
  AND NOT (n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
           AND EXISTS (SELECT 1 FROM companion_nodes AS comp WHERE comp.node_id = n.id))
  AND l.lat >= sqlc.arg('min_lat') AND l.lat <= sqlc.arg('max_lat')
  AND (
    (sqlc.arg('min_lon') <= sqlc.arg('max_lon') AND l.lon >= sqlc.arg('min_lon') AND l.lon <= sqlc.arg('max_lon'))
    OR
    (sqlc.arg('min_lon') > sqlc.arg('max_lon') AND (l.lon >= sqlc.arg('min_lon') OR l.lon <= sqlc.arg('max_lon')))
  )
ORDER BY l.node_id
LIMIT sqlc.arg('lim');

-- name: ListFrameOnlyNodeIDs :many
-- Of the given node ids (a JSON array), those whose only accepted lineage
-- parent edge is FRAME_OF. Metadata inheritance never writes such a frame
-- (FRAME_OF is not an inheritance relationship), so the geotag worker leaves
-- them out of its inherit queue.
SELECT CAST(j.value AS INTEGER) AS node_id
FROM json_each(sqlc.arg('ids')) AS j
WHERE EXISTS (
        SELECT 1 FROM media_edges e
        WHERE e.target_node_id = CAST(j.value AS INTEGER)
          AND e.relationship_type = 'FRAME_OF'
          AND e.is_active = 1 AND e.tier IN (1, 2)
          AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED'))
  AND NOT EXISTS (
        SELECT 1 FROM media_edges e
        WHERE e.target_node_id = CAST(j.value AS INTEGER)
          AND e.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'PROXY_OF')
          AND e.is_active = 1 AND e.tier IN (1, 2)
          AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED'));
