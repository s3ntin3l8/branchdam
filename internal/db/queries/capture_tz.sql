-- name: ListCaptureTZBackfillCandidates :many
-- Capture-time zone backfill: live nodes whose capture time was read from a
-- zone-less tag (internal:capture_time_source = exif_local), after the cursor
-- id, with the evidence the zone order may use: the node's OWN GPS (exiftool
-- Composite:GPS* rows, never node_locations, which can be inherited or
-- suggested) and the zone (and the step that chose it) a previous run
-- already applied. Keyset-paged so no statement holds the reader longer than
-- one batch.
SELECT n.id, n.file_path, n.file_ext, n.captured_at_unix, n.camera_serial, n.camera_model,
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
WHERE id = ?1;
