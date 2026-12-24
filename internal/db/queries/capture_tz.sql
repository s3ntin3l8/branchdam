-- name: ListCaptureTZBackfillCandidates :many
-- Capture-time zone backfill: live nodes whose capture time was read from a
-- zone-less tag (internal:capture_time_source = exif_local), after the cursor
-- id, with the evidence the zone order may use: the node's OWN GPS (exiftool
-- Composite:GPS* rows, never node_locations, which can be inherited or
-- suggested) and the zone (and the step that chose it) a previous run
-- already applied. Keyset-paged so no statement holds the reader longer than
-- one batch.
SELECT n.id, n.file_path, n.file_ext, n.captured_at_unix, n.uploaded_by_user_id, n.camera_serial, n.camera_model,
       CAST(COALESCE((SELECT m.value FROM node_metadata m
                      WHERE m.node_id = n.id AND m.source = 'internal' AND m.key = 'internal:camera_model_raw'), '') AS TEXT) AS camera_model_raw,
       CAST(COALESCE((SELECT m.value FROM node_metadata m
                      WHERE m.node_id = n.id AND m.source = 'exiftool' AND m.key = 'Composite:GPSLatitude'), '') AS TEXT) AS own_lat,
       CAST(COALESCE((SELECT m.value FROM node_metadata m
                      WHERE m.node_id = n.id AND m.source = 'exiftool' AND m.key = 'Composite:GPSLongitude'), '') AS TEXT) AS own_lon,
       CAST(COALESCE((SELECT m.value FROM node_metadata m
                      WHERE m.node_id = n.id AND m.source = 'internal' AND m.key = 'internal:capture_tz'), '') AS TEXT) AS applied_tz,
       CAST(COALESCE((SELECT m.value FROM node_metadata m
                      WHERE m.node_id = n.id AND m.source = 'internal' AND m.key = 'internal:capture_tz_source'), '') AS TEXT) AS applied_tz_source
FROM media_nodes n
JOIN node_metadata src ON src.node_id = n.id AND src.source = 'internal'
    AND src.key = 'internal:capture_time_source' AND src.value = 'exif_local'
WHERE n.id > sqlc.arg(after_id)
  AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
  AND n.captured_at_unix IS NOT NULL
ORDER BY n.id
LIMIT sqlc.arg(page_size);

-- name: GetNodeCapturedAt :one
SELECT captured_at_unix FROM media_nodes WHERE id = ?1;

-- name: SetNodeCapturedAt :exec
-- Backfill write: only the capture time, so a concurrent scan's promoted
-- columns are not rewritten from a stale read.
UPDATE media_nodes
SET captured_at_unix = ?2,
    upload_captured_at_unix = CASE WHEN captured_at_unix IS NOT ?2 THEN NULL ELSE upload_captured_at_unix END,
    updated_at = unixepoch()
WHERE id = ?1
  AND NOT EXISTS (SELECT 1 FROM node_metadata hs WHERE hs.node_id = media_nodes.id AND hs.source = 'internal' AND hs.key = 'internal:capture_time_source' AND hs.value = 'user');

-- name: ListCaptureZoneNeighbours :many
-- Zone inference from geotagged neighbours: live nodes with a first-hand
-- point (node_locations source exif, dji_srt or user, never lineage) whose
-- capture instant is itself trustworthy, i.e. not resolved from the default
-- zone or from neighbours, not a client, filename or upload time, and not a
-- zone-less EXIF time without a recorded gps or camera zone. The instant
-- window is coarse (the caller narrows it by wall-clock time in each node's
-- own zone). exclude_id is the candidate itself (0 for none).
-- Plain comparisons, not BETWEEN (sqlc drops later BETWEEN parameters).
SELECT n.id, n.captured_at_unix, n.uploaded_by_user_id, l.lat, l.lon
FROM media_nodes n
JOIN node_locations l ON l.node_id = n.id
JOIN node_metadata src ON src.node_id = n.id AND src.source = 'internal'
    AND src.key = 'internal:capture_time_source'
LEFT JOIN node_metadata tzs ON tzs.node_id = n.id AND tzs.source = 'internal'
    AND tzs.key = 'internal:capture_tz_source'
WHERE n.captured_at_unix >= sqlc.arg(from_unix)
  AND n.captured_at_unix <= sqlc.arg(to_unix)
  AND n.id <> sqlc.arg(exclude_id)
  AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
  AND n.superseded_by IS NULL
  AND l.source IN ('exif', 'dji_srt', 'user')
  AND src.value NOT IN ('client', 'filename', 'upload_time')
  AND COALESCE(tzs.value, '') NOT IN ('default', 'neighbours')
  AND NOT (src.value = 'exif_local' AND COALESCE(tzs.value, '') = '')
ORDER BY n.id;

-- name: ListDefaultCaptureTZCandidates :many
-- Automatic zone re-resolution: live exif_local nodes whose zone fell back to
-- the default, when a trustworthy first-hand geotagged neighbour sits within
-- margin_seconds (wide enough for any applied_tz offset plus the neighbour
-- query margin). Nodes with no such neighbour leave the candidate set instead
-- of being re-scanned on every geotag pass.
-- Keyset-paged; skips nodes already resolved from gps, camera or neighbours.
SELECT n.id, n.file_path, n.captured_at_unix, n.uploaded_by_user_id, n.camera_serial, n.camera_model,
       CAST(COALESCE((SELECT m.value FROM node_metadata m
                      WHERE m.node_id = n.id AND m.source = 'internal' AND m.key = 'internal:camera_model_raw'), '') AS TEXT) AS camera_model_raw,
       CAST(COALESCE((SELECT m.value FROM node_metadata m
                      WHERE m.node_id = n.id AND m.source = 'exiftool' AND m.key = 'Composite:GPSLatitude'), '') AS TEXT) AS own_lat,
       CAST(COALESCE((SELECT m.value FROM node_metadata m
                      WHERE m.node_id = n.id AND m.source = 'exiftool' AND m.key = 'Composite:GPSLongitude'), '') AS TEXT) AS own_lon,
       CAST(COALESCE((SELECT m.value FROM node_metadata m
                      WHERE m.node_id = n.id AND m.source = 'internal' AND m.key = 'internal:capture_tz'), '') AS TEXT) AS applied_tz
FROM media_nodes n
JOIN node_metadata src ON src.node_id = n.id AND src.source = 'internal'
    AND src.key = 'internal:capture_time_source' AND src.value = 'exif_local'
JOIN node_metadata tzs ON tzs.node_id = n.id AND tzs.source = 'internal'
    AND tzs.key = 'internal:capture_tz_source' AND tzs.value = 'default'
WHERE n.id > sqlc.arg(after_id)
  AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
  AND n.superseded_by IS NULL
  AND n.captured_at_unix IS NOT NULL
  AND EXISTS (
      SELECT 1 FROM media_nodes m
      JOIN node_locations ml ON ml.node_id = m.id
      JOIN node_metadata msrc ON msrc.node_id = m.id AND msrc.source = 'internal'
          AND msrc.key = 'internal:capture_time_source'
      LEFT JOIN node_metadata mtzs ON mtzs.node_id = m.id AND mtzs.source = 'internal'
          AND mtzs.key = 'internal:capture_tz_source'
      WHERE m.captured_at_unix >= n.captured_at_unix - sqlc.arg(margin_seconds)
        AND m.captured_at_unix <= n.captured_at_unix + sqlc.arg(margin_seconds)
        AND m.id <> n.id
        AND m.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
        AND m.superseded_by IS NULL
        AND ml.source IN ('exif', 'dji_srt', 'user')
        AND msrc.value NOT IN ('client', 'filename', 'upload_time')
        AND COALESCE(mtzs.value, '') NOT IN ('default', 'neighbours')
        AND NOT (msrc.value = 'exif_local' AND COALESCE(mtzs.value, '') = ''))
ORDER BY n.id
LIMIT sqlc.arg(page_size);

-- name: GetCaptureZoneState :one
-- Everything the default-zone sweep reads, as two strings, so the geotag
-- worker can tell whether a sweep could now answer differently. neighbours
-- must keep the same eligibility and columns as ListCaptureZoneNeighbours;
-- candidates covers every node ListDefaultCaptureTZCandidates can return
-- (without its neighbour test) and every column the zone choice reads.
SELECT
    CAST(COALESCE((
        SELECT group_concat(
            n.id || ',' || quote(n.captured_at_unix) || ',' || quote(n.uploaded_by_user_id)
            || ',' || quote(l.lat) || ',' || quote(l.lon), ';')
        FROM media_nodes n
        JOIN node_locations l ON l.node_id = n.id
        JOIN node_metadata src ON src.node_id = n.id AND src.source = 'internal'
            AND src.key = 'internal:capture_time_source'
        LEFT JOIN node_metadata tzs ON tzs.node_id = n.id AND tzs.source = 'internal'
            AND tzs.key = 'internal:capture_tz_source'
        WHERE n.captured_at_unix IS NOT NULL
          AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
          AND n.superseded_by IS NULL
          AND l.source IN ('exif', 'dji_srt', 'user')
          AND src.value NOT IN ('client', 'filename', 'upload_time')
          AND COALESCE(tzs.value, '') NOT IN ('default', 'neighbours')
          AND NOT (src.value = 'exif_local' AND COALESCE(tzs.value, '') = '')
    ), '') AS TEXT) AS neighbours,
    CAST(COALESCE((
        SELECT group_concat(
            n.id || ',' || quote(n.captured_at_unix) || ',' || quote(n.uploaded_by_user_id)
            || ',' || quote(n.camera_serial) || ',' || quote(n.camera_model)
            || ',' || quote((SELECT m.value FROM node_metadata m
                             WHERE m.node_id = n.id AND m.source = 'internal' AND m.key = 'internal:camera_model_raw'))
            || ',' || quote((SELECT m.value FROM node_metadata m
                             WHERE m.node_id = n.id AND m.source = 'exiftool' AND m.key = 'Composite:GPSLatitude'))
            || ',' || quote((SELECT m.value FROM node_metadata m
                             WHERE m.node_id = n.id AND m.source = 'exiftool' AND m.key = 'Composite:GPSLongitude'))
            || ',' || quote((SELECT m.value FROM node_metadata m
                             WHERE m.node_id = n.id AND m.source = 'internal' AND m.key = 'internal:capture_tz')), ';')
        FROM media_nodes n
        JOIN node_metadata src ON src.node_id = n.id AND src.source = 'internal'
            AND src.key = 'internal:capture_time_source' AND src.value = 'exif_local'
        JOIN node_metadata tzs ON tzs.node_id = n.id AND tzs.source = 'internal'
            AND tzs.key = 'internal:capture_tz_source' AND tzs.value = 'default'
        WHERE n.captured_at_unix IS NOT NULL
          AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
          AND n.superseded_by IS NULL
    ), '') AS TEXT) AS candidates;
